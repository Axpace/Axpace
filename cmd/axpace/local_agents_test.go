package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

// The test binary doubles as the fake ACP agent and as `axpace mcp`, which the hub starts for agents.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "fake-acp":
			runFakeACP()
			return
		case "mcp":
			if err := newRoot().Execute(); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func startLocalHub(t *testing.T, names ...string) (sock string, db *store.DB) {
	t.Helper()
	dir := t.TempDir()
	sock = filepath.Join(dir, "axpace.sock")
	var err error
	db, err = store.Open(filepath.Join(dir, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var agents []config.Agent
	for _, n := range names {
		agents = append(agents, config.Agent{
			Name: n, Kind: config.KindLocalACP, Description: "fake " + n,
			Cmd: strconv.Quote(bin) + " fake-acp", Cwd: dir,
		})
	}
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{Socket: sock, HubID: "hub:test", MaxHops: 3, Agents: agents,
		DB: db, AxpaceBin: bin, LogDir: filepath.Join(dir, "logs")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = h.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = h.Close(sctx)
		db.Close()
	})
	return sock, db
}

func sendTo(t *testing.T, sock, to string, msg *a2a.Message) *a2a.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := hub.NewClient(ctx, sock, to, hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatalf("send to %s: %v", to, err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("expected task, got %T", res)
	}
	return task
}

func text(s string) *a2a.Message { return a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(s)) }

// Step 3 completion criterion: a local agent hands work to another local agent through the
// hub's MCP tools and gets the result back (Claude Code → Codex, played by fake ACP agents).
func TestLocalAgentDelegatesThroughMCP(t *testing.T) {
	sock, db := startLocalHub(t, "claude", "codex")

	task := sendTo(t, sock, "claude", text("@codex 테스트 돌려줘"))
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s: %s %s", task.Status.State, executor.ResultText(task), executor.TextOf(task.Status.Message))
	}
	want := "[claude] codex의 답: [codex] 테스트 돌려줘"
	if got := executor.ResultText(task); got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}

	// codex's task is stored with who sent it and which task it was part of.
	found, err := db.Find(context.Background(), store.Query{Agent: "codex"})
	if err != nil || len(found) != 1 {
		t.Fatalf("codex tasks = %v, %v", found, err)
	}
	first := found[0].Task.History[0]
	if first.Metadata[executor.MetaFrom] != "agent:claude" {
		t.Errorf("from = %v", first.Metadata[executor.MetaFrom])
	}
	if first.Metadata[executor.MetaParentTask] != string(task.ID) {
		t.Errorf("parentTask = %v, want %s", first.Metadata[executor.MetaParentTask], task.ID)
	}
	if executor.Hops(first) != 1 {
		t.Errorf("hops = %v, want 1", first.Metadata[executor.MetaHops])
	}
}

// A permission request waits in the inbox (input-required) until the user replies.
func TestPermissionWaitsForReply(t *testing.T) {
	sock, db := startLocalHub(t, "claude")

	task := sendTo(t, sock, "claude", text("ask 빌드 폴더 지우기"))
	if task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("state = %s, want input-required", task.Status.State)
	}
	inbox, err := db.Find(context.Background(), store.Query{State: a2a.TaskStateInputRequired})
	if err != nil || len(inbox) != 1 || inbox[0].Task.ID != task.ID {
		t.Fatalf("inbox = %v, %v", inbox, err)
	}

	reply := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("once"))
	done := sendTo(t, sock, "claude", reply)
	if done.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("after reply: %s %s", done.Status.State, executor.TextOf(done.Status.Message))
	}
	if got := executor.ResultText(done); got != "[claude] 허락받음: 빌드 폴더 지우기" {
		t.Fatalf("reply = %q", got)
	}
}
