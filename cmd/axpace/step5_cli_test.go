package main

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

type cliMockRemote struct{}

func (cliMockRemote) Execute(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		ans := "ok:" + executor.TextOf(ec.Message)
		art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(ans))
		art.LastChunk = true
		if !yield(art, nil) {
			return
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(ans))), nil)
	}
}

func (cliMockRemote) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

func runStep5CLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("AXPACE_LANG", "en")
	cmd := newRoot()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestStep5CLILoginBridgeHumanRespond(t *testing.T) {
	home := t.TempDir()
	sockDir, err := os.MkdirTemp("/tmp", "axp-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "s.sock")
	t.Setenv("AXPACE_HOME", home)
	t.Setenv("AXPACE_SOCKET", sock)
	t.Setenv("AXPACE_CREDENTIAL_STORE", "file")

	// Start a mock remote A2A server protected by API key.
	var remoteSrv *httptest.Server
	rh := a2asrv.NewHandler(cliMockRemote{}, a2asrv.WithTaskStore(taskstore.NewInMemory(nil)))
	rest := a2asrv.NewRESTHandler(rh)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+a2asrv.WellKnownAgentCardPath, func(w http.ResponseWriter, r *http.Request) {
		card := &a2a.AgentCard{
			Name:                "Duet",
			Description:         "Mock remote A2A",
			Version:             "1.0.0",
			SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(remoteSrv.URL, a2a.TransportProtocolHTTPJSON)},
			SecuritySchemes: a2a.NamedSecuritySchemes{
				"key": a2a.APIKeySecurityScheme{Location: a2a.APIKeySecuritySchemeLocationHeader, Name: "X-API-Key"},
			},
			SecurityRequirements: a2a.SecurityRequirementsOptions{{"key": {}}},
		}
		_ = json.NewEncoder(w).Encode(card)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "cli-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rest.ServeHTTP(w, r)
	})
	remoteSrv = httptest.NewServer(mux)
	defer remoteSrv.Close()

	// 1. Init hub and register remote-a2a, remote-bridge, and human spaces via CLI.
	if out, err := runStep5CLI(t, "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "add", "duet", "--runner", "remote-a2a", "--url", remoteSrv.URL, "--description", "원격 에이전트"); err != nil {
		t.Fatalf("space add duet: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "add", "cloud", "--runner", "remote-bridge", "--description", "원격 브리지"); err != nil {
		t.Fatalf("space add cloud: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "add", "reviewer", "--runner", "human", "--description", "사람 리뷰어"); err != nil {
		t.Fatalf("space add reviewer: %v\n%s", err, out)
	}

	// 2. Login to remote-a2a space and verify `space auth`.
	if out, err := runStep5CLI(t, "space", "login", "duet", "--api-key", "cli-secret"); err != nil {
		t.Fatalf("space login: %v\n%s", err, out)
	}
	authOut, err := runStep5CLI(t, "space", "auth", "duet")
	if err != nil || !strings.Contains(authOut, "stored") {
		t.Fatalf("space auth: err=%v out=%s", err, authOut)
	}

	// 3. Verify `space bridge` outputs token and `--rotate` changes it.
	brOut1, err := runStep5CLI(t, "space", "bridge", "cloud", "--json")
	if err != nil {
		t.Fatalf("space bridge: %v\n%s", err, brOut1)
	}
	var bi1, bi2 hub.BridgeInfo
	if err := json.Unmarshal([]byte(brOut1), &bi1); err != nil || bi1.Token == "" {
		t.Fatalf("bridge json 1: %v %s", err, brOut1)
	}
	brOut2, err := runStep5CLI(t, "space", "bridge", "cloud", "--rotate", "--json")
	if err != nil {
		t.Fatalf("space bridge rotate: %v\n%s", err, brOut2)
	}
	if err := json.Unmarshal([]byte(brOut2), &bi2); err != nil || bi2.Token == "" || bi2.Token == bi1.Token {
		t.Fatalf("bridge rotate failed: old=%q new=%q", bi1.Token, bi2.Token)
	}

	// 4. Run in-process hub so CLI commands talk to it directly over Unix socket.
	cfg, err := config.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(home, config.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h, err := hub.New(hub.Options{
		Socket:      sock,
		DB:          db,
		Reload:      func() (*config.Config, error) { return config.Load(home) },
		Spaces:      cfg.Spaces,
		Credentials: auth.DefaultStore(home),
		FilesDir:    filepath.Join(home, config.FilesDir),
		PollMin:     10 * time.Millisecond,
		PollMax:     50 * time.Millisecond,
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

	// 5. Send to remote-a2a space via CLI and verify authenticated result!
	sendOut, err := runStep5CLI(t, "send", "duet", "안녕 원격")
	if err != nil || !strings.Contains(sendOut, "ok:안녕 원격") {
		t.Fatalf("send duet: err=%v out=%s", err, sendOut)
	}

	// 6. Send to human space asynchronously -> verify inbox shows human section -> respond via CLI!
	asyncOut, err := runStep5CLI(t, "send", "reviewer", "이 문구 괜찮나요?", "--async")
	if err != nil {
		t.Fatalf("send reviewer: %v\n%s", err, asyncOut)
	}
	// Extract task ID from "task <id>  ..."
	fields := strings.Fields(asyncOut)
	if len(fields) < 2 || fields[0] != "task" {
		t.Fatalf("unexpected async send output: %q", asyncOut)
	}
	taskID := fields[1]

	inboxOut, err := runStep5CLI(t, "inbox")
	if err != nil {
		t.Fatalf("inbox: %v\n%s", err, inboxOut)
	}
	if !strings.Contains(inboxOut, "Direct human requests") || !strings.Contains(inboxOut, taskID) {
		t.Fatalf("inbox missing human section:\n%s", inboxOut)
	}

	// Test `axpace respond --edit` with a mock EDITOR script!
	editorScript := filepath.Join(home, "mock-editor.sh")
	if err := os.WriteFile(editorScript, []byte("#!/bin/sh\nprintf '아주 좋습니다!\\n# comment ignored\\n' > \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editorScript)
	t.Setenv("VISUAL", "")

	respOut, err := runStep5CLI(t, "respond", taskID, "--edit")
	if err != nil {
		t.Fatalf("respond --edit: %v\n%s", err, respOut)
	}

	getOut, err := runStep5CLI(t, "task", "get", taskID)
	if err != nil || !strings.Contains(getOut, "아주 좋습니다!") || strings.Contains(getOut, "comment ignored") {
		t.Fatalf("task get after respond: err=%v out=%s", err, getOut)
	}

	// 7. Logout clears credential cleanly.
	if out, err := runStep5CLI(t, "space", "logout", "duet"); err != nil {
		t.Fatalf("space logout: %v\n%s", err, out)
	}
}
