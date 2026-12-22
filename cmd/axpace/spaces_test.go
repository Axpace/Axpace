package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/mcpserver"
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

func startLocalHub(t *testing.T, names ...string) (sock, home string, db *store.DB) {
	t.Helper()
	home = t.TempDir()
	sock = tempSock(t)
	var err error
	db, err = store.Open(filepath.Join(home, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	var spaces []config.Space
	for _, n := range names {
		cwd := filepath.Join(home, "work-"+n)
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		spaces = append(spaces, config.Space{
			Name: n, Runner: config.RunnerMailbox, Description: "mailbox " + n, Cwd: cwd,
		})
	}
	if err := config.Save(home, &config.Config{Socket: sock, MaxHops: 3, Spaces: spaces}); err != nil {
		t.Fatal(err)
	}
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{
		Socket: sock, HubID: "hub:test", MaxHops: 3, Spaces: spaces,
		DB: db, FilesDir: filepath.Join(home, "files"),
	})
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
	return sock, home, db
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

func watchAndClaim(ctx context.Context, sock, space string) (executor.WorkItem, error) {
	q := url.Values{"space": {space}, "status": {executor.WorkPending}, "wait": {"10"}}
	var items []executor.WorkItem
	if err := hub.Admin(ctx, sock, "/axpace/api/work?"+q.Encode(), &items); err != nil {
		return executor.WorkItem{}, err
	}
	if len(items) == 0 {
		return executor.WorkItem{}, context.DeadlineExceeded
	}
	var claimed executor.WorkItem
	if err := hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+items[0].TaskID+"/claim", nil, &claimed); err != nil {
		return executor.WorkItem{}, err
	}
	return claimed, nil
}

func runCLI(t *testing.T, home, sock string, args ...string) string {
	t.Helper()
	t.Setenv("AXPACE_HOME", home)
	t.Setenv("AXPACE_SOCKET", sock)
	t.Setenv("AXPACE_LANG", "en")
	cmd := newRoot()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("axpace %v failed: %v\noutput: %s", args, err, buf.String())
	}
	return buf.String()
}

func writeFakeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A mailbox space pulls work via `axpace work`, delegates to another space via MCP,
// and returns the combined result with parentTask and hops preserved.
func TestMailboxSpaceDelegatesThroughMCP(t *testing.T) {
	sock, _, db := startLocalHub(t, "claude", "codex")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Connect an in-memory MCP client for claude (same tools as `axpace mcp --as claude`).
	ct, st := mcp.NewInMemoryTransports()
	srv := mcpserver.New(&mcpserver.Server{Socket: sock, Space: "claude"})
	go func() { _ = srv.Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-claude", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	// Codex worker watches its mailbox, claims the task, and reports completion.
	codexDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, sock, "codex")
		if err != nil {
			codexDone <- err
			return
		}
		codexDone <- hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
			hub.WorkDoneRequest{Text: "[codex] " + item.Text}, nil)
	}()

	// Claude worker uses MCP tools: watch_work(claim=true) → send_message(codex) → complete_work.
	claudeDone := make(chan error, 1)
	go func() {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "watch_work",
			Arguments: map[string]any{"wait_seconds": 10, "claim": true},
		})
		if err != nil {
			claudeDone <- err
			return
		}
		var watched struct {
			Item *executor.WorkItem `json:"item"`
		}
		if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &watched); err != nil || watched.Item == nil {
			claudeDone <- err
			return
		}
		body := strings.TrimPrefix(watched.Item.Text, "@codex ")
		sres, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "send_message",
			Arguments: map[string]any{"to": "codex", "text": body, "wait_seconds": 10},
		})
		if err != nil {
			claudeDone <- err
			return
		}
		var sub mcpserver.TaskOut
		if err := json.Unmarshal([]byte(sres.Content[0].(*mcp.TextContent).Text), &sub); err != nil {
			claudeDone <- err
			return
		}
		_, err = cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "complete_work",
			Arguments: map[string]any{"task_id": watched.Item.TaskID, "text": "[claude] codex의 답: " + sub.Result},
		})
		claudeDone <- err
	}()

	task := sendTo(t, sock, "claude", text("@codex 테스트 돌려줘"))
	if err := <-codexDone; err != nil {
		t.Fatalf("codex worker: %v", err)
	}
	if err := <-claudeDone; err != nil {
		t.Fatalf("claude worker: %v", err)
	}
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s: %s %s", task.Status.State, executor.ResultText(task), executor.TextOf(task.Status.Message))
	}
	want := "[claude] codex의 답: [codex] 테스트 돌려줘"
	if got := executor.ResultText(task); got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}

	// codex's task records who sent it and which parent task it belonged to.
	found, err := db.Find(context.Background(), store.Query{Agent: "codex"})
	if err != nil || len(found) != 1 {
		t.Fatalf("codex tasks = %v, %v", found, err)
	}
	first := found[0].Task.History[0]
	if first.Metadata[executor.MetaFrom] != "space:claude" {
		t.Errorf("from = %v", first.Metadata[executor.MetaFrom])
	}
	if first.Metadata[executor.MetaParentTask] != string(task.ID) {
		t.Errorf("parentTask = %v, want %s", first.Metadata[executor.MetaParentTask], task.ID)
	}
	if executor.Hops(first) != 1 {
		t.Errorf("hops = %v, want 1", first.Metadata[executor.MetaHops])
	}
}

// A mailbox space asks a clarifying question via `work ask`, waits for `reply`, and finishes on the follow-up.
func TestMailboxAskAndReply(t *testing.T) {
	sock, _, db := startLocalHub(t, "claude")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Round 1: claude claims the task and asks a question.
	askDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, sock, "claude")
		if err != nil {
			askDone <- err
			return
		}
		askDone <- hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/ask",
			map[string]string{"question": "어느 브랜치에 적용할까요?"}, nil)
	}()

	task := sendTo(t, sock, "claude", text("배포 스크립트 고쳐줘"))
	if err := <-askDone; err != nil {
		t.Fatalf("ask worker: %v", err)
	}
	if task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("state = %s, want input-required", task.Status.State)
	}
	inbox, err := db.Find(context.Background(), store.Query{State: a2a.TaskStateInputRequired})
	if err != nil || len(inbox) != 1 || inbox[0].Task.ID != task.ID {
		t.Fatalf("inbox = %v, %v", inbox, err)
	}

	// Round 2: claude receives the follow-up answer in its mailbox and completes the task.
	followDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, sock, "claude")
		if err != nil {
			followDone <- err
			return
		}
		if !item.FollowUp || item.TaskID != string(task.ID) {
			t.Errorf("follow-up item = %+v", item)
		}
		followDone <- hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
			hub.WorkDoneRequest{Text: "[claude] 반영 완료: " + item.Text}, nil)
	}()

	reply := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("main"))
	done := sendTo(t, sock, "claude", reply)
	if err := <-followDone; err != nil {
		t.Fatalf("follow-up worker: %v", err)
	}
	if done.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("after reply: %s %s", done.Status.State, executor.TextOf(done.Status.Message))
	}
	if got := executor.ResultText(done); got != "[claude] 반영 완료: main" {
		t.Fatalf("reply = %q", got)
	}
}

// `axpace work watch --claim` and `axpace work done` auto-detect the space from the working directory.
func TestWorkCLIAutoDetectsSpaceByCwd(t *testing.T) {
	sock, home, _ := startLocalHub(t, "claude", "codex")
	codexDir := filepath.Join(home, "work-codex")
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(codexDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Send async task to codex so it sits pending in codex's mailbox.
	sendOut := runCLI(t, home, sock, "send", "codex", "린트 검사해줘", "--async")
	if !strings.Contains(sendOut, "task ") {
		t.Fatalf("send output = %q", sendOut)
	}

	// Running `axpace work watch --claim --json` inside codexDir auto-selects codex.
	watchOut := runCLI(t, home, sock, "work", "watch", "--claim", "--timeout", "5s", "--json")
	var item executor.WorkItem
	if err := json.Unmarshal([]byte(watchOut), &item); err != nil {
		t.Fatalf("parse watch json: %v\n%s", err, watchOut)
	}
	if item.Space != "codex" || item.Status != executor.WorkClaimed || item.Text != "린트 검사해줘" {
		t.Fatalf("watched item = %+v", item)
	}

	// Complete the task via CLI.
	runCLI(t, home, sock, "work", "done", item.TaskID, "린트 문제 없음")

	getOut := runCLI(t, home, sock, "task", "get", item.TaskID)
	if !strings.Contains(getOut, "completed") || !strings.Contains(getOut, "린트 문제 없음") {
		t.Fatalf("task get output = %q", getOut)
	}
}

// Native CLI spaces (claude and codex) launch an agent session inside the Space folder per request
// and persist session IDs across follow-up turns in the same conversation.
func TestNativeCLISpacesRunAndResume(t *testing.T) {
	home := t.TempDir()
	sock := tempSock(t)
	reviewDir := filepath.Join(home, "review-space")
	testerDir := filepath.Join(home, "tester-space")
	if err := os.MkdirAll(reviewDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(testerDir, 0o700); err != nil {
		t.Fatal(err)
	}

	fakeClaude := writeFakeScript(t, home, "fake-claude", `
prompt=$(cat)
resume=""
has_mcp=""
while [ $# -gt 0 ]; do
  case "$1" in
    --resume) resume="$2"; shift 2 ;;
    --mcp-config) has_mcp="yes"; shift 2 ;;
    *) shift ;;
  esac
done
printf '{"session_id":"cl-sess-42","result":"[claude:%s] cwd=%s resume=%s mcp=%s prompt=%s","is_error":false}\n' \
  "$AXPACE_SPACE" "$(pwd)" "$resume" "$has_mcp" "$prompt"
`)
	fakeCodex := writeFakeScript(t, home, "fake-codex", `
prompt=$(cat)
out=""
mode="new"
prev=""
if [ "$1" = "exec" ] && [ "$2" = "resume" ]; then
  mode="resume"
fi
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) prev="$1"; shift ;;
  esac
done
echo '{"type":"thread.started","thread_id":"cx-thread-99"}'
if [ -n "$out" ]; then
  printf '[codex:%s] mode=%s cwd=%s prompt=%s' "$AXPACE_SPACE" "$mode" "$(pwd)" "$prompt" > "$out"
fi
`)

	db, err := store.Open(filepath.Join(home, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	spaces := []config.Space{
		{Name: "review", Runner: config.RunnerClaude, Cwd: reviewDir, Bin: fakeClaude, Description: "코드 리뷰"},
		{Name: "tester", Runner: config.RunnerCodex, Cwd: testerDir, Bin: fakeCodex, Description: "테스트"},
	}
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{
		Socket: sock, AxpaceBin: "/usr/local/bin/axpace", HubID: "hub:test", MaxHops: 3,
		Spaces: spaces, DB: db, FilesDir: filepath.Join(home, "files"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = h.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = h.Close(context.Background())
		db.Close()
	})

	// Turn 1 on review (claude): runs in reviewDir, injects MCP, returns session ID persisted in SQLite.
	t1 := sendTo(t, sock, "review", text("main.go 리뷰해줘"))
	if t1.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("review turn 1 = %s %s", t1.Status.State, executor.TextOf(t1.Status.Message))
	}
	r1 := executor.ResultText(t1)
	if !strings.Contains(r1, "[claude:review]") || !strings.Contains(r1, "mcp=yes") || !strings.Contains(r1, "resume= ") {
		t.Fatalf("review turn 1 reply = %q", r1)
	}

	// Turn 2 on review with the same context_id: automatically passes --resume cl-sess-42!
	m2 := text("수정 확인해줘")
	m2.ContextID = t1.ContextID
	t2 := sendTo(t, sock, "review", m2)
	if t2.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("review turn 2 = %s %s", t2.Status.State, executor.TextOf(t2.Status.Message))
	}
	if r2 := executor.ResultText(t2); !strings.Contains(r2, "resume=cl-sess-42") {
		t.Fatalf("review turn 2 did not resume: %q", r2)
	}

	// Turn 1 & Turn 2 on tester (codex): exec then exec resume.
	cx1 := sendTo(t, sock, "tester", text("go test 실행"))
	if cx1.Status.State != a2a.TaskStateCompleted || !strings.Contains(executor.ResultText(cx1), "mode=new") {
		t.Fatalf("tester turn 1 = %s %q", cx1.Status.State, executor.ResultText(cx1))
	}
	cxMsg2 := text("실패한 것만 다시")
	cxMsg2.ContextID = cx1.ContextID
	cx2 := sendTo(t, sock, "tester", cxMsg2)
	if cx2.Status.State != a2a.TaskStateCompleted || !strings.Contains(executor.ResultText(cx2), "mode=resume") {
		t.Fatalf("tester turn 2 = %s %q", cx2.Status.State, executor.ResultText(cx2))
	}
}

// `axpace space add/list/rm` manages spaces and the legacy `axpace agent` command is removed.
func TestSpaceCLIAndAgentRemoved(t *testing.T) {
	home := t.TempDir()
	workDir := filepath.Join(home, "proj")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXPACE_HOME", home)
	runCLI(t, home, "", "init")

	addOut := runCLI(t, home, "", "space", "add", "review", "--runner", "claude", "--cwd", workDir, "--description", "리뷰 공간")
	if !strings.Contains(addOut, "Added: review (claude)") {
		t.Fatalf("space add output = %q", addOut)
	}
	listOut := runCLI(t, home, "", "space", "list")
	if !strings.Contains(listOut, "review") || !strings.Contains(listOut, "claude") {
		t.Fatalf("space list output = %q", listOut)
	}
	rmOut := runCLI(t, home, "", "space", "rm", "review")
	if !strings.Contains(rmOut, "Removed: review") {
		t.Fatalf("space rm output = %q", rmOut)
	}

	// Legacy `axpace agent` command must not exist.
	cmd := newRoot()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"agent", "list"})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("expected `axpace agent` to fail after complete replacement with `space`")
	}
}
