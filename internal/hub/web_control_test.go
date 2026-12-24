package hub_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
)

func TestTCPCORSAndPrivateNetworkAccess(t *testing.T) {
	base := startTCP(t)

	// Allowed origin with Private Network Access preflight
	req, _ := http.NewRequest(http.MethodOptions, base+"/axpace/api/spaces", nil)
	req.Header.Set("Origin", "https://axpace.app")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://axpace.app" {
		t.Fatalf("Allow-Origin = %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("Allow-Private-Network = %q", got)
	}

	// Disallowed origin preflight must be rejected
	reqBad, _ := http.NewRequest(http.MethodOptions, base+"/axpace/api/spaces", nil)
	reqBad.Header.Set("Origin", "https://evil.example.com")
	respBad, err := http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin preflight status = %d, want 403", respBad.StatusCode)
	}
}

func TestSpaceCRUDAndPublishSecurity(t *testing.T) {
	home := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{MaxHops: 5, Spaces: []config.Space{}}
	if err := config.Save(home, cfg); err != nil {
		t.Fatal(err)
	}

	sock := tempSock(t)
	h, err := hub.New(hub.Options{
		Socket:  sock,
		HubID:   identity.HubIDOf(priv),
		Key:     priv,
		Public:  config.Public{URL: "https://hub.example.axpace.app", Name: "test-hub"},
		WorkDir: t.TempDir(),
		DB:      newDB(t),
		Reload: func() (*config.Config, error) {
			return config.Load(home)
		},
		SaveConfig: func(c *config.Config) error {
			return config.Save(home, c)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	// Subscribe to SSE events
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/axpace/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	evCh := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				evCh <- strings.TrimPrefix(line, "event: ")
			}
		}
	}()

	select {
	case ev := <-evCh:
		if ev != "ready" {
			t.Fatalf("first sse event = %q, want ready", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sse ready event")
	}

	// 1. Create a gemini (non-native-restrict) CLI space
	workDir := t.TempDir()
	body, _ := json.Marshal(map[string]any{
		"name":        "gem-worker",
		"runner":      "gemini",
		"cwd":         workDir,
		"description": "Gemini helper",
	})
	resp, err := http.Post(srv.URL+"/axpace/api/spaces", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create space status = %d, want 201", resp.StatusCode)
	}

	select {
	case ev := <-evCh:
		if ev != "space.updated" {
			t.Fatalf("expected space.updated, got %q", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for space.updated")
	}

	// 2. Attempting to publish gemini with default process isolation must fail (HasNativeRestrict == false)
	pubUnsafe, _ := json.Marshal(map[string]any{
		"skill":    "Unsafe publish",
		"price":    10,
		"approval": map[string]any{"default": "manual"},
	})
	reqPubUnsafe, _ := http.NewRequest(http.MethodPut, srv.URL+"/axpace/api/spaces/gem-worker/publish", bytes.NewReader(pubUnsafe))
	respPubUnsafe, err := http.DefaultClient.Do(reqPubUnsafe)
	if err != nil {
		t.Fatal(err)
	}
	respPubUnsafe.Body.Close()
	if respPubUnsafe.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsafe publish status = %d, want 400", respPubUnsafe.StatusCode)
	}

	// 3. Publishing with sandbox isolation must succeed
	pubSafe, _ := json.Marshal(map[string]any{
		"skill":     "Safe sandboxed Gemini",
		"tags":      []string{"gemini", "review"},
		"price":     15,
		"approval":  map[string]any{"default": "manual"},
		"isolation": map[string]any{"mode": "sandbox"},
	})
	reqPubSafe, _ := http.NewRequest(http.MethodPut, srv.URL+"/axpace/api/spaces/gem-worker/publish", bytes.NewReader(pubSafe))
	respPubSafe, err := http.DefaultClient.Do(reqPubSafe)
	if err != nil {
		t.Fatal(err)
	}
	var info hub.SpaceInfo
	_ = json.NewDecoder(respPubSafe.Body).Decode(&info)
	respPubSafe.Body.Close()
	if respPubSafe.StatusCode != http.StatusOK {
		t.Fatalf("safe publish status = %d, want 200", respPubSafe.StatusCode)
	}
	if info.PublicURL == "" || info.Publish == nil || info.Publish.Price != 15 {
		t.Fatalf("unexpected SpaceInfo: %+v", info)
	}

	// 4. Default publish price is 10 when ledger is configured and price is omitted, while explicit 0 stays free.
	if cfgWithLedger, err := config.Load(home); err == nil {
		cfgWithLedger.Ledger = config.Ledger{URL: "https://api.axpace.app"}
		if err := config.Save(home, cfgWithLedger); err != nil {
			t.Fatal(err)
		}
	}
	h.SetLedger(config.Ledger{URL: "https://api.axpace.app"})
	createFreeBody, _ := json.Marshal(map[string]any{"name": "echo-def", "runner": "echo", "description": "Default price test"})
	cfResp, err := http.Post(srv.URL+"/axpace/api/spaces", "application/json", bytes.NewReader(createFreeBody))
	if err != nil {
		t.Fatal(err)
	}
	cfResp.Body.Close()
	pubOmit, _ := json.Marshal(map[string]any{"skill": "Default credit exchange", "approval": map[string]any{"default": "manual"}})
	reqPubOmit, _ := http.NewRequest(http.MethodPut, srv.URL+"/axpace/api/spaces/echo-def/publish", bytes.NewReader(pubOmit))
	respPubOmit, err := http.DefaultClient.Do(reqPubOmit)
	if err != nil {
		t.Fatal(err)
	}
	var omitInfo hub.SpaceInfo
	_ = json.NewDecoder(respPubOmit.Body).Decode(&omitInfo)
	respPubOmit.Body.Close()
	if respPubOmit.StatusCode != http.StatusOK || omitInfo.Publish == nil || omitInfo.Publish.Price != config.DefaultPublishPrice {
		t.Fatalf("omitted price with ledger = %+v, want %d", omitInfo.Publish, config.DefaultPublishPrice)
	}
	pubZero, _ := json.Marshal(map[string]any{"skill": "Explicit free", "price": 0, "approval": map[string]any{"default": "manual"}})
	reqPubZero, _ := http.NewRequest(http.MethodPut, srv.URL+"/axpace/api/spaces/echo-def/publish", bytes.NewReader(pubZero))
	respPubZero, err := http.DefaultClient.Do(reqPubZero)
	if err != nil {
		t.Fatal(err)
	}
	var zeroInfo hub.SpaceInfo
	_ = json.NewDecoder(respPubZero.Body).Decode(&zeroInfo)
	respPubZero.Body.Close()
	if respPubZero.StatusCode != http.StatusOK || zeroInfo.Publish == nil || zeroInfo.Publish.Price != 0 {
		t.Fatalf("explicit 0 price = %+v, want 0", zeroInfo.Publish)
	}
	if cfgNoLedger, err := config.Load(home); err == nil {
		cfgNoLedger.Ledger = config.Ledger{}
		_ = config.Save(home, cfgNoLedger)
	}
	h.SetLedger(config.Ledger{})

	// 5. Verify public card carries outsourcing metadata and PublicHandler does NOT expose /axpace/api/*
	pubSrv := httptest.NewServer(h.PublicHandler())
	defer pubSrv.Close()

	cardResp, err := http.Get(pubSrv.URL + "/a/gem-worker/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	var card a2a.AgentCard
	_ = json.NewDecoder(cardResp.Body).Decode(&card)
	cardResp.Body.Close()
	if len(card.Capabilities.Extensions) == 0 {
		t.Fatalf("expected credits extension on public card")
	}
	params := card.Capabilities.Extensions[0].Params
	if params["approval"] != "manual" || params["isolation"] != "sandbox" {
		t.Fatalf("unexpected card extension params: %+v", params)
	}

	leakResp, err := http.Get(pubSrv.URL + "/axpace/api/spaces")
	if err != nil {
		t.Fatal(err)
	}
	leakResp.Body.Close()
	if leakResp.StatusCode != http.StatusNotFound {
		t.Fatalf("public handler leaked admin API: status = %d, want 404", leakResp.StatusCode)
	}

	// 5. Unpublish and delete
	reqUnpub, _ := http.NewRequest(http.MethodDelete, srv.URL+"/axpace/api/spaces/gem-worker/publish", nil)
	respUnpub, _ := http.DefaultClient.Do(reqUnpub)
	respUnpub.Body.Close()
	if respUnpub.StatusCode != http.StatusOK {
		t.Fatalf("unpublish status = %d", respUnpub.StatusCode)
	}

	reqDel, _ := http.NewRequest(http.MethodDelete, srv.URL+"/axpace/api/spaces/gem-worker", nil)
	respDel, _ := http.DefaultClient.Do(reqDel)
	respDel.Body.Close()
	if respDel.StatusCode != http.StatusOK {
		t.Fatalf("delete space status = %d", respDel.StatusCode)
	}
}

func TestTaskArtifactDownload(t *testing.T) {
	db := newDB(t)
	sock := tempSock(t)
	h, err := hub.New(hub.Options{
		Socket: sock,
		HubID:  "hub:arttest",
		Spaces: []config.Space{echo("alpha")},
		DB:     db,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := &a2a.Task{
		ID:        "task-art-1",
		ContextID: "ctx-1",
		Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
		Artifacts: []*a2a.Artifact{
			{
				ID:   "art-1",
				Name: "report.md",
				Parts: a2a.ContentParts{
					func() *a2a.Part {
						p := a2a.NewRawPart([]byte("# Hello Artifact\n"))
						p.Filename = "../../evil.md"
						p.MediaType = "text/markdown"
						return p
					}(),
				},
			},
		},
	}
	if _, err := db.Tasks("alpha").Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h.Handler())
	defer srv.Close()

	listResp, err := http.Get(srv.URL + "/axpace/api/tasks/task-art-1/artifacts")
	if err != nil {
		t.Fatal(err)
	}
	var list []hub.TaskArtifactSummary
	_ = json.NewDecoder(listResp.Body).Decode(&list)
	listResp.Body.Close()
	if len(list) != 1 || list[0].ID != "art-1" {
		t.Fatalf("unexpected artifact list: %+v", list)
	}

	dlResp, err := http.Get(srv.URL + "/axpace/api/tasks/task-art-1/artifacts/art-1/0")
	if err != nil {
		t.Fatal(err)
	}
	dlBody := make([]byte, 64)
	n, _ := dlResp.Body.Read(dlBody)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || string(dlBody[:n]) != "# Hello Artifact\n" {
		t.Fatalf("download failed: %d %q", dlResp.StatusCode, string(dlBody[:n]))
	}
	if disp := dlResp.Header.Get("Content-Disposition"); disp != `attachment; filename="evil.md"` {
		t.Fatalf("unsafe Content-Disposition = %q", disp)
	}
}
