package hub_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

const token = "test-token"

func startHub(t *testing.T, agents ...config.Agent) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	h, err := hub.New(hub.Options{BaseURL: base, LocalToken: token, HubID: "hub:test", MaxHops: 2, Agents: agents})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = h.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return base
}

func echo(name string) config.Agent { return config.Agent{Name: name, Kind: config.KindEcho} }

func send(t *testing.T, base, to, text string) *a2a.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := hub.NewClient(ctx, base+"/a/"+to, token)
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

func TestAuthRequired(t *testing.T) {
	base := startHub(t, echo("alpha"))

	// Agent card is readable without a token.
	card, err := agentcard.DefaultResolver.Resolve(context.Background(), base+"/a/alpha")
	if err != nil {
		t.Fatal(err)
	}
	if card.Name != "alpha" || card.SupportedInterfaces[0].URL != base+"/a/alpha" {
		t.Fatalf("card = %+v", card)
	}

	resp, err := http.Post(base+"/a/alpha/message:send", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestUnknownKindRejected(t *testing.T) {
	_, err := hub.New(hub.Options{BaseURL: "http://x", LocalToken: "t", Agents: []config.Agent{{Name: "c", Kind: config.KindLocalACP}}})
	if err == nil || !strings.Contains(err.Error(), "3단계") {
		t.Fatalf("err = %v", err)
	}
}

func adminTasks(t *testing.T, base string) []hub.TaskInfo {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/axpace/api/tasks", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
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
