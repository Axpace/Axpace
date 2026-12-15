package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

func runDriverPrompt(t *testing.T, exec *CLI, from, contextID, text string) (*a2a.Task, error) {
	t.Helper()
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))
	if from != "" {
		msg.Metadata = map[string]any{MetaFrom: from}
	}
	ec := &a2asrv.ExecutorContext{
		TaskID:    a2a.NewTaskID(),
		ContextID: contextID,
		Message:   msg,
	}
	var task a2a.Task
	var lastErr error
	for ev, err := range exec.Execute(context.Background(), ec) {
		if err != nil {
			lastErr = err
			continue
		}
		switch e := ev.(type) {
		case *a2a.Task:
			task = *e
		case *a2a.TaskStatusUpdateEvent:
			task.Status = e.Status
		case *a2a.TaskArtifactUpdateEvent:
			task.Artifacts = append(task.Artifacts, e.Artifact)
		}
	}
	return &task, lastErr
}

func TestBuiltinDriversExecuteAndResume(t *testing.T) {
	cases := []struct {
		name     string
		runner   string
		model    string
		extraArg []string
		script   string
		want1    string
		want2    string
		wantArgs []string
	}{
		{
			name:     "agy",
			runner:   config.RunnerAgy,
			model:    "gemini-3-pro",
			extraArg: []string{"--effort", "high"},
			script: `#!/bin/sh
args="$*"
case "$args" in
  *"--resume agy-sess-1"*)
    printf '{"session_id":"agy-sess-1","result":"RESUMED [%s]","is_error":false}\n' "$args"
    ;;
  *)
    printf '{"session_id":"agy-sess-1","result":"FIRST [%s]","is_error":false}\n' "$args"
    ;;
esac
`,
			want1:    "FIRST",
			want2:    "RESUMED",
			wantArgs: []string{"--output-format json", "--model gemini-3-pro", "--effort high", "-p hello"},
		},
		{
			name:   "gemini",
			runner: config.RunnerGemini,
			model:  "gemini-2.5-pro",
			script: `#!/bin/sh
args="$*"
case "$args" in
  *"--resume gem-sess-1"*)
    printf '{"session_id":"gem-sess-1","response":"GEM2 [%s]"}\n' "$args"
    ;;
  *)
    printf '{"session_id":"gem-sess-1","response":"GEM1 [%s]"}\n' "$args"
    ;;
esac
`,
			want1:    "GEM1",
			want2:    "GEM2",
			wantArgs: []string{"--output-format json", "--model gemini-2.5-pro", "-p hello"},
		},
		{
			name:   "opencode",
			runner: config.RunnerOpenCode,
			model:  "anthropic/claude-sonnet-4",
			script: `#!/bin/sh
args="$*"
case "$args" in
  *"--session oc-1"*)
    printf '{"type":"step_start","sessionID":"oc-1"}\n{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OC2 [%s]"}}\n' "$args"
    ;;
  *)
    printf '{"type":"step_start","sessionID":"oc-1"}\n{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OC1 [%s]"}}\n' "$args"
    ;;
esac
`,
			want1:    "OC1",
			want2:    "OC2",
			wantArgs: []string{"run --format json", "--model anthropic/claude-sonnet-4", "hello"},
		},
		{
			name:   "cursor",
			runner: config.RunnerCursor,
			model:  "sonnet-4",
			script: `#!/bin/sh
args="$*"
case "$args" in
  *"--resume cur-1"*)
    printf '{"session_id":"cur-1","result":"CUR2 [%s]"}\n' "$args"
    ;;
  *)
    printf '{"session_id":"cur-1","result":"CUR1 [%s]"}\n' "$args"
    ;;
esac
`,
			want1:    "CUR1",
			want2:    "CUR2",
			wantArgs: []string{"-p --output-format json", "--model sonnet-4", "hello"},
		},
		{
			name:   "goose",
			runner: config.RunnerGoose,
			model:  "gpt-4o",
			script: `#!/bin/sh
args="$*"
case "$args" in
  *"--resume"*)
    printf '{"messages":[{"role":"assistant","content":[{"type":"text","text":"GOOSE2 [%s] model=%s"}]}]}\n' "$args" "$GOOSE_MODEL"
    ;;
  *)
    printf '{"messages":[{"role":"assistant","content":[{"type":"text","text":"GOOSE1 [%s] model=%s"}]}]}\n' "$args" "$GOOSE_MODEL"
    ;;
esac
`,
			want1:    "GOOSE1",
			want2:    "GOOSE2",
			wantArgs: []string{"run --output-format json", "--name axpace-ctx-", "--text hello", "model=gpt-4o"},
		},
		{
			name:   "aider",
			runner: config.RunnerAider,
			model:  "sonnet",
			script: `#!/bin/sh
printf 'AIDER [%s]\n' "$*"
`,
			want1:    "AIDER [--yes-always --no-stream --model sonnet --message hello]",
			want2:    "AIDER [--yes-always --no-stream --model sonnet --message follow up]",
			wantArgs: []string{"--yes-always --no-stream --model sonnet --message hello"},
		},
		{
			name:     "exec",
			runner:   config.RunnerExec,
			extraArg: []string{"--dir", "{{cwd}}"},
			script: `#!/bin/sh
stdin=$(cat)
printf 'EXEC args=[%s] stdin=[%s]\n' "$*" "$stdin"
`,
			want1:    "EXEC args=[--dir",
			want2:    "stdin=[follow up]",
			wantArgs: []string{"stdin=[hello]"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := writeFakeScript(t, dir, tc.runner, tc.script)
			sessions := newMemSessions()
			exec, err := NewCLI(config.Space{
				Name:   tc.name,
				Runner: tc.runner,
				Cwd:    dir,
				Bin:    bin,
				Model:  tc.model,
				Args:   tc.extraArg,
			}, Deps{Sessions: sessions})
			if err != nil {
				t.Fatalf("NewCLI: %v", err)
			}

			task1, err := runDriverPrompt(t, exec, "", "ctx-1", "hello")
			if err != nil || task1.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("turn 1 failed: state=%s err=%v msg=%q", task1.Status.State, err, TextOf(task1.Status.Message))
			}
			got1 := TextOf(task1.Status.Message)
			if !strings.Contains(got1, tc.want1) {
				t.Fatalf("turn 1 got %q, want substring %q", got1, tc.want1)
			}
			for _, w := range tc.wantArgs {
				if !strings.Contains(got1, w) {
					t.Fatalf("turn 1 got %q, missing arg %q", got1, w)
				}
			}

			task2, err := runDriverPrompt(t, exec, "", "ctx-1", "follow up")
			if err != nil || task2.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("turn 2 failed: state=%s err=%v msg=%q", task2.Status.State, err, TextOf(task2.Status.Message))
			}
			got2 := TextOf(task2.Status.Message)
			if !strings.Contains(got2, tc.want2) {
				t.Fatalf("turn 2 got %q, want substring %q", got2, tc.want2)
			}
		})
	}
}

func TestAgyRemoteSandboxAndContainerFlags(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	fakeAgy := writeFakeScript(t, binDir, "agy", `#!/bin/sh
printf '{"session_id":"agy-r1","result":"AGY_REMOTE [%s] ax=%s","is_error":false}\n' "$*" "$AXPACE_SECRET"
`)
	t.Setenv("AXPACE_SECRET", "top-secret")

	// 1. Remote with process isolation passes --sandbox --disable-slash-commands --mode accept-edits.
	execProc, err := NewCLI(config.Space{
		Name:   "agy-pub",
		Runner: config.RunnerAgy,
		Cwd:    root,
		Bin:    fakeAgy,
	}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{Mode: config.IsolationProcess},
	})
	if err != nil {
		t.Fatal(err)
	}
	task1, err := runDriverPrompt(t, execProc, "hub:peer1", "c-proc", "do work")
	if err != nil || task1.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("agy remote process failed: state=%s err=%v msg=%q", task1.Status.State, err, TextOf(task1.Status.Message))
	}
	out1 := TextOf(task1.Status.Message)
	for _, want := range []string{"--disable-slash-commands", "--mode accept-edits", "--sandbox", "ax="} {
		if !strings.Contains(out1, want) {
			t.Fatalf("agy remote process output %q missing %q", out1, want)
		}
	}

	// 2. Remote with container isolation omits nested --sandbox and invokes "agy" inside container.
	dockerDir := t.TempDir()
	fakeDocker := writeFakeScript(t, dockerDir, "docker", `#!/bin/sh
printf '{"session_id":"agy-c1","result":"DOCKER [%s]","is_error":false}\n' "$*"
`)
	t.Setenv("PATH", dockerDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	execCont, err := NewCLI(config.Space{
		Name:   "agy-pub",
		Runner: config.RunnerAgy,
		Cwd:    root,
		Bin:    fakeAgy,
	}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{Mode: config.IsolationContainer, Image: "axpace-sandbox:latest", Runtime: "docker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	task2, err := runDriverPrompt(t, execCont, "hub:peer1", "c-cont", "do work")
	if err != nil || task2.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("agy remote container failed: state=%s err=%v msg=%q", task2.Status.State, err, TextOf(task2.Status.Message))
	}
	out2 := TextOf(task2.Status.Message)
	if !strings.Contains(out2, "axpace-sandbox:latest agy ") {
		t.Fatalf("expected container to invoke agy binary, got %q", out2)
	}
	if strings.Contains(out2, " --sandbox ") {
		t.Fatalf("container mode must not pass nested --sandbox to agy: %q", out2)
	}
	_ = fakeDocker
}

func TestCustomDriverAndRemoteIsolationGuard(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	botBin := writeFakeScript(t, binDir, "mybot", `#!/bin/sh
args="$*"
case "$args" in
  *"--resume s-custom-1"*)
    printf '{"data":{"reply":"BOT2 [%s] env=%s"},"meta":{"sid":"s-custom-1"}}\n' "$args" "$MYBOT_KEY"
    ;;
  *)
    printf '{"data":{"reply":"BOT1 [%s] env=%s"},"meta":{"sid":"s-custom-1"}}\n' "$args" "$MYBOT_KEY"
    ;;
esac
`)

	custom := map[string]config.CustomRunner{
		"mybot": {
			Name:         "mybot",
			Bin:          botBin,
			Args:         []string{"ask"},
			ResumeArgs:   []string{"ask", "--resume", "{{session_id}}"},
			ModelFlag:    "--model",
			PromptVia:    "arg",
			OutputFormat: "json",
			ResultField:  "data.reply",
			SessionField: "meta.sid",
			Env:          map[string]string{"MYBOT_KEY": "owner-only"},
		},
	}

	// Owner execution uses custom env, model, promptVia arg, custom JSON paths, and session resume.
	execOwner, err := New(config.Space{
		Name:   "bot",
		Runner: "mybot",
		Cwd:    root,
		Model:  "fast-v1",
	}, Deps{Sessions: newMemSessions(), CustomRunners: custom})
	if err != nil {
		t.Fatal(err)
	}
	cliOwner := execOwner.(*CLI)
	t1, err := runDriverPrompt(t, cliOwner, "", "ctx-c", "ping")
	if err != nil || t1.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("custom owner turn 1 failed: %v %s", err, TextOf(t1.Status.Message))
	}
	if !strings.Contains(TextOf(t1.Status.Message), "BOT1 [ask --model fast-v1 ping] env=owner-only") {
		t.Fatalf("unexpected custom turn 1 output: %q", TextOf(t1.Status.Message))
	}
	t2, err := runDriverPrompt(t, cliOwner, "", "ctx-c", "pong")
	if err != nil || t2.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("custom owner turn 2 failed: %v %s", err, TextOf(t2.Status.Message))
	}
	if !strings.Contains(TextOf(t2.Status.Message), "BOT2 [ask --resume s-custom-1 --model fast-v1 pong]") {
		t.Fatalf("unexpected custom turn 2 output: %q", TextOf(t2.Status.Message))
	}

	// Remote execution under process mode must fail closed when HasNativeRestrict is false.
	execPub, err := New(config.Space{
		Name:   "bot",
		Runner: "mybot",
		Cwd:    root,
	}, Deps{
		WorkSpace:     &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation:     &config.Isolation{Mode: config.IsolationProcess},
		CustomRunners: custom,
	})
	if err != nil {
		t.Fatal(err)
	}
	tRemote, _ := runDriverPrompt(t, execPub.(*CLI), "hub:peer1", "ctx-pub", "ping")
	if tRemote.Status.State != a2a.TaskStateFailed {
		t.Fatalf("expected non-restricted remote runner in process mode to fail, got %s", tRemote.Status.State)
	}
	if !strings.Contains(TextOf(tRemote.Status.Message), "sandbox 또는 container가 필요") {
		t.Fatalf("unexpected failure message: %q", TextOf(tRemote.Status.Message))
	}

	// Non-restricted cursor runner inside container uses "agent" binary inside container.
	dockerDir := t.TempDir()
	_ = writeFakeScript(t, dockerDir, "docker", `#!/bin/sh
printf '{"session_id":"c1","result":"DOCKER [%s]"}\n' "$*"
`)
	t.Setenv("PATH", dockerDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	execCursorCont, err := New(config.Space{
		Name:   "cur-pub",
		Runner: config.RunnerCursor,
		Cwd:    root,
	}, Deps{
		WorkSpace: &WorkSpace{Root: filepath.Join(root, "work")},
		Isolation: &config.Isolation{Mode: config.IsolationContainer, Image: "axpace-sandbox:latest", Runtime: "docker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tCur, err := runDriverPrompt(t, execCursorCont.(*CLI), "hub:peer1", "ctx-cur", "hi")
	if err != nil || tCur.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("cursor container failed: %v %s", err, TextOf(tCur.Status.Message))
	}
	if !strings.Contains(TextOf(tCur.Status.Message), "axpace-sandbox:latest agent ") {
		t.Fatalf("expected cursor container to invoke 'agent' binary, got %q", TextOf(tCur.Status.Message))
	}
}
