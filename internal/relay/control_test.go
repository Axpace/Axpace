package relay_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

func TestRelayControlTunnelIsolation(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	rs := relay.NewServer(srv.URL)
	defer rs.Close()
	srv.Config.Handler = rs.Handler()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hubID := identity.HubIDOf(priv)

	db, err := store.Open(filepath.Join(t.TempDir(), "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	h, err := hub.New(hub.Options{
		Socket: shortSock(t),
		HubID:  hubID,
		Key:    priv,
		Public: config.Public{URL: relay.HubURL(srv.URL, hubID), Name: "ctrl-hub"},
		DB:     db,
		Spaces: []config.Space{{
			Name:   "echo-pub",
			Runner: config.RunnerEcho,
			Publish: &config.Publish{
				Skill:    "Echo skill",
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}, {
			Name:   "private-space",
			Runner: config.RunnerEcho,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pubClient := &relay.Client{
		RelayURL:   srv.URL,
		Key:        priv,
		Handler:    h.PublicHandler(),
		MinBackoff: 50 * time.Millisecond,
	}
	ctrlClient := &relay.Client{
		RelayURL:   srv.URL,
		Key:        priv,
		Handler:    h.Handler(),
		Control:    true,
		MinBackoff: 50 * time.Millisecond,
	}
	go func() { _ = pubClient.Run(ctx) }()
	go func() { _ = ctrlClient.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rs.HasPublicHub(hubID) && rs.HasControlHub(hubID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !rs.HasPublicHub(hubID) || !rs.HasControlHub(hubID) {
		t.Fatalf("tunnels not ready: public=%v control=%v", rs.HasPublicHub(hubID), rs.HasControlHub(hubID))
	}

	// 1. ControlAuthorizer == nil must fail closed (403 Forbidden)
	resp, err := http.Get(srv.URL + "/c/" + hubID + "/axpace/api/hub")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("nil authorizer status = %d, want 403", resp.StatusCode)
	}

	// 2. Public tunnel must NOT expose admin paths
	pubAdminResp, err := http.Get(srv.URL + "/h/" + hubID + "/axpace/api/spaces")
	if err != nil {
		t.Fatal(err)
	}
	pubAdminResp.Body.Close()
	if pubAdminResp.StatusCode != http.StatusNotFound {
		t.Fatalf("public admin leak status = %d, want 404", pubAdminResp.StatusCode)
	}

	// 3. Configure ControlAuthorizer with owner bearer header check
	rs.ControlAuthorizer = func(r *http.Request, targetHub string) error {
		if targetHub == hubID && r.Header.Get("X-Owner") == "ok" {
			return nil
		}
		return errors.New("forbidden")
	}

	reqDenied, _ := http.NewRequest(http.MethodGet, srv.URL+"/c/"+hubID+"/axpace/api/spaces", nil)
	respDenied, err := http.DefaultClient.Do(reqDenied)
	if err != nil {
		t.Fatal(err)
	}
	respDenied.Body.Close()
	if respDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("denied control request = %d, want 403", respDenied.StatusCode)
	}

	reqOK, _ := http.NewRequest(http.MethodGet, srv.URL+"/c/"+hubID+"/axpace/api/spaces", nil)
	reqOK.Header.Set("X-Owner", "ok")
	respOK, err := http.DefaultClient.Do(reqOK)
	if err != nil {
		t.Fatal(err)
	}
	var spaces []hub.SpaceInfo
	_ = json.NewDecoder(respOK.Body).Decode(&spaces)
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK || len(spaces) != 2 {
		t.Fatalf("authorized control spaces = %d (%d spaces), want 200 (2)", respOK.StatusCode, len(spaces))
	}

	// 4. Control tunnel connect must reject tokens without sub="control"
	badTok, err := identity.SignToken(priv, srv.URL, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + relay.ControlConnectPath
	_, wsResp, wsErr := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + badTok}},
	})
	if wsErr == nil {
		t.Fatalf("expected error connecting control tunnel without sub=control")
	}
	if wsResp != nil && wsResp.StatusCode != http.StatusForbidden {
		t.Fatalf("control connect without sub=control status = %d, want 403", wsResp.StatusCode)
	}
}
