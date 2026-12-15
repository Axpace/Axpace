package executor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

func TestResultTextJoinsStreamedChunks(t *testing.T) {
	task := &a2a.Task{
		Artifacts: []*a2a.Artifact{
			{Parts: a2a.ContentParts{a2a.NewTextPart("안녕"), a2a.NewTextPart("하세요"), a2a.NewTextPart("!")}},
			{Parts: a2a.ContentParts{a2a.NewTextPart("두 번째 "), a2a.NewTextPart("아티팩트")}},
		},
	}
	want := "안녕하세요!\n두 번째 아티팩트"
	if got := ResultText(task); got != want {
		t.Fatalf("ResultText() = %q, want %q", got, want)
	}
}

func TestMailboxWaitClaimComplete(t *testing.T) {
	dir := t.TempDir()
	turnStarted, turnEnded := false, false
	m := NewMailbox(config.Space{Name: "codex", Runner: config.RunnerMailbox, Cwd: dir}, Deps{
		FilesDir: filepath.Join(dir, "files"),
		Turn: func(context.Context, *a2asrv.ExecutorContext) func() {
			turnStarted = true
			return func() { turnEnded = true }
		},
	})
	defer m.Shutdown(context.Background())

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("테스트 돌려줘"))
	msg.SetMeta(MetaFrom, "agent:claude")
	raw := a2a.NewRawPart([]byte("input-data"))
	raw.Filename = "spec.txt"
	raw.MediaType = "text/plain"
	msg.Parts = append(msg.Parts, raw)

	ec := &a2asrv.ExecutorContext{TaskID: "t1", ContextID: "c1", Message: msg}
	var events []a2a.Event
	execDone := make(chan struct{})
	go func() {
		defer close(execDone)
		for ev, err := range m.Execute(context.Background(), ec) {
			if err != nil {
				t.Errorf("execute err: %v", err)
				return
			}
			events = append(events, ev)
		}
	}()

	items := m.Wait(context.Background(), 5*time.Second)
	if len(items) != 1 || items[0].TaskID != "t1" || items[0].Status != WorkPending || items[0].From != "agent:claude" {
		t.Fatalf("items = %+v", items)
	}
	if len(items[0].Files) != 1 {
		t.Fatalf("incoming files = %v", items[0].Files)
	}
	b, err := os.ReadFile(items[0].Files[0])
	if err != nil || string(b) != "input-data" {
		t.Fatalf("saved file = %q %v", b, err)
	}

	claimed, err := m.Claim(context.Background(), "t1")
	if err != nil || claimed.Status != WorkClaimed {
		t.Fatalf("claim = %+v %v", claimed, err)
	}
	if !turnStarted {
		t.Fatal("Turn hook not called on claim")
	}

	outFile := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(outFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Complete(context.Background(), "t1", "모든 테스트 통과", []string{outFile}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	<-execDone
	if !turnEnded {
		t.Fatal("Turn end hook not called after complete")
	}
	if len(events) != 4 {
		t.Fatalf("events = %d (%#v), want 4 (submitted, working, artifact, completed)", len(events), events)
	}
	last, ok := events[len(events)-1].(*a2a.TaskStatusUpdateEvent)
	if !ok || last.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("final event = %#v", events[len(events)-1])
	}
}

func TestMailboxAskFailAndCancel(t *testing.T) {
	dir := t.TempDir()
	ws := &WorkSpace{Root: filepath.Join(dir, "work")}
	m := NewMailbox(config.Space{Name: "artist", Runner: config.RunnerMailbox, Cwd: dir}, Deps{WorkSpace: ws})
	defer m.Shutdown(context.Background())

	// 1) Ask (input-required) for a remote task.
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("캐릭터 그려줘"))
	msg.SetMeta(MetaFrom, "hub:peer1")
	ec := &a2asrv.ExecutorContext{TaskID: "t-ask", ContextID: "ctx-1", Message: msg}
	var last a2a.TaskState
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev, _ := range m.Execute(context.Background(), ec) {
			if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok {
				last = st.Status.State
			}
		}
	}()
	items := m.Wait(context.Background(), 5*time.Second)
	if len(items) != 1 || !items[0].Remote || items[0].OutDir == "" {
		t.Fatalf("remote item = %+v", items)
	}
	if err := m.Ask(context.Background(), "t-ask", "어떤 스타일로 그릴까요?"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	<-done
	if last != a2a.TaskStateInputRequired {
		t.Fatalf("state = %s, want input-required", last)
	}

	// 2) Cancel a waiting task.
	ec2 := &a2asrv.ExecutorContext{TaskID: "t-cancel", ContextID: "ctx-2", Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("대기"))}
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		for range m.Execute(context.Background(), ec2) {
		}
	}()
	if got := m.Wait(context.Background(), 5*time.Second); len(got) != 1 {
		t.Fatalf("waiting cancel item = %+v", got)
	}
	var canceled a2a.TaskState
	for ev, _ := range m.Cancel(context.Background(), ec2) {
		if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok {
			canceled = st.Status.State
		}
	}
	<-done2
	if canceled != a2a.TaskStateCanceled {
		t.Fatalf("canceled = %s", canceled)
	}
}
