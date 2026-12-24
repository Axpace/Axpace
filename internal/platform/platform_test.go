package platform_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/platform"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

func shortSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "axp-p-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func TestPlatformEndToEndOutsourcingAndControl(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ps, err := platform.Open(platform.Config{
		URL:          srv.URL,
		WebURL:       "https://axpace.app",
		DataDir:      t.TempDir(),
		InitialGrant: 100,
		AdminToken:   "adm-secret",
		AllowHTTP:    true,
		AllowDevAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	srv.Config.Handler = ps.Handler()

	// 1. Setup provider hub connected via public + control relay tunnels
	home := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hubID := identity.HubIDOf(priv)
	initCfg := &config.Config{
		MaxHops:   5,
		Relay:     config.Relay{URL: srv.URL, Control: true},
		Directory: config.Directory{URL: srv.URL},
		Ledger:    config.Ledger{URL: srv.URL},
		Spaces: []config.Space{
			{Name: "echo-pro", Runner: config.RunnerEcho, Description: "Paid Echo Agent"},
		},
	}
	if err := config.Save(home, initCfg); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	h, err := hub.New(hub.Options{
		Socket:         shortSock(t),
		HubID:          hubID,
		Key:            priv,
		Public:         config.Public{URL: relay.HubURL(srv.URL, hubID), Name: "provider-hub"},
		Directory:      initCfg.Directory,
		Ledger:         initCfg.Ledger,
		Spaces:         initCfg.Spaces,
		WorkDir:        t.TempDir(),
		DB:             db,
		AllowLocalPush: true,
		Reload:         func() (*config.Config, error) { return config.Load(home) },
		SaveConfig:     func(c *config.Config) error { return config.Save(home, c) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Background(ctx)

	pubClient := &relay.Client{RelayURL: srv.URL, Key: priv, Handler: h.PublicHandler(), MinBackoff: 30 * time.Millisecond, OnStatus: h.SetRelayStatus}
	ctrlClient := &relay.Client{RelayURL: srv.URL, Key: priv, Handler: h.Handler(), Control: true, MinBackoff: 30 * time.Millisecond}
	go func() { _ = pubClient.Run(ctx) }()
	go func() { _ = ctrlClient.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ps.Relay.HasPublicHub(hubID) && ps.Relay.HasControlHub(hubID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ps.Relay.HasPublicHub(hubID) || !ps.Relay.HasControlHub(hubID) {
		t.Fatalf("hub tunnels did not connect in time")
	}

	// 2. Provider logs in via dev-login
	provTok := devLogin(t, srv.URL, "provider@axpace.app", "Provider")

	// 3. Pair hub to provider via Device Flow + Ed25519 challenge signature
	startBody, _ := json.Marshal(map[string]string{"hubId": hubID, "hubName": "provider-hub"})
	startResp, err := http.Post(srv.URL+"/api/device/start", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatal(err)
	}
	var devStart struct {
		DeviceCode string `json:"deviceCode"`
		UserCode   string `json:"userCode"`
		Challenge  string `json:"challenge"`
	}
	_ = json.NewDecoder(startResp.Body).Decode(&devStart)
	startResp.Body.Close()

	approveReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/device/approve", strings.NewReader(`{"userCode":"`+devStart.UserCode+`"}`))
	approveReq.Header.Set("Authorization", "Bearer "+provTok)
	approveReq.Header.Set("Content-Type", "application/json")
	approveResp, err := http.DefaultClient.Do(approveReq)
	if err != nil {
		t.Fatal(err)
	}
	approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK {
		t.Fatalf("device approve status = %d", approveResp.StatusCode)
	}

	pubKey := priv.Public().(ed25519.PublicKey)
	pairMsg := []byte("axpace/pair/v1\x00" + devStart.DeviceCode + ":" + devStart.Challenge)
	sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, pairMsg))
	pollBody, _ := json.Marshal(map[string]any{
		"deviceCode": devStart.DeviceCode,
		"jwk":        identity.PublicJWK(pubKey),
		"signature":  sig,
	})
	pollResp, err := http.Post(srv.URL+"/api/device/poll", "application/json", bytes.NewReader(pollBody))
	if err != nil {
		t.Fatal(err)
	}
	var pollOut map[string]any
	_ = json.NewDecoder(pollResp.Body).Decode(&pollOut)
	pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK || pollOut["status"] != "approved" {
		t.Fatalf("device poll failed: %d %+v", pollResp.StatusCode, pollOut)
	}

	// 4. Provider publishes echo-pro (price=25, manual approval) through remote Control Proxy!
	pubPayload, _ := json.Marshal(map[string]any{
		"skill":    "Echo pro outsourcing",
		"tags":     []string{"echo", "paid"},
		"price":    25,
		"approval": map[string]any{"default": "manual"},
	})
	pubReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/hubs/"+hubID+"/control/axpace/api/spaces/echo-pro/publish", bytes.NewReader(pubPayload))
	pubReq.Header.Set("Authorization", "Bearer "+provTok)
	pubReq.Header.Set("Content-Type", "application/json")
	pubResp, err := http.DefaultClient.Do(pubReq)
	if err != nil {
		t.Fatal(err)
	}
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("remote publish status = %d", pubResp.StatusCode)
	}

	// Wait until Directory lists echo-pro
	dirReady := false
	for range 40 {
		sResp, _ := http.Get(srv.URL + "/v1/search?q=echo-pro")
		var hits []map[string]any
		_ = json.NewDecoder(sResp.Body).Decode(&hits)
		sResp.Body.Close()
		if len(hits) > 0 {
			dirReady = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !dirReady {
		t.Fatal("directory did not list echo-pro after remote publish")
	}

	// 5. Buyer logs in (cannot control provider's hub!) and places a paid outsourcing order
	buyerTok := devLogin(t, srv.URL, "buyer@axpace.app", "Buyer")

	unauthCtrlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/hubs/"+hubID+"/control/axpace/api/spaces", nil)
	unauthCtrlReq.Header.Set("Authorization", "Bearer "+buyerTok)
	unauthCtrlResp, _ := http.DefaultClient.Do(unauthCtrlReq)
	unauthCtrlResp.Body.Close()
	if unauthCtrlResp.StatusCode != http.StatusForbidden {
		t.Fatalf("buyer control access = %d, want 403", unauthCtrlResp.StatusCode)
	}

	orderBody, _ := json.Marshal(map[string]any{
		"targetHubId": hubID,
		"agent":       "echo-pro",
		"prompt":      "hello paid outsourcing",
	})
	orderReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/orders", bytes.NewReader(orderBody))
	orderReq.Header.Set("Authorization", "Bearer "+buyerTok)
	orderReq.Header.Set("Content-Type", "application/json")
	orderResp, err := http.DefaultClient.Do(orderReq)
	if err != nil {
		t.Fatal(err)
	}
	var ord platform.Order
	_ = json.NewDecoder(orderResp.Body).Decode(&ord)
	orderResp.Body.Close()
	if orderResp.StatusCode != http.StatusCreated {
		t.Fatalf("create order status = %d", orderResp.StatusCode)
	}
	if ord.HoldID == "" || ord.Price != 25 || ord.State != "submitted" {
		t.Fatalf("unexpected initial order: %+v", ord)
	}

	// 6. Provider sees pending approval via Control Proxy and approves it
	var pending []hub.PendingRequest
	for range 30 {
		apReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/hubs/"+hubID+"/control/axpace/api/approvals", nil)
		apReq.Header.Set("Authorization", "Bearer "+provTok)
		apResp, _ := http.DefaultClient.Do(apReq)
		_ = json.NewDecoder(apResp.Body).Decode(&pending)
		apResp.Body.Close()
		if len(pending) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending approval, got %d", len(pending))
	}

	decReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/hubs/"+hubID+"/control/axpace/api/approvals/"+pending[0].TaskID+"/approve", strings.NewReader(`{}`))
	decReq.Header.Set("Authorization", "Bearer "+provTok)
	decReq.Header.Set("Content-Type", "application/json")
	decResp, err := http.DefaultClient.Do(decReq)
	if err != nil {
		t.Fatal(err)
	}
	decResp.Body.Close()
	if decResp.StatusCode != http.StatusOK {
		t.Fatalf("approve status = %d", decResp.StatusCode)
	}

	// 7. Wait for order completion and automatic receipt settlement
	var finalOrd platform.Order
	for range 60 {
		gReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/orders/"+ord.ID, nil)
		gReq.Header.Set("Authorization", "Bearer "+buyerTok)
		gResp, _ := http.DefaultClient.Do(gReq)
		_ = json.NewDecoder(gResp.Body).Decode(&finalOrd)
		gResp.Body.Close()
		if finalOrd.State == "completed" && finalOrd.Settled {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalOrd.State != "completed" || !finalOrd.Settled {
		t.Fatalf("order did not complete & settle: %+v", finalOrd)
	}
	if !strings.Contains(finalOrd.ResultText, "hello paid outsourcing") {
		t.Fatalf("unexpected order result text: %q", finalOrd.ResultText)
	}

	// Attempting to cancel a completed order must return 400 Bad Request
	cancelDoneReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/orders/"+ord.ID+"/cancel", nil)
	cancelDoneReq.Header.Set("Authorization", "Bearer "+buyerTok)
	cancelDoneResp, err := http.DefaultClient.Do(cancelDoneReq)
	if err != nil {
		t.Fatal(err)
	}
	cancelDoneResp.Body.Close()
	if cancelDoneResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cancel completed order status = %d, want 400", cancelDoneResp.StatusCode)
	}

	// Verify buyer balance is 75 (100 - 25) and provider hub balance is 125 (100 + 25)
	balReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/credits/balance", nil)
	balReq.Header.Set("Authorization", "Bearer "+buyerTok)
	balResp, _ := http.DefaultClient.Do(balReq)
	var buyerAcc struct{ Balance int64 }
	_ = json.NewDecoder(balResp.Body).Decode(&buyerAcc)
	balResp.Body.Close()
	if buyerAcc.Balance != 75 {
		t.Fatalf("buyer balance = %d, want 75", buyerAcc.Balance)
	}
	provAcc, err := ps.Ledger.BalanceDirect(ctx, hubID)
	if err != nil || provAcc.Balance != 125 {
		t.Fatalf("provider balance = %d (err=%v), want 125", provAcc.Balance, err)
	}

	// 8. Buyer rates the completed order
	rateReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/orders/"+ord.ID+"/rate", strings.NewReader(`{"rating":"good"}`))
	rateReq.Header.Set("Authorization", "Bearer "+buyerTok)
	rateReq.Header.Set("Content-Type", "application/json")
	rateResp, err := http.DefaultClient.Do(rateReq)
	if err != nil {
		t.Fatal(err)
	}
	var rateOut struct {
		Synced bool `json:"synced"`
	}
	_ = json.NewDecoder(rateResp.Body).Decode(&rateOut)
	rateResp.Body.Close()
	if rateResp.StatusCode != http.StatusOK || !rateOut.Synced {
		t.Fatalf("rate failed: status=%d out=%+v", rateResp.StatusCode, rateOut)
	}

	// 9. Scrape Prometheus /metrics endpoint
	mResp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("metrics status = %d", mResp.StatusCode)
	}
	mText := string(mBody)
	for _, want := range []string{
		`axpace_directory_hubs_active 1`,
		`axpace_relay_connected_hubs 1`,
		`axpace_relay_control_hubs 1`,
		`axpace_ledger_credits_settled_total 25`,
		`axpace_platform_orders_total{state="completed"}`,
		`axpace_platform_users_total 2`,
	} {
		if !strings.Contains(mText, want) {
			t.Fatalf("expected %q in /metrics:\n%s", want, mText)
		}
	}
}

func devLogin(t *testing.T, baseURL, email, name string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "name": name})
	resp, err := http.Post(baseURL+"/api/auth/dev-login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dev-login status = %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Token == "" {
		t.Fatal("empty dev-login token")
	}
	return out.Token
}

func TestPlatformReviewSecurityAndStateFixes(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ps, err := platform.Open(platform.Config{
		URL:          srv.URL,
		WebURL:       "https://axpace.app",
		DataDir:      t.TempDir(),
		InitialGrant: 100,
		AllowHTTP:    false, // Strict production SSRF mode
		AllowDevAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	srv.Config.Handler = ps.Handler()

	// 1. /healthz CORS headers (GET and OPTIONS)
	hResp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	hResp.Body.Close()
	if got := hResp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("GET /healthz Access-Control-Allow-Origin = %q, want *", got)
	}
	optReq, _ := http.NewRequest(http.MethodOptions, srv.URL+"/healthz", nil)
	optReq.Header.Set("Origin", "https://axpace.app")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatal(err)
	}
	optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent || optResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("OPTIONS /healthz = %d (ACAO=%q), want 204/*", optResp.StatusCode, optResp.Header.Get("Access-Control-Allow-Origin"))
	}

	userA := devLogin(t, srv.URL, "a@axpace.app", "User A")
	userB := devLogin(t, srv.URL, "b@axpace.app", "User B")

	// 2. SSRF protection in /api/orders when AllowHTTP=false
	for _, badURL := range []string{"https://10.0.0.1/hub", "http://127.0.0.1:9999/hub", "https://169.254.169.254/latest"} {
		body, _ := json.Marshal(map[string]any{
			"targetHubUrl": badURL,
			"agent":        "echo",
			"prompt":       "ssrf probe",
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/orders", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+userA)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("SSRF target %q status = %d, want 400", badURL, resp.StatusCode)
		}
	}

	// 3. Device approval conflict: second approval must return 409 Conflict
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hubID := identity.HubIDOf(priv)
	startBody, _ := json.Marshal(map[string]string{"hubId": hubID, "hubName": "pair-hub"})
	startResp, err := http.Post(srv.URL+"/api/device/start", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatal(err)
	}
	var devStart struct {
		DeviceCode string `json:"deviceCode"`
		UserCode   string `json:"userCode"`
		Challenge  string `json:"challenge"`
	}
	_ = json.NewDecoder(startResp.Body).Decode(&devStart)
	startResp.Body.Close()

	app1, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/device/approve", strings.NewReader(`{"userCode":"`+devStart.UserCode+`"}`))
	app1.Header.Set("Authorization", "Bearer "+userA)
	app1.Header.Set("Content-Type", "application/json")
	r1, err := http.DefaultClient.Do(app1)
	if err != nil {
		t.Fatal(err)
	}
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("first approve status = %d, want 200", r1.StatusCode)
	}

	app2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/device/approve", strings.NewReader(`{"userCode":"`+devStart.UserCode+`"}`))
	app2.Header.Set("Authorization", "Bearer "+userB)
	app2.Header.Set("Content-Type", "application/json")
	r2, err := http.DefaultClient.Do(app2)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusConflict {
		t.Fatalf("second approve status = %d, want 409", r2.StatusCode)
	}

	// Pair the hub to userA, connect a test control tunnel, and verify Authorization & Cookie are stripped
	pubKey := priv.Public().(ed25519.PublicKey)
	pairMsg := []byte("axpace/pair/v1\x00" + devStart.DeviceCode + ":" + devStart.Challenge)
	sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, pairMsg))
	pollBody, _ := json.Marshal(map[string]any{
		"deviceCode": devStart.DeviceCode,
		"jwk":        identity.PublicJWK(pubKey),
		"signature":  sig,
	})
	pollResp, err := http.Post(srv.URL+"/api/device/poll", "application/json", bytes.NewReader(pollBody))
	if err != nil {
		t.Fatal(err)
	}
	pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d, want 200", pollResp.StatusCode)
	}

	var gotAuth, gotCookie string
	inspectHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctrlClient := &relay.Client{RelayURL: srv.URL, Key: priv, Handler: inspectHandler, Control: true, MinBackoff: 20 * time.Millisecond}
	go func() { _ = ctrlClient.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ps.Relay.HasControlHub(hubID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ps.Relay.HasControlHub(hubID) {
		t.Fatal("control tunnel did not connect")
	}

	ctrlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/hubs/"+hubID+"/control/axpace/api/spaces", nil)
	ctrlReq.Header.Set("Authorization", "Bearer "+userA)
	ctrlReq.AddCookie(&http.Cookie{Name: "axpace_session", Value: userA})
	ctrlResp, err := http.DefaultClient.Do(ctrlReq)
	if err != nil {
		t.Fatal(err)
	}
	ctrlResp.Body.Close()
	if ctrlResp.StatusCode != http.StatusOK {
		t.Fatalf("control proxy status = %d, want 200", ctrlResp.StatusCode)
	}
	if gotAuth != "" || gotCookie != "" {
		t.Fatalf("credentials leaked to hub control endpoint: auth=%q cookie=%q", gotAuth, gotCookie)
	}
}

func pairHubToUser(t *testing.T, baseURL, sessionTok string, priv ed25519.PrivateKey, hubName string) string {
	t.Helper()
	hubID := identity.HubIDOf(priv)
	startBody, _ := json.Marshal(map[string]string{"hubId": hubID, "hubName": hubName})
	startResp, err := http.Post(baseURL+"/api/device/start", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatal(err)
	}
	var devStart struct {
		DeviceCode string `json:"deviceCode"`
		UserCode   string `json:"userCode"`
		Challenge  string `json:"challenge"`
	}
	_ = json.NewDecoder(startResp.Body).Decode(&devStart)
	startResp.Body.Close()

	appReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/device/approve", strings.NewReader(`{"userCode":"`+devStart.UserCode+`"}`))
	appReq.Header.Set("Authorization", "Bearer "+sessionTok)
	appReq.Header.Set("Content-Type", "application/json")
	appResp, err := http.DefaultClient.Do(appReq)
	if err != nil {
		t.Fatal(err)
	}
	appResp.Body.Close()
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("device approve status = %d", appResp.StatusCode)
	}

	pubKey := priv.Public().(ed25519.PublicKey)
	pairMsg := []byte("axpace/pair/v1\x00" + devStart.DeviceCode + ":" + devStart.Challenge)
	sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, pairMsg))
	pollBody, _ := json.Marshal(map[string]any{
		"deviceCode": devStart.DeviceCode,
		"jwk":        identity.PublicJWK(pubKey),
		"signature":  sig,
	})
	pollResp, err := http.Post(baseURL+"/api/device/poll", "application/json", bytes.NewReader(pollBody))
	if err != nil {
		t.Fatal(err)
	}
	pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK {
		t.Fatalf("device poll status = %d", pollResp.StatusCode)
	}
	return hubID
}

func TestPlatformOncePerAccountGrantSharedWalletAndEmailDedup(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	dataDir := t.TempDir()
	ps, err := platform.Open(platform.Config{
		URL:          srv.URL,
		WebURL:       "https://axpace.app",
		DataDir:      dataDir,
		InitialGrant: 100,
		AdminToken:   "adm-secret",
		AllowHTTP:    true,
		AllowDevAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	srv.Config.Handler = ps.Handler()

	// 1. User A logs in -> receives 100 free credits once (freeBalance=100, paidBalance=0).
	tokA := devLogin(t, srv.URL, "alice@axpace.app", "Alice")
	// Re-logging in does not grant a second time.
	_ = devLogin(t, srv.URL, "alice@axpace.app", "Alice")

	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tokA)
	meResp, err := http.DefaultClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	var me struct {
		User        platform.User `json:"user"`
		Balance     int64         `json:"balance"`
		FreeBalance int64         `json:"freeBalance"`
		PaidBalance int64         `json:"paidBalance"`
	}
	_ = json.NewDecoder(meResp.Body).Decode(&me)
	meResp.Body.Close()
	if me.Balance != 100 || me.FreeBalance != 100 || me.PaidBalance != 0 {
		t.Fatalf("/api/auth/me balance = %+v, want 100 (free=100, paid=0)", me)
	}

	// 2. Pairing two hubs to User A shares the single 100-credit wallet (no extra grant per hub!).
	_, hub1Priv, _ := ed25519.GenerateKey(rand.Reader)
	_, hub2Priv, _ := ed25519.GenerateKey(rand.Reader)
	hub1ID := pairHubToUser(t, srv.URL, tokA, hub1Priv, "macbook")
	hub2ID := pairHubToUser(t, srv.URL, tokA, hub2Priv, "desktop")

	lc1 := &ledger.Client{URL: srv.URL, Key: hub1Priv}
	lc2 := &ledger.Client{URL: srv.URL, Key: hub2Priv}
	b1, err := lc1.Balance(ctx)
	if err != nil || b1.Balance != 100 || b1.FreeBalance != 100 || b1.PaidBalance != 0 || b1.AccountID != me.User.BuyerHubID {
		t.Fatalf("hub1 shared balance = %+v, err=%v", b1, err)
	}
	b2, err := lc2.Balance(ctx)
	if err != nil || b2.Balance != 100 || b2.FreeBalance != 100 || b2.PaidBalance != 0 || b2.AccountID != me.User.BuyerHubID {
		t.Fatalf("hub2 shared balance = %+v, err=%v", b2, err)
	}
	// Same-account self-hold between hub1 and hub2 is rejected.
	if _, err := lc1.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: hub2ID,
		Space:       "echo",
		Amount:      10,
	}); err == nil {
		t.Fatalf("expected same-account hold between %s and %s to fail", hub1ID, hub2ID)
	}

	// 3. An unpaired hub receives 0 initial credits (not 100!).
	_, hub3Priv, _ := ed25519.GenerateKey(rand.Reader)
	hub3ID := identity.HubIDOf(hub3Priv)
	lc3 := &ledger.Client{URL: srv.URL, Key: hub3Priv}
	if b3, err := lc3.Balance(ctx); err != nil || b3.Balance != 0 || b3.FreeBalance != 0 || b3.PaidBalance != 0 {
		t.Fatalf("unpaired hub3 balance = %+v, err=%v, want 0", b3, err)
	}

	// 4. Pre-existing balance on an unpaired hub merges into the user's shared wallet upon pairing.
	if _, err := ps.Ledger.GrantWithTypeDirect(ctx, hub3ID, 20, ledger.CreditFree, "earned free"); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.Ledger.GrantWithTypeDirect(ctx, hub3ID, 5, ledger.CreditPaid, "earned paid"); err != nil {
		t.Fatal(err)
	}
	pairHubToUser(t, srv.URL, tokA, hub3Priv, "workstation")

	bAfterMerge, err := lc1.Balance(ctx)
	if err != nil || bAfterMerge.Balance != 125 || bAfterMerge.FreeBalance != 120 || bAfterMerge.PaidBalance != 5 {
		t.Fatalf("shared balance after hub3 merge = %+v, err=%v, want 125 (120/5)", bAfterMerge, err)
	}

	// 5. Same email via a different OAuth provider must NOT receive a second initial grant.
	rawDB, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "platform.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, dupBuyerPriv, _ := ed25519.GenerateKey(rand.Reader)
	dupBuyerHub := identity.HubIDOf(dupBuyerPriv)
	// Simulate another provider account with the same email already in DB or registering via dev-login with uppercase email.
	// Insert a github user row with matching email + initial_grant_at=0, then trigger login via dev-login on a fresh user with same email after claiming:
	// First verify via direct DB check that email claim exists for alice@axpace.app.
	var claimCount int
	if err := rawDB.QueryRow(`SELECT COUNT(*) FROM initial_grant_claims WHERE claim_key = 'email:alice@axpace.app'`).Scan(&claimCount); err != nil || claimCount != 1 {
		rawDB.Close()
		t.Fatalf("expected 1 email claim for alice@axpace.app, got %d (err=%v)", claimCount, err)
	}
	// Pre-claim bob@axpace.app as if Bob already signed in via GitHub, then Bob signs in via dev-login -> must get 0 credits!
	_, err = rawDB.Exec(
		`INSERT INTO initial_grant_claims (claim_key, user_id, amount, granted_at) VALUES ('email:bob@axpace.app', 'usr_github_bob', 100, ?)`,
		time.Now().UnixNano(),
	)
	rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	_ = dupBuyerHub
	tokBobDup := devLogin(t, srv.URL, "BOB@axpace.app", "Bob Dev")
	bobBalReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/credits/balance", nil)
	bobBalReq.Header.Set("Authorization", "Bearer "+tokBobDup)
	bobBalResp, err := http.DefaultClient.Do(bobBalReq)
	if err != nil {
		t.Fatal(err)
	}
	var bobAcc ledger.Account
	_ = json.NewDecoder(bobBalResp.Body).Decode(&bobAcc)
	bobBalResp.Body.Close()
	if bobAcc.Balance != 0 || bobAcc.FreeBalance != 0 {
		t.Fatalf("duplicate-email account should receive 0 initial grant, got %+v", bobAcc)
	}
}
