package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

type memSessions struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSessions) Get(_ context.Context, ctxID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[ctxID]
	return v, ok, nil
}

func (s *memSessions) Put(_ context.Context, ctxID, sid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]string{}
	}
	s.m[ctxID] = sid
	return nil
}

func writeFakeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLIClaudeRunAndResume(t *testing.T) {
	dir := t.TempDir()
	// Fake claude script: echoes args + stdin + env into JSON output, returning session_id.
	fakeClaude := writeFakeScript(t, dir, "fake-claude", `
prompt=$(cat)
safe_args=$(printf '%s' "$*" | tr '"' "'")
printf '{"session_id":"claude-sess-42","result":"args=%s | prompt=%s | space=%s","is_error":false}\n' "$safe_args" "$prompt" "$AXPACE_SPACE"
`)
	sess := &memSessions{}
	exec, err := NewCLI(config.Space{Name: "review", Runner: config.RunnerClaude, Cwd: dir, Bin: fakeClaude}, Deps{
		Socket:    "/tmp/axpace.sock",
		AxpaceBin: "/usr/local/bin/axpace",
		Sessions:  sess,
	})
	if err != nil {
		t.Fatal(err)
	}

	run := func(taskID, ctxID, text, from string) *a2a.Task {
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
		if from != "" {
			msg.SetMeta(MetaFrom, from)
		}
		ec := &a2asrv.ExecutorContext{TaskID: a2a.TaskID(taskID), ContextID: ctxID, Message: msg}
		var out *a2a.Task
		for ev, err := range exec.Execute(context.Background(), ec) {
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			switch v := ev.(type) {
			case *a2a.Task:
				out = v
			case *a2a.TaskArtifactUpdateEvent:
				out.Artifacts = append(out.Artifacts, v.Artifact)
			case *a2a.TaskStatusUpdateEvent:
				out.Status = v.Status
			}
		}
		return out
	}

	// Turn 1: fresh session with MCP config injected and AXPACE_SPACE set.
	t1 := run("t1", "ctx-1", "PR 리뷰해줘", "local:me")
	if t1.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("t1 state = %s: %s", t1.Status.State, ResultText(t1))
	}
	got1 := ResultText(t1)
	if !strings.Contains(got1, "--mcp-config") || !strings.Contains(got1, "prompt=PR 리뷰해줘") || !strings.Contains(got1, "space=review") {
		t.Fatalf("t1 result = %q", got1)
	}

	// Turn 2 (same contextId): automatically passes --resume claude-sess-42.
	t2 := run("t2", "ctx-1", "자세히 설명해줘", "local:me")
	if t2.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("t2 state = %s: %s", t2.Status.State, ResultText(t2))
	}
	if got2 := ResultText(t2); !strings.Contains(got2, "--resume claude-sess-42") {
		t.Fatalf("t2 did not resume session: %q", got2)
	}
}

func TestCLIClaudeRemoteIsRestricted(t *testing.T) {
	dir := t.TempDir()
	ws := &WorkSpace{Root: filepath.Join(dir, "work")}
	fakeClaude := writeFakeScript(t, dir, "fake-claude", `
prompt=$(cat)
echo "{\"session_id\":\"pub-1\",\"result\":\"cwd=$(pwd) | args=$* | sock=$AXPACE_SOCKET\",\"is_error\":false}"
`)
	exec, err := NewCLI(config.Space{Name: "art", Runner: config.RunnerClaude, Cwd: dir, Bin: fakeClaude}, Deps{
		WorkSpace: ws,
		Sessions:  &memSessions{},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("컨셉 아트 그려줘"))
	msg.SetMeta(MetaFrom, "hub:stranger")
	ec := &a2asrv.ExecutorContext{TaskID: "t-rem", ContextID: "ctx-rem", Message: msg}
	var out *a2a.Task
	for ev, err := range exec.Execute(context.Background(), ec) {
		if err != nil {
			t.Fatal(err)
		}
		switch v := ev.(type) {
		case *a2a.Task:
			out = v
		case *a2a.TaskArtifactUpdateEvent:
			out.Artifacts = append(out.Artifacts, v.Artifact)
		case *a2a.TaskStatusUpdateEvent:
			out.Status = v.Status
		}
	}
	got := ResultText(out)
	if !strings.Contains(got, "--restricted") || !strings.Contains(got, "--strict-mcp-config") {
		t.Fatalf("remote claude missing isolation flags: %q", got)
	}
	if strings.Contains(got, "--mcp-config ") || !strings.Contains(got, "sock=") || strings.Contains(got, "sock=/") {
		t.Fatalf("remote claude leaked socket/mcp: %q", got)
	}
	if !strings.Contains(got, filepath.Join("work", "ctx-rem")) {
		t.Fatalf("remote claude not in workDir: %q", got)
	}
}

func TestCLICodexRunAndResume(t *testing.T) {
	dir := t.TempDir()
	fakeCodex := writeFakeScript(t, dir, "fake-codex", `
prompt=$(cat)
out=""
prev=""
for a in "$@"; do
  if [ "$prev" = "-o" ]; then out="$a"; fi
  prev="$a"
done
echo '{"type":"thread.started","thread_id":"codex-th-99"}'
if [ -n "$out" ]; then
  printf 'codex-out:%s | args:%s' "$prompt" "$*" > "$out"
fi
`)
	sess := &memSessions{}
	exec, err := NewCLI(config.Space{Name: "tester", Runner: config.RunnerCodex, Cwd: dir, Bin: fakeCodex}, Deps{
		Sessions: sess,
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func(id, ctxID, text string) *a2a.Task {
		ec := &a2asrv.ExecutorContext{TaskID: a2a.TaskID(id), ContextID: ctxID, Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		var out *a2a.Task
		for ev, err := range exec.Execute(context.Background(), ec) {
			if err != nil {
				t.Fatal(err)
			}
			switch v := ev.(type) {
			case *a2a.Task:
				out = v
			case *a2a.TaskArtifactUpdateEvent:
				out.Artifacts = append(out.Artifacts, v.Artifact)
			case *a2a.TaskStatusUpdateEvent:
				out.Status = v.Status
			}
		}
		return out
	}

	t1 := run("c1", "ctx-c", "go test 돌려줘")
	if t1.Status.State != a2a.TaskStateCompleted || !strings.Contains(ResultText(t1), "codex-out:go test 돌려줘") {
		t.Fatalf("t1 = %s %q", t1.Status.State, ResultText(t1))
	}
	t2 := run("c2", "ctx-c", "실패 원인 알려줘")
	if t2.Status.State != a2a.TaskStateCompleted || !strings.Contains(ResultText(t2), "exec resume") || !strings.Contains(ResultText(t2), "codex-th-99") {
		t.Fatalf("t2 did not resume codex thread: %s %q", t2.Status.State, ResultText(t2))
	}
}

func TestBuildClaudeMCPConfig(t *testing.T) {
	raw, err := BuildClaudeMCPConfig("/bin/axpace", "/tmp/a.sock", "review", "ctx-1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("invalid json: %v (%s)", err, raw)
	}
	if !strings.Contains(raw, `"axpace"`) || !strings.Contains(raw, `"review"`) {
		t.Fatalf("unexpected mcp config: %s", raw)
	}
}
