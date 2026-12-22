package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/axpace/axpace/internal/config"
)

func execCLIWithErr(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("AXPACE_HOME", home)
	t.Setenv("AXPACE_SOCKET", filepath.Join(home, "missing.sock"))
	var buf bytes.Buffer
	cmd := newRoot()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestRunnerCommandsAndSpacePublishPolicy(t *testing.T) {
	home := t.TempDir()
	workDir := t.TempDir()

	runCLI(t, home, "", "init")

	// 1. runner list shows built-in runners including agy, gemini, opencode, cursor, goose, aider, exec.
	listOut := runCLI(t, home, "", "runner", "list")
	for _, want := range []string{"claude", "codex", "agy", "gemini", "opencode", "cursor", "goose", "aider", "exec", "mailbox"} {
		if !strings.Contains(listOut, want) {
			t.Fatalf("runner list missing %q:\n%s", want, listOut)
		}
	}

	// 2. runner init creates ~/.axpace/runners/<name>.yaml and appears in runner list.
	initOut := runCLI(t, home, "",
		"runner", "init", "qwen",
		"--bin", "qwen",
		"--description", "Qwen Code CLI",
		"--prompt-via", "arg",
		"--output-format", "json",
		"--arg", "-p",
		"--model-flag", "--model",
		"--result-field", "result",
		"--session-field", "session_id",
	)
	if !strings.Contains(initOut, "Registered custom runner: qwen") {
		t.Fatalf("unexpected runner init output: %s", initOut)
	}
	if _, err := os.Stat(filepath.Join(home, config.RunnersDir, "qwen.yaml")); err != nil {
		t.Fatalf("expected qwen.yaml to exist: %v", err)
	}
	listAfter := runCLI(t, home, "", "runner", "list")
	if !strings.Contains(listAfter, "qwen") || !strings.Contains(listAfter, "custom YAML") {
		t.Fatalf("runner list missing custom qwen runner:\n%s", listAfter)
	}

	// 3. space add supports agy, gemini, custom runner, and exec (requiring --bin for exec).
	if _, err := execCLIWithErr(t, home, "space", "add", "bad-exec", "--runner", "exec", "--cwd", workDir); err == nil {
		t.Fatal("expected space add --runner exec without --bin to fail")
	}
	runCLI(t, home, "", "space", "add", "antigravity", "--runner", "agy", "--cwd", workDir, "--description", "AGY space")
	runCLI(t, home, "", "space", "add", "gem", "--runner", "gemini", "--cwd", workDir, "--description", "Gemini space")
	runCLI(t, home, "", "space", "add", "custom-exec", "--runner", "exec", "--bin", "/bin/cat", "--arg", "--flag", "--cwd", workDir)
	runCLI(t, home, "", "space", "add", "qwen-space", "--runner", "qwen", "--cwd", workDir)

	// 4. space publish: agy allows default process isolation; gemini/exec/custom require sandbox or container.
	pubAgy := runCLI(t, home, "", "space", "publish", "antigravity", "--skill", "AGY coding")
	if !strings.Contains(pubAgy, "Published: antigravity") {
		t.Fatalf("expected agy publish to succeed: %s", pubAgy)
	}
	for _, name := range []string{"gem", "custom-exec", "qwen-space"} {
		if _, err := execCLIWithErr(t, home, "space", "publish", name, "--skill", "Test"); err == nil {
			t.Fatalf("expected space publish %s without sandbox/container to fail", name)
		}
		pubOut := runCLI(t, home, "", "space", "publish", name, "--skill", "Test", "--isolation", "sandbox")
		if !strings.Contains(pubOut, "Published: "+name) {
			t.Fatalf("expected space publish %s with --isolation sandbox to succeed: %s", name, pubOut)
		}
	}

	// 5. runner rm removes the custom YAML runner.
	rmOut := runCLI(t, home, "", "runner", "rm", "qwen")
	if !strings.Contains(rmOut, "Removed custom runner: qwen") {
		t.Fatalf("unexpected runner rm output: %s", rmOut)
	}
}
