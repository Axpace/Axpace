package directory_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/identity"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func signedCardBytes(t *testing.T, priv ed25519.PrivateKey, hubURL, spaceName string) json.RawMessage {
	t.Helper()
	card := &a2a.AgentCard{
		Name:                spaceName,
		Description:         "test " + spaceName,
		Version:             "0.1.0",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(hubURL+"/a/"+spaceName, a2a.TransportProtocolHTTPJSON)},
		DefaultInputModes:   []string{"text/plain"},
		DefaultOutputModes:  []string{"text/plain"},
	}
	signer, err := identity.CardSigner(priv, hubURL+catalog.JWKSPath)
	if err != nil {
		t.Fatal(err)
	}
	prod := a2asrv.NewSignedCardProducer(
		a2asrv.AgentCardProducerFn(func(context.Context) (*a2a.AgentCard, error) { return card, nil }),
		func(context.Context) ([]*a2acrypto.Signer, error) { return []*a2acrypto.Signer{signer}, nil },
	)
	rec := httptest.NewRecorder()
	a2asrv.NewAgentCardHandler(prod).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/agent-card.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("signed card handler = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes()
}

func registerTestHub(t *testing.T, dirURL string, nowFn func() time.Time, spaceNames ...string) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hubID := identity.HubIDOf(priv)

	var hubSrv *httptest.Server
	hubSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != catalog.DirectoryPath {
			http.NotFound(w, r)
			return
		}
		var cards []json.RawMessage
		for _, sp := range spaceNames {
			cards = append(cards, signedCardBytes(t, priv, hubSrv.URL, sp))
		}
		dir := catalog.Directory{
			HubID:  hubID,
			Name:   "testhub",
			JWKS:   identity.JWKS{Keys: []identity.JWK{identity.PublicJWK(priv.Public().(ed25519.PublicKey))}},
			Agents: cards,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(dir)
	}))
	defer hubSrv.Close()

	dc := &directory.Client{URL: dirURL, Key: priv, Now: nowFn}
	if _, err := dc.Register(context.Background(), hubSrv.URL); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	return hubID
}

func TestDirectoryHealthStatsCORSAndRateLimit(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = true
	ds.SearchRatePerMin = 4 // burst = max(4/4, 1) = 1
	ds.RegisterRatePerMin = 4
	srv.Config.Handler = ds.Handler()

	// Register one hub with two agents and verify SQL JSON1 aggregation in /v1/stats and /healthz.
	registerTestHub(t, srv.URL, nil, "art", "review")

	// Health endpoint.
	resp, err := srv.Client().Get(srv.URL + directory.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("health status=%d cors=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	resp.Body.Close()

	// Stats endpoint.
	resp, err = srv.Client().Get(srv.URL + directory.StatsPath)
	if err != nil {
		t.Fatal(err)
	}
	var st directory.Stats
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.Service != "axpace-directory" || st.Hubs != 1 || st.Agents != 2 {
		t.Fatalf("stats = %+v, want hubs=1 agents=2", st)
	}

	// Rate limiting on /v1/search: spoofing X-Forwarded-For must NOT bypass rate limits when TrustProxy=false.
	hit429 := false
	for i := range 5 {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+directory.SearchPath+"?q=art", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100."+string(rune('1'+i)))
		r, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode == http.StatusTooManyRequests {
			hit429 = true
		}
		r.Body.Close()
	}
	if !hit429 {
		t.Fatal("expected 429 Too Many Requests even with spoofed X-Forwarded-For headers")
	}
}

func TestDirectorySSRFGuard(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = false
	ds.RegisterRatePerMin = -1
	srv.Config.Handler = ds.Handler()

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, badURL := range []string{
		"http://example.com",
		"https://:8080",
		"https://localhost",
		"https://localhost.",
		"https://127.0.0.1",
		"https://192.168.1.50",
		"https://10.0.0.1",
		"https://100.64.0.1",
		"https://0.0.0.1",
		"https://[fe80::1%25eth0]",
		"https://user:pass@8.8.8.8",
		"https://8.8.8.8?a=1",
		"https://8.8.8.8#frag",
	} {
		tok, _ := identity.SignToken(priv, srv.URL, "", time.Now())
		req, _ := http.NewRequest(http.MethodPost, srv.URL+directory.RegisterPath, strings.NewReader(`{"url":"`+badURL+`"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("url %q: status = %d, want 400", badURL, resp.StatusCode)
		}
	}

	// Verify HTTP 302 redirect to localhost metadata/loopback is blocked even for a public IP target.
	redirectFollowed := false
	ds.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "127.0.0.1:9999" {
				redirectFollowed = true
			}
			return &http.Response{
				StatusCode: http.StatusFound,
				Status:     "302 Found",
				Header:     http.Header{"Location": {"http://127.0.0.1:9999/axpace/agents"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	}
	tok, _ := identity.SignToken(priv, srv.URL, "", time.Now())
	req, _ := http.NewRequest(http.MethodPost, srv.URL+directory.RegisterPath, strings.NewReader(`{"url":"https://8.8.8.8"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("redirect target status = %d, want 400", resp.StatusCode)
	}
	if redirectFollowed {
		t.Fatal("SSRF guard followed 302 redirect to 127.0.0.1:9999")
	}
}

func TestDirectoryEffectiveURL(t *testing.T) {
	t.Setenv("AXPACE_DIRECTORY", "")
	if got := (config.Directory{}).EffectiveURL("https://directory.axpace.app"); got != "https://directory.axpace.app" {
		t.Fatalf("default = %q", got)
	}
	if got := (config.Directory{Disabled: true}).EffectiveURL("https://directory.axpace.app"); got != "" {
		t.Fatalf("disabled = %q, want empty", got)
	}
	if got := (config.Directory{URL: "https://custom.example.com/"}).EffectiveURL("https://directory.axpace.app"); got != "https://custom.example.com" {
		t.Fatalf("custom = %q", got)
	}
	t.Setenv("AXPACE_DIRECTORY", "off")
	if got := (config.Directory{URL: "https://custom.example.com"}).EffectiveURL("https://directory.axpace.app"); got != "" {
		t.Fatalf("env off = %q, want empty", got)
	}
	t.Setenv("AXPACE_DIRECTORY", "https://override.example.com")
	if got := (config.Directory{Disabled: true}).EffectiveURL("https://directory.axpace.app"); got != "https://override.example.com" {
		t.Fatalf("env override = %q", got)
	}
}

func TestDirectoryPrune(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	var mu sync.Mutex
	now := time.Now().UTC().Add(-10 * 24 * time.Hour)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = true
	ds.Now = nowFn
	srv.Config.Handler = ds.Handler()

	// Empty DB prunes 0 rows.
	n, err := ds.Prune(context.Background(), 24*time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("Prune empty = %d, %v", n, err)
	}

	// Register one stale hub at t-10d, advance clock 10 days, register one fresh hub.
	staleID := registerTestHub(t, srv.URL, nowFn, "stale-art")
	mu.Lock()
	now = now.Add(10 * 24 * time.Hour)
	mu.Unlock()
	freshID := registerTestHub(t, srv.URL, nowFn, "fresh-art")

	n, err = ds.Prune(context.Background(), 7*directory.StaleAfter)
	if err != nil || n != 1 {
		t.Fatalf("Prune = %d (want 1), err = %v", n, err)
	}
	res, err := ds.Search(context.Background(), "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].HubID != freshID || res[0].HubID == staleID {
		t.Fatalf("remaining after Prune = %+v, want only %s", res, freshID)
	}
}

func TestDirectoryExtraAudiences(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), "https://api.axpace.app")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = true
	ds.ExtraAudiences = []string{"https://directory.axpace.app/"}
	srv.Config.Handler = ds.Handler()

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hubID := identity.HubIDOf(priv)

	var hubSrv *httptest.Server
	hubSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != catalog.DirectoryPath {
			http.NotFound(w, r)
			return
		}
		dir := catalog.Directory{
			HubID:  hubID,
			Name:   "alias-hub",
			JWKS:   identity.JWKS{Keys: []identity.JWK{identity.PublicJWK(priv.Public().(ed25519.PublicKey))}},
			Agents: []json.RawMessage{signedCardBytes(t, priv, hubSrv.URL, "review")},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(dir)
	}))
	defer hubSrv.Close()

	sendRegister := func(aud string) int {
		tok, err := identity.SignToken(priv, aud, "", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		body := `{"url":"` + hubSrv.URL + `"}`
		req, err := http.NewRequest(http.MethodPost, srv.URL+directory.RegisterPath, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := sendRegister("https://directory.axpace.app"); code != http.StatusOK {
		t.Fatalf("alias audience status = %d, want 200", code)
	}
	if code := sendRegister("https://api.axpace.app"); code != http.StatusOK {
		t.Fatalf("primary audience status = %d, want 200", code)
	}
	if code := sendRegister("https://evil.example.com"); code != http.StatusUnauthorized {
		t.Fatalf("untrusted audience status = %d, want 401", code)
	}
}
