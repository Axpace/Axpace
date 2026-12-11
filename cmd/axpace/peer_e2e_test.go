package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

type e2eHub struct {
	h      *hub.Hub
	sock   string
	public string
	dir    string
}

// startPeerHub runs a hub with fake ACP agents. Published agents get a public entrance.
func startPeerHub(t *testing.T, agents ...config.Agent) *e2eHub {
	t.Helper()
	dir := t.TempDir()
	n := &e2eHub{sock: filepath.Join(dir, "axpace.sock"), dir: dir}
	db, err := store.Open(filepath.Join(dir, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	var pubLn net.Listener
	var pub config.Public
	for i := range agents {
		agents[i].Kind, agents[i].Cmd, agents[i].Cwd = config.KindLocalACP, strconv.Quote(bin)+" fake-acp", dir
		if agents[i].Publish != nil && pubLn == nil {
			if pubLn, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			n.public = "http://" + pubLn.Addr().String()
			pub.URL = n.public
		}
	}
	ln, err := hub.Listen(n.sock)
	if err != nil {
		t.Fatal(err)
	}
	n.h, err = hub.New(hub.Options{Socket: n.sock, HubID: identity.HubIDOf(key), Key: key, Public: pub, MaxHops: 3, Agents: agents,
		DB: db, AxpaceBin: bin, LogDir: filepath.Join(dir, "logs"),
		WorkDir: filepath.Join(dir, "work"), FilesDir: filepath.Join(dir, "files"),
		PollMin: 20 * time.Millisecond, PollMax: 200 * time.Millisecond, RefreshEvery: -1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { _ = n.h.Serve(ctx, ln); done <- struct{}{} }()
	if pubLn != nil {
		go func() { _ = n.h.ServePublic(ctx, pubLn); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		<-done
		if pubLn != nil {
			<-done
		}
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = n.h.Close(sctx)
		db.Close()
	})
	return n
}

// Step 4 completion criterion (design §11), with fake agents: A's Claude Code finds B's published
// agent, proposes it, the user confirms, B's agent works in its sandbox and the image file comes
// back to A's Claude Code.
func TestClaudeAsksAnotherPersonsAgent(t *testing.T) {
	ctx := context.Background()
	b := startPeerHub(t, config.Agent{Name: "artist", Description: "캐릭터 컨셉 아트를 그립니다",
		Publish: &config.Publish{Skill: "컨셉 아트", Tags: []string{"art"}, Output: []string{"image/png"},
			Approval: config.Approval{Default: config.ApproveManual}}})
	a := startPeerHub(t, config.Agent{Name: "claude", Description: "게임 개발"})
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}

	// The user plays both people: confirm on A, approve on B, while A's agent waits in its tool call.
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		confirmed, approved := false, false
		for time.Now().Before(deadline) && !(confirmed && approved) {
			time.Sleep(20 * time.Millisecond)
			if !confirmed {
				var ps []*store.Proposal
				if hub.Admin(ctx, a.sock, "/axpace/api/proposals?status=pending", &ps) == nil && len(ps) == 1 {
					if ps[0].From != "claude" || ps[0].Candidates[0].Agent != "kim/artist" {
						t.Errorf("proposal = %+v", ps[0])
					}
					var res hub.ChooseResult
					confirmed = hub.AdminDo(ctx, a.sock, http.MethodPost, "/axpace/api/proposals/"+ps[0].ID+"/choose", map[string]string{"choice": "1"}, &res) == nil
				}
			}
			if !approved {
				var pending []hub.PendingRequest
				if hub.Admin(ctx, b.sock, "/axpace/api/approvals", &pending) == nil && len(pending) == 1 {
					approved = hub.AdminDo(ctx, b.sock, http.MethodPost, "/axpace/api/approvals/"+pending[0].TaskID+"/approve", nil, nil) == nil
				}
			}
		}
	}()

	task := sendTo(t, a.sock, "claude", text("peer draw hero"))
	got := executor.ResultText(task)
	if task.Status.State != a2a.TaskStateCompleted || !strings.HasPrefix(got, "[claude] completed ") {
		t.Fatalf("claude: %s %q %s", task.Status.State, got, executor.TextOf(task.Status.Message))
	}
	file := strings.TrimPrefix(got, "[claude] completed ")
	b2, err := os.ReadFile(file)
	if err != nil || string(b2) != "PNG:hero" {
		t.Fatalf("file %q: %q %v", file, b2, err)
	}
	if !strings.HasPrefix(file, filepath.Join(a.dir, "files")) {
		t.Fatalf("file saved outside A's files folder: %s", file)
	}
	// B's agent worked in its sandbox, not in B's own folder.
	matches, _ := filepath.Glob(filepath.Join(b.dir, "work", "artist", "*", "out", "hero.png"))
	if len(matches) != 1 {
		t.Fatalf("sandbox output: %v", matches)
	}
}

// A published agent has no Axpace tools and can't run shell commands for strangers; the owner's
// own calls to it run as usual.
func TestPublishedAgentIsSandboxed(t *testing.T) {
	ctx := context.Background()
	b := startPeerHub(t, config.Agent{Name: "artist", Publish: &config.Publish{Approval: config.Approval{Default: config.ApproveAuto}}})
	a := startPeerHub(t, config.Agent{Name: "claude"})
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}
	ask := func(text string) *a2a.Task {
		p, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		_, task, err := a.h.Choose(ctx, p.ID, "1")
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for {
			var ti hub.TaskInfo
			if err := hub.Admin(ctx, a.sock, "/axpace/api/tasks/"+string(task.ID), &ti); err != nil {
				t.Fatal(err)
			}
			if ti.Task.Status.State.Terminal() || ti.Task.Status.State == a2a.TaskStateInputRequired || time.Now().After(deadline) {
				return ti.Task
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if got := executor.ResultText(ask("ask 빌드 폴더 지우기")); got != "[artist] 거절됨" {
		t.Fatalf("shell permission: %q", got)
	}
	if got := executor.ResultText(ask("mcp?")); got != "[artist] axpace 없음" {
		t.Fatalf("mcp: %q", got)
	}

	// The owner's own call to the same agent is not sandboxed: it has the Axpace tools and needs
	// no approval.
	own := sendTo(t, b.sock, "artist", a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("mcp?")))
	if got := executor.ResultText(own); got != "[artist] axpace 있음" {
		t.Fatalf("owner's call: %q (%s)", got, own.Status.State)
	}
}
