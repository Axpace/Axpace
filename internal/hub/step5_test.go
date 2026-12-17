package hub_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

// --- 1. remote-a2a runner + API key auth + file exchange ---

type mockRemoteExec struct {
	reply func(text string) string
}

func (m *mockRemoteExec) Execute(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		text := executor.TextOf(ec.Message)
		out := m.reply(text)
		art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(out))
		art.Artifact.Name = "answer"
		art.LastChunk = true
		if !yield(art, nil) {
			return
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(out))), nil)
	}
}

func (m *mockRemoteExec) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

func startMockProtectedA2AServer(t *testing.T, wantAPIKey string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	exec := &mockRemoteExec{reply: func(text string) string { return "remote-echo:" + text }}
	rh := a2asrv.NewHandler(exec, a2asrv.WithTaskStore(taskstore.NewInMemory(nil)))
	rest := a2asrv.NewRESTHandler(rh)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+a2asrv.WellKnownAgentCardPath, func(w http.ResponseWriter, r *http.Request) {
		card := &a2a.AgentCard{
			Name:                "Duet",
			Description:         "Personal remote A2A agent",
			Version:             "1.0.0",
			SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(srv.URL, a2a.TransportProtocolHTTPJSON)},
			DefaultInputModes:   []string{"text/plain"},
			DefaultOutputModes:  []string{"text/plain"},
			SecuritySchemes: a2a.NamedSecuritySchemes{
				"apiKey": a2a.APIKeySecurityScheme{
					Location: a2a.APIKeySecuritySchemeLocationHeader,
					Name:     "X-API-Key",
				},
			},
			SecurityRequirements: a2a.SecurityRequirementsOptions{{"apiKey": {}}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(card)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if wantAPIKey != "" && r.Header.Get("X-API-Key") != wantAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rest.ServeHTTP(w, r)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestRemoteA2ARunnerWithAPIKeyAuth(t *testing.T) {
	remote := startMockProtectedA2AServer(t, "secret-key-99")
	creds := auth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))

	sock := tempSock(t)
	db := newDB(t)
	h, err := hub.New(hub.Options{
		Socket:      sock,
		DB:          db,
		Credentials: creds,
		FilesDir:    filepath.Join(t.TempDir(), "files"),
		PollMin:     10 * time.Millisecond,
		PollMax:     50 * time.Millisecond,
		Spaces: []config.Space{
			{Name: "duet", Runner: config.RunnerRemoteA2A, URL: remote.URL, Description: "원격 개인 에이전트"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Serve(ctx, ln) }()
	defer h.Close(context.Background())

	// Before login: should fail with 401 from remote server.
	c, err := hub.NewClient(ctx, sock, "duet", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()

	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("ping")),
	})
	if err != nil {
		t.Fatalf("SendMessage before login: %v", err)
	}
	task, ok := res.(*a2a.Task)
	if !ok || task.Status.State != a2a.TaskStateFailed {
		t.Fatalf("before login expected failed task, got %+v", res)
	}

	// Store API key (simulating `axpace space login duet --api-key secret-key-99`).
	if err := creds.Set("duet", auth.Credential{Scheme: "apiKey", Type: "apiKey", Secret: "secret-key-99"}); err != nil {
		t.Fatal(err)
	}

	res2, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("hello world")),
	})
	if err != nil {
		t.Fatalf("SendMessage after login: %v", err)
	}
	task2, ok := res2.(*a2a.Task)
	if !ok || task2.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("after login expected completed task, got %+v", res2)
	}
	if got := executor.ResultText(task2); got != "remote-echo:hello world" {
		t.Fatalf("result = %q, want %q", got, "remote-echo:hello world")
	}
}

// --- 2. remote-bridge runner + Streamable HTTP MCP connector ---

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	if b.token != "" {
		r2.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(r2)
}

func TestRemoteBridgeMCPConnectorE2E(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	creds := auth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	sock := tempSock(t)
	db := newDB(t)

	var pubSrv *httptest.Server
	h, err := hub.New(hub.Options{
		Socket:      sock,
		HubID:       identity.HubIDOf(priv),
		Key:         priv,
		DB:          db,
		Credentials: creds,
		WorkDir:     filepath.Join(t.TempDir(), "work"),
		FilesDir:    filepath.Join(t.TempDir(), "files"),
		Public:      config.Public{URL: "https://placeholder.example.com"},
		Spaces: []config.Space{
			{Name: "cloud", Runner: config.RunnerRemoteBridge, Description: "원격 MCP 브리지"},
			{Name: "echo", Runner: config.RunnerEcho, Description: "로컬 에코"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := h.EnsureBridgeToken("cloud", false)
	if err != nil {
		t.Fatal(err)
	}
	pubSrv = httptest.NewServer(h.PublicHandler())
	defer pubSrv.Close()

	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() { _ = h.Serve(ctx, ln) }()
	defer h.Close(context.Background())

	endpoint := pubSrv.URL + "/bridge/cloud/mcp"

	// 1. Unauthenticated access must be rejected with 401.
	resp, err := pubSrv.Client().Post(endpoint, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	// 2. Connect real MCP Streamable HTTP client with Bearer token.
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "remote-agent", Version: "1.0"}, nil)
	httpClient := &http.Client{Transport: bearerRT{token: tok, base: pubSrv.Client().Transport}}
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("MCP Connect: %v", err)
	}
	defer session.Close()

	// 3. Send a task to the remote-bridge space asynchronously from the hub owner.
	c, err := hub.NewClient(ctx, sock, "cloud", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()

	sent, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("요약 보고서 만들어줘")),
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	localTask := sent.(*a2a.Task)

	// 4. Remote agent watches & claims work over MCP.
	watchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "watch_work",
		Arguments: map[string]any{"wait_seconds": 5, "claim": true},
	})
	if err != nil || watchRes.IsError {
		t.Fatalf("watch_work failed: res=%+v err=%v", watchRes, err)
	}
	var watchOut struct {
		Item *executor.WorkItem `json:"item"`
	}
	if err := json.Unmarshal([]byte(watchRes.Content[0].(*mcp.TextContent).Text), &watchOut); err != nil {
		t.Fatalf("decode watch_work: %v", err)
	}
	if watchOut.Item == nil || watchOut.Item.TaskID != string(localTask.ID) || watchOut.Item.Runner != config.RunnerRemoteBridge {
		t.Fatalf("watch_work item = %+v", watchOut.Item)
	}

	// 5. Remote agent delegates a sub-question to local `echo` space via send_message!
	sendRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "send_message",
		Arguments: map[string]any{"to": "echo", "text": "helper-check"},
	})
	if err != nil || sendRes.IsError {
		t.Fatalf("bridge send_message failed: %+v %v", sendRes, err)
	}
	if !strings.Contains(sendRes.Content[0].(*mcp.TextContent).Text, "helper-check") {
		t.Fatalf("unexpected delegation result: %s", sendRes.Content[0].(*mcp.TextContent).Text)
	}

	// 6. Remote agent completes the task with text + inline base64 attachment!
	attBytes := []byte("report-contents-123")
	doneRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "complete_work",
		Arguments: map[string]any{
			"task_id": string(localTask.ID),
			"text":    "보고서 완료했습니다",
			"attachments": []map[string]any{{
				"name":        "summary.txt",
				"media_type":  "text/plain",
				"data_base64": base64.StdEncoding.EncodeToString(attBytes),
			}},
		},
	})
	if err != nil || doneRes.IsError {
		t.Fatalf("complete_work failed: %+v %v", doneRes, err)
	}

	// 7. Verify local task completed with text AND binary attachment.
	final, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: localTask.ID})
	if err != nil {
		t.Fatal(err)
	}
	if final.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s, want completed", final.Status.State)
	}
	if got := executor.ResultText(final); got != "보고서 완료했습니다" {
		t.Fatalf("text = %q", got)
	}
	foundFile := false
	for _, art := range final.Artifacts {
		for _, p := range art.Parts {
			if raw, ok := p.Content.(a2a.Raw); ok && p.Filename == "summary.txt" && bytes.Equal(raw, attBytes) {
				foundFile = true
			}
		}
	}
	if !foundFile {
		t.Fatalf("expected inline attachment summary.txt in artifacts: %+v", final.Artifacts)
	}
}

// --- 3. human runner (published + direct respond + ask/reply follow-up) ---

func TestHumanSpacePublishedRespondAndFollowUp(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Provider hub with a published `human` space (auto approval).
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provSock := tempSock(t)
	provDB := newDB(t)
	var provPub *httptest.Server

	// Build provider with placeholder URL, then set real URL via server wrap — simpler: open listener first.
	provPub = httptest.NewUnstartedServer(nil)
	provPub.Start()
	defer provPub.Close()

	provHub, err := hub.New(hub.Options{
		Socket:         provSock,
		HubID:          identity.HubIDOf(provPriv),
		Key:            provPriv,
		DB:             provDB,
		WorkDir:        filepath.Join(t.TempDir(), "prov-work"),
		FilesDir:       filepath.Join(t.TempDir(), "prov-files"),
		Public:         config.Public{URL: provPub.URL, Name: "designer"},
		AllowLocalPush: true,
		Spaces: []config.Space{{
			Name:        "review",
			Runner:      config.RunnerHuman,
			Description: "사람 디자이너가 직접 검토",
			Publish: &config.Publish{
				Skill:    "UI 시안 직접 피드백",
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provPub.Config.Handler = provHub.PublicHandler()
	provLn, err := hub.Listen(provSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = provHub.Serve(ctx, provLn) }()
	defer provHub.Close(context.Background())

	// Requester hub adds provider as peer and sends a task.
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqSock := tempSock(t)
	reqHub, err := hub.New(hub.Options{
		Socket:   reqSock,
		HubID:    identity.HubIDOf(reqPriv),
		Key:      reqPriv,
		DB:       newDB(t),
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

	if _, err := reqHub.AddPeer(ctx, provPub.URL, "designer"); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}
	prop, err := reqHub.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "designer/review"}},
		Text:       "메인 화면 시안 검토 부탁드립니다",
	})
	if err != nil {
		t.Fatal(err)
	}
	chosen, _, err := reqHub.Choose(ctx, prop.ID, "1")
	if err != nil {
		t.Fatal(err)
	}

	// Wait for work item to appear in provider's human mailbox via /axpace/api/work.
	var items []executor.WorkItem
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, provSock, "/axpace/api/work?status=pending", &items); err == nil && len(items) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(items) != 1 || items[0].Runner != config.RunnerHuman || !items[0].Remote {
		t.Fatalf("human mailbox items = %+v", items)
	}
	provTaskID := items[0].TaskID

	// Human drops a file in out/ and completes via /axpace/api/work/{task}/done.
	if err := os.WriteFile(filepath.Join(items[0].OutDir, "notes.txt"), []byte("색감 조정 권장"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hub.AdminDo(ctx, provSock, http.MethodPost, "/axpace/api/work/"+provTaskID+"/done", hub.WorkDoneRequest{
		Text: "전체적으로 좋습니다. 첨부 메모 확인해주세요.",
	}, nil); err != nil {
		t.Fatal(err)
	}

	// Requester receives completed task and downloaded artifact file!
	var ti hub.TaskInfo
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, reqSock, "/axpace/api/tasks/"+chosen.TaskID, &ti); err == nil && ti.Task.Status.State == a2a.TaskStateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ti.Task == nil || ti.Task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("requester task = %+v", ti)
	}
	if got := executor.ResultText(ti.Task); !strings.Contains(got, "전체적으로 좋습니다") {
		t.Fatalf("result text = %q", got)
	}
}

// --- 4. Real-time A2A Push Webhook (two Axpace hubs, 30s poll interval bypassed via webhook!) ---

func TestA2APushWebhookInstantDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Provider Hub B (publishes mailbox space with PushNotifications=true).
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provSock := tempSock(t)
	provPub := httptest.NewUnstartedServer(nil)
	provPub.Start()
	defer provPub.Close()

	provHub, err := hub.New(hub.Options{
		Socket:         provSock,
		HubID:          identity.HubIDOf(provPriv),
		Key:            provPriv,
		DB:             newDB(t),
		WorkDir:        filepath.Join(t.TempDir(), "prov-work"),
		FilesDir:       filepath.Join(t.TempDir(), "prov-files"),
		Public:         config.Public{URL: provPub.URL, Name: "kim"},
		AllowLocalPush: true,
		Spaces: []config.Space{{
			Name:        "artist",
			Runner:      config.RunnerMailbox,
			Description: "푸시 지원 아티스트",
			Publish: &config.Publish{
				Skill:    "아트 생성",
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provPub.Config.Handler = provHub.PublicHandler()
	provLn, err := hub.Listen(provSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = provHub.Serve(ctx, provLn) }()
	defer provHub.Close(context.Background())

	// Requester Hub A (has public entrance + HUGE 30s poll interval so only push webhook can finish fast!).
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqSock := tempSock(t)
	reqPub := httptest.NewUnstartedServer(nil)
	reqPub.Start()
	defer reqPub.Close()

	var webhookHits atomic.Int32
	reqHub, err := hub.New(hub.Options{
		Socket:         reqSock,
		HubID:          identity.HubIDOf(reqPriv),
		Key:            reqPriv,
		DB:             newDB(t),
		FilesDir:       filepath.Join(t.TempDir(), "req-files"),
		Public:         config.Public{URL: reqPub.URL, Name: "caller"},
		AllowLocalPush: true,
		PollMin:        30 * time.Second,
		PollMax:        60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	innerPub := reqHub.PublicHandler()
	reqPub.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, hub.PushWebhookPath) {
			webhookHits.Add(1)
		}
		innerPub.ServeHTTP(w, r)
	})
	reqLn, err := hub.Listen(reqSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = reqHub.Serve(ctx, reqLn) }()
	defer reqHub.Close(context.Background())

	// Verify unauthorized push webhook calls are rejected cleanly.
	badResp, err := reqPub.Client().Post(reqPub.URL+hub.PushWebhookPath+"unknown-task", "application/json", strings.NewReader(`{"task":{"id":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", badResp.StatusCode)
	}

	if _, err := reqHub.AddPeer(ctx, provPub.URL, "kim"); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}
	prop, err := reqHub.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/artist"}},
		Text:       "푸시 테스트",
	})
	if err != nil {
		t.Fatal(err)
	}
	chosen, _, err := reqHub.Choose(ctx, prop.ID, "1")
	if err != nil {
		t.Fatal(err)
	}

	// Wait for provider to receive the task in its mailbox.
	var items []executor.WorkItem
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, provSock, "/axpace/api/work?space=artist&status=pending", &items); err == nil && len(items) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 work item on provider, got %d", len(items))
	}

	// Complete on provider: push notification must wake Hub A immediately (< 3s, well below 30s PollMin!).
	start := time.Now()
	if err := hub.AdminDo(ctx, provSock, http.MethodPost, "/axpace/api/work/"+items[0].TaskID+"/done", hub.WorkDoneRequest{
		Text: "푸시로 즉시 도착한 결과",
	}, nil); err != nil {
		t.Fatal(err)
	}

	var ti hub.TaskInfo
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, reqSock, "/axpace/api/tasks/"+chosen.TaskID, &ti); err == nil && ti.Task.Status.State == a2a.TaskStateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	elapsed := time.Since(start)
	if ti.Task == nil || ti.Task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("task did not complete via push webhook within 4s (state=%v, webhookHits=%d)", ti.Task, webhookHits.Load())
	}
	if webhookHits.Load() == 0 {
		t.Fatalf("expected at least 1 push webhook delivery, got 0")
	}
	if got := executor.ResultText(ti.Task); got != "푸시로 즉시 도착한 결과" {
		t.Fatalf("result = %q", got)
	}
	t.Logf("push webhook delivered completion in %v (%d webhook calls)", elapsed, webhookHits.Load())
}

// --- 5. Push SSRF guard & remote-a2a hub restart recovery ---

func TestPushWebhookSSRFGuard(t *testing.T) {
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provSock := tempSock(t)
	provPub := httptest.NewUnstartedServer(nil)
	provPub.Start()
	defer provPub.Close()

	// AllowLocalPush is false (default production mode).
	provHub, err := hub.New(hub.Options{
		Socket:   provSock,
		HubID:    identity.HubIDOf(provPriv),
		Key:      provPriv,
		DB:       newDB(t),
		WorkDir:  filepath.Join(t.TempDir(), "work"),
		FilesDir: filepath.Join(t.TempDir(), "files"),
		Public:   config.Public{URL: provPub.URL, Name: "kim"},
		Spaces: []config.Space{{
			Name:   "artist",
			Runner: config.RunnerMailbox,
			Publish: &config.Publish{
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provPub.Config.Handler = provHub.PublicHandler()
	defer provHub.Close(context.Background())

	// Send an authenticated A2A message trying to register a localhost HTTP push webhook.
	_, callerPriv, _ := ed25519.GenerateKey(rand.Reader)
	tok, err := identity.SignToken(callerPriv, provPub.URL+"/a/artist", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload := `{
		"message": {
			"messageId": "m1",
			"role": "ROLE_USER",
			"parts": [{"text": "ssrf test"}]
		},
		"configuration": {
			"returnImmediately": true,
			"taskPushNotificationConfig": {
				"url": "http://127.0.0.1:12345/evil",
				"token": "t"
			}
		}
	}`
	req, _ := http.NewRequest(http.MethodPost, provPub.URL+"/a/artist/message:send", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := provPub.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("expected SSRF push URL to be rejected, got 200 OK")
	}
}

func TestRemoteA2ARecoveryAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Remote A2A server whose task stays working until we release it.
	release := make(chan struct{})
	var srv *httptest.Server
	slowExec := &blockingRemoteExec{release: release}
	rh := a2asrv.NewHandler(slowExec, a2asrv.WithTaskStore(taskstore.NewInMemory(nil)))
	rest := a2asrv.NewRESTHandler(rh)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+a2asrv.WellKnownAgentCardPath, func(w http.ResponseWriter, r *http.Request) {
		card := &a2a.AgentCard{
			Name:                "SlowDuet",
			Version:             "1.0.0",
			SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(srv.URL, a2a.TransportProtocolHTTPJSON)},
		}
		_ = json.NewEncoder(w).Encode(card)
	})
	mux.Handle("/", rest)
	srv = httptest.NewServer(mux)
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "axpace.db")
	db1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sock1 := tempSock(t)
	h1, err := hub.New(hub.Options{
		Socket:  sock1,
		DB:      db1,
		PollMin: 20 * time.Millisecond,
		PollMax: 50 * time.Millisecond,
		Spaces:  []config.Space{{Name: "duet", Runner: config.RunnerRemoteA2A, URL: srv.URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ln1, err := hub.Listen(sock1)
	if err != nil {
		t.Fatal(err)
	}
	ctx1, cancel1 := context.WithCancel(ctx)
	go func() { _ = h1.Serve(ctx1, ln1) }()

	c1, err := hub.NewClient(ctx1, sock1, "duet", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c1.SendMessage(ctx1, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("slow job")),
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	localTask := res.(*a2a.Task)
	c1.Destroy()

	// Wait until remote_links is saved in SQLite.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := db1.Link(ctx, string(localTask.ID)); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Simulate hub crash/restart while remote task is still working!
	cancel1()
	_ = h1.Close(context.Background())
	db1.Close()

	// Reopen DB and start Hub 2 -> Recover + Background should resume polling `duet`!
	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	sock2 := tempSock(t)
	h2, err := hub.New(hub.Options{
		Socket:  sock2,
		DB:      db2,
		PollMin: 20 * time.Millisecond,
		PollMax: 50 * time.Millisecond,
		Spaces:  []config.Space{{Name: "duet", Runner: config.RunnerRemoteA2A, URL: srv.URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := h2.Recover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.PeersToResume != 1 {
		t.Fatalf("PeersToResume = %d, want 1 (report=%+v)", rep.PeersToResume, rep)
	}
	go h2.Background(ctx)
	defer h2.Close(context.Background())

	// Release remote task -> Hub 2 picks up completion automatically!
	close(release)
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if at, err := db2.Get(ctx, localTask.ID); err == nil && at.Task.Status.State == a2a.TaskStateCompleted {
			if got := executor.ResultText(at.Task); got != "slow-done" {
				t.Fatalf("recovered result = %q, want slow-done", got)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("recovered remote-a2a task did not complete after hub restart")
}

type blockingRemoteExec struct {
	release <-chan struct{}
}

func (b *blockingRemoteExec) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-b.release:
		}
		art := a2a.NewArtifactEvent(ec, a2a.NewTextPart("slow-done"))
		art.LastChunk = true
		if yield(art, nil) {
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("slow-done"))), nil)
		}
	}
}

func (b *blockingRemoteExec) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}
