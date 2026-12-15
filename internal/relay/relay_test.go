package relay_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

func shortSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "axp-r-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func TestRelayAuthAndOffline(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	rs := relay.NewServer(srv.URL)
	defer rs.Close()
	srv.Config.Handler = rs.Handler()

	// Missing token -> 401.
	resp, err := srv.Client().Get(srv.URL + relay.ConnectPath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", resp.StatusCode)
	}

	// Wrong audience -> 401.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	badTok, _ := identity.SignToken(priv, "https://other-relay.example.com", "", time.Now())
	req, _ := http.NewRequest(http.MethodGet, srv.URL+relay.ConnectPath, nil)
	req.Header.Set("Authorization", "Bearer "+badTok)
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong aud status = %d, want 401", resp.StatusCode)
	}

	// Offline hub -> 502.
	resp, err = srv.Client().Get(srv.URL + "/h/hub:0000000000000000/axpace/agents")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("offline hub status = %d, want 502", resp.StatusCode)
	}

	// Health endpoint -> 200.
	resp, err = srv.Client().Get(srv.URL + relay.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}
}

func TestRelayTwoHubA2AAndDirectoryE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Start Relay server.
	relaySrv := httptest.NewUnstartedServer(nil)
	relaySrv.Start()
	defer relaySrv.Close()
	rs := relay.NewServer(relaySrv.URL)
	defer rs.Close()
	relaySrv.Config.Handler = rs.Handler()

	// 2. Start Provider Hub B with NO public TCP listener — only outbound relay connection!
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provID := identity.HubIDOf(provPriv)
	provPublicURL := relay.HubURL(relaySrv.URL, provID)
	provDB, err := store.Open(filepath.Join(t.TempDir(), "prov.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer provDB.Close()
	provSock := shortSock(t)
	provHub, err := hub.New(hub.Options{
		Socket:         provSock,
		HubID:          provID,
		Key:            provPriv,
		DB:             provDB,
		WorkDir:        filepath.Join(t.TempDir(), "work"),
		FilesDir:       filepath.Join(t.TempDir(), "files"),
		Public:         config.Public{URL: provPublicURL, Name: "kim"},
		AllowLocalPush: true,
		Spaces: []config.Space{{
			Name:        "artist",
			Runner:      config.RunnerEcho,
			Description: "릴레이 뒤의 에코 스페이스",
			Publish: &config.Publish{
				Skill:    "테스트 에코",
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer provHub.Close(context.Background())

	connectedCh := make(chan struct{}, 1)
	rc := &relay.Client{
		RelayURL:   relaySrv.URL,
		Key:        provPriv,
		Handler:    provHub.PublicHandler(),
		HTTPClient: relaySrv.Client(),
		MinBackoff: 50 * time.Millisecond,
		MaxBackoff: 200 * time.Millisecond,
		OnStatus: func(st relay.Status) {
			provHub.SetRelayStatus(st)
			if st.Connected {
				select {
				case connectedCh <- struct{}{}:
				default:
				}
			}
		},
	}
	go func() { _ = rc.Run(ctx) }()

	select {
	case <-connectedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("provider hub did not connect to relay in time")
	}
	if rs.ConnectedHubs() != 1 {
		t.Fatalf("ConnectedHubs = %d, want 1", rs.ConnectedHubs())
	}

	// 3. Verify direct single-card fetch also resolves JWKS under /h/<hub-id>/axpace/jwks.json!
	singlePeer, err := catalog.Fetch(ctx, relaySrv.Client(), provPublicURL+"/a/artist")
	if err != nil || singlePeer.HubID != provID {
		t.Fatalf("catalog.Fetch single card via relay: peer=%+v err=%v", singlePeer, err)
	}

	// 4. Verify central directory accepts registering a relayed hub URL (/h/<hub-id>)!
	dirSrv := httptest.NewUnstartedServer(nil)
	dirSrv.Start()
	defer dirSrv.Close()
	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), dirSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = true
	dirSrv.Config.Handler = ds.Handler()

	dc := &directory.Client{URL: dirSrv.URL, Key: provPriv}
	entry, err := dc.Register(ctx, provPublicURL)
	if err != nil || entry.HubID != provID || len(entry.Agents) != 1 {
		t.Fatalf("directory.Register relayed hub: entry=%+v err=%v", entry, err)
	}

	// 5. Requester Hub A adds Provider Hub B using its relay URL and sends a standard A2A task!
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqDB, err := store.Open(filepath.Join(t.TempDir(), "req.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer reqDB.Close()
	reqSock := shortSock(t)
	reqHub, err := hub.New(hub.Options{
		Socket:   reqSock,
		HubID:    identity.HubIDOf(reqPriv),
		Key:      reqPriv,
		DB:       reqDB,
		FilesDir: filepath.Join(t.TempDir(), "req-files"),
		PollMin:  20 * time.Millisecond,
		PollMax:  50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqLn, err := hub.Listen(reqSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = reqHub.Serve(ctx, reqLn) }()
	defer reqHub.Close(context.Background())

	if _, err := reqHub.AddPeer(ctx, provPublicURL, "kim"); err != nil {
		t.Fatalf("AddPeer via relay: %v", err)
	}
	prop, err := reqHub.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/artist"}},
		Text:       "hello through relay",
	})
	if err != nil {
		t.Fatal(err)
	}
	chosen, _, err := reqHub.Choose(ctx, prop.ID, "1")
	if err != nil {
		t.Fatal(err)
	}

	var ti hub.TaskInfo
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, reqSock, "/axpace/api/tasks/"+chosen.TaskID, &ti); err == nil && ti.Task.Status.State == a2a.TaskStateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ti.Task == nil || ti.Task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("task did not complete via relay: %+v", ti)
	}
	if got := executor.ResultText(ti.Task); !strings.Contains(got, "hello through relay") {
		t.Fatalf("result = %q", got)
	}

	// 6. Test reconnect: drop relay-side sessions and verify client automatically reconnects!
	_ = rs.Close()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rs.ConnectedHubs() == 1 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("relay client did not reconnect after session drop")
}
