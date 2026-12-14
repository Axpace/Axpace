package hub_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

// tempSock returns a short Unix socket path that stays under macOS's 104-byte sun_path limit.
func tempSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "axp-")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	return filepath.Join(dir, "s.sock")
}

func startHub(t *testing.T, agents ...config.Agent) string {
	t.Helper()
	sock := tempSock(t)
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{Socket: sock, HubID: "hub:test", MaxHops: 2, Agents: agents, DB: newDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = h.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return sock
}

func newDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func echo(name string) config.Agent { return config.Agent{Name: name, Kind: config.KindEcho} }

func send(t *testing.T, sock, to, text string) *a2a.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := hub.NewClient(ctx, sock, to, hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))})
	if err != nil {
		t.Fatalf("send to %s: %v", to, err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("expected task, got %T", res)
	}
	return task
}

func TestEchoRoundTrip(t *testing.T) {
	base := startHub(t, echo("alpha"))
	task := send(t, base, "alpha", "안녕")
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s", task.Status.State)
	}
	if got := executor.ResultText(task); got != "[alpha] 안녕" {
		t.Fatalf("reply = %q", got)
	}
}

// Step 2 completion criterion: agent A sends a request to agent B through the hub and gets B's answer back.
func TestAgentToAgentThroughHub(t *testing.T) {
	base := startHub(t, echo("alpha"), echo("beta"))
	task := send(t, base, "alpha", "@beta 안녕")
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s: %s", task.Status.State, executor.ResultText(task))
	}
	want := "[alpha] beta의 답: [beta] 안녕"
	if got := executor.ResultText(task); got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}

	// The hub sees both tasks, and B's task records that A sent it, with A's task as parent.
	tasks := adminTasks(t, base)
	if len(tasks) != 2 {
		t.Fatalf("hub has %d tasks, want 2", len(tasks))
	}
	var betaTask *a2a.Task
	for _, ti := range tasks {
		if ti.Agent == "beta" {
			betaTask = ti.Task
		}
	}
	if betaTask == nil {
		t.Fatal("no task on beta")
	}
	first := betaTask.History[0]
	if first.Metadata[executor.MetaFrom] != "agent:alpha" {
		t.Errorf("from = %v", first.Metadata[executor.MetaFrom])
	}
	if first.Metadata[executor.MetaParentTask] != string(task.ID) {
		t.Errorf("parentTask = %v, want %s", first.Metadata[executor.MetaParentTask], task.ID)
	}
}

func TestHopLimit(t *testing.T) {
	// alpha → beta → alpha → beta ... is cut off by MaxHops=2.
	base := startHub(t, echo("alpha"), echo("beta"), echo("gamma"))
	task := send(t, base, "alpha", "@beta @gamma @alpha 안녕")
	if task.Status.State != a2a.TaskStateFailed {
		t.Fatalf("state = %s, want failed: %s", task.Status.State, executor.ResultText(task))
	}
}

func TestSocketIsOwnerOnly(t *testing.T) {
	sock := startHub(t, echo("alpha"))
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 600", perm)
	}
	// A second hub on the same socket refuses to start.
	if _, err := hub.Listen(sock); err == nil {
		t.Fatal("second Listen succeeded")
	}
}

func TestCardAndUnknownAgentHeader(t *testing.T) {
	sock := startHub(t, echo("alpha"))
	c := hub.SocketHTTPClient(sock)

	resp, err := c.Get(hub.InternalBase + "/a/alpha")
	if err != nil {
		t.Fatal(err)
	}
	var card a2a.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if card.Name != "alpha" {
		t.Fatalf("card = %+v", card)
	}

	req, _ := http.NewRequest(http.MethodPost, hub.InternalBase+"/a/alpha/message:send", strings.NewReader(`{}`))
	req.Header.Set(hub.AgentHeader, "ghost")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
}

func TestUnknownKindRejected(t *testing.T) {
	_, err := hub.New(hub.Options{Socket: "/tmp/x.sock", DB: newDB(t), Agents: []config.Agent{{Name: "c", Kind: config.KindRemoteA2A}}})
	if err == nil || !strings.Contains(err.Error(), "peer add") {
		t.Fatalf("err = %v", err)
	}
	_, err = hub.New(hub.Options{Socket: "/tmp/x.sock", DB: newDB(t), Agents: []config.Agent{{Name: "c", Kind: "unknown-kind"}}})
	if err == nil {
		t.Fatalf("unknown kind: expected error")
	}
	h, err := hub.New(hub.Options{Socket: "/tmp/x.sock", DB: newDB(t), Agents: []config.Agent{{Name: "c", Kind: config.KindLocal}}})
	if err != nil {
		t.Fatalf("local kind: err = %v", err)
	}
	_ = h.Close(context.Background())
}

func adminTasks(t *testing.T, sock string) []hub.TaskInfo {
	t.Helper()
	resp, err := hub.SocketHTTPClient(sock).Get(hub.InternalBase + "/axpace/api/tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []hub.TaskInfo
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestShutdownRequest(t *testing.T) {
	sock := tempSock(t)
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	h, err := hub.New(hub.Options{Socket: sock, DB: newDB(t), OnShutdown: func() { close(stopped) }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Serve(ctx, ln) }()
	resp, err := hub.SocketHTTPClient(sock).Post(hub.InternalBase+"/axpace/api/shutdown", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("OnShutdown not called")
	}
}

// Agents added or removed while the hub runs are served or gone right away, without a restart.
func TestSetAgentsWhileRunning(t *testing.T) {
	sock := tempSock(t)
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{Socket: sock, DB: newDB(t), Agents: []config.Agent{echo("alpha")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Serve(ctx, ln) }()

	ch := h.SetAgents([]config.Agent{echo("alpha"), echo("beta")})
	if len(ch.Added) != 1 || ch.Added[0] != "beta" || len(ch.Removed) != 0 || len(ch.Updated) != 0 {
		t.Fatalf("changes = %+v", ch)
	}
	if got := executor.ResultText(send(t, sock, "alpha", "@beta 안녕")); got != "[alpha] beta의 답: [beta] 안녕" {
		t.Fatalf("reply = %q", got)
	}

	ch = h.SetAgents([]config.Agent{echo("beta")})
	if len(ch.Removed) != 1 || ch.Removed[0] != "alpha" {
		t.Fatalf("changes = %+v", ch)
	}
	resp, err := hub.SocketHTTPClient(sock).Get(hub.InternalBase + "/a/alpha")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("removed agent card status = %d", resp.StatusCode)
	}

	ch = h.SetAgents([]config.Agent{{Name: "beta", Kind: config.KindEcho, Description: "바뀜"}, {Name: "bad", Kind: config.KindRemoteA2A}})
	if len(ch.Updated) != 1 || ch.Failed["bad"] == "" {
		t.Fatalf("changes = %+v", ch)
	}
}
