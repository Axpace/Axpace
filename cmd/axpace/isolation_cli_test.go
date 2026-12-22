package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/axpace/axpace/internal/config"
)

func TestSpacePublishIsolationFlags(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "artist")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXPACE_HOME", home)
	t.Setenv("AXPACE_SOCKET", filepath.Join(home, "missing.sock"))
	t.Setenv("AXPACE_LANG", "en")

	if err := config.Save(home, &config.Config{
		Spaces: []config.Space{
			{Name: "artist", Runner: config.RunnerClaude, Cwd: cwd},
		},
	}); err != nil {
		t.Fatal(err)
	}

	execCmd := func(args ...string) (string, error) {
		var buf bytes.Buffer
		cmd := newRoot()
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}

	// Reject container flags when mode stays process.
	if _, err := execCmd("space", "publish", "artist", "--container-image", "axpace-sandbox:1"); err == nil {
		t.Fatal("expected error for --container-image without --isolation container")
	}

	// Reject container mode without image.
	if _, err := execCmd("space", "publish", "artist", "--isolation", "container"); err == nil {
		t.Fatal("expected error for --isolation container without --container-image")
	}

	// Reject AXPACE_* in --container-env.
	if _, err := execCmd("space", "publish", "artist", "--isolation", "container", "--container-image", "axpace-sandbox:1", "--container-env", "AXPACE_SOCKET"); err == nil {
		t.Fatal("expected error for AXPACE_SOCKET in --container-env")
	}

	// Publish with container isolation flags.
	out, err := execCmd(
		"space", "publish", "artist",
		"--skill", "캐릭터 아트",
		"--isolation", "container",
		"--container-runtime", "podman",
		"--container-image", "axpace-sandbox:1",
		"--container-network", "bridge",
		"--container-memory", "4g",
		"--container-cpus", "1.5",
		"--container-env", "ANTHROPIC_API_KEY",
	)
	if err != nil {
		t.Fatalf("publish failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "External isolation: container") || !strings.Contains(out, "axpace-sandbox:1") {
		t.Fatalf("publish output missing isolation summary:\n%s", out)
	}

	// Re-publish without isolation flags must preserve existing Isolation settings.
	if out, err = execCmd("space", "publish", "artist", "--approval", "auto"); err != nil {
		t.Fatalf("re-publish failed: %v\n%s", err, out)
	}
	cfg, err := config.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	iso := cfg.Find("artist").Publish.Isolation
	if iso == nil || iso.Mode != config.IsolationContainer || iso.Runtime != "podman" || iso.Image != "axpace-sandbox:1" || iso.Network != "bridge" || iso.Memory != "4g" || iso.CPUs != "1.5" || !slices.Equal(iso.PassEnv, []string{"ANTHROPIC_API_KEY"}) {
		t.Fatalf("unexpected persisted isolation: %+v", iso)
	}

	// space list shows the active isolation mode.
	listOut, err := execCmd("space", "list")
	if err != nil {
		t.Fatalf("space list failed: %v\n%s", err, listOut)
	}
	if !strings.Contains(listOut, "published (auto, container)") {
		t.Fatalf("space list missing isolation label:\n%s", listOut)
	}

	// Clear --container-env with "".
	if out, err = execCmd("space", "publish", "artist", "--container-env", ""); err != nil {
		t.Fatalf("clearing --container-env failed: %v\n%s", err, out)
	}
	cfg, _ = config.Load(home)
	if len(cfg.Find("artist").Publish.Isolation.PassEnv) != 0 {
		t.Fatalf("expected PassEnv to be cleared, got %+v", cfg.Find("artist").Publish.Isolation.PassEnv)
	}

	// Downgrading to --isolation process clears stale container/network fields.
	if out, err = execCmd("space", "publish", "artist", "--isolation", "process"); err != nil {
		t.Fatalf("downgrade to process failed: %v\n%s", err, out)
	}
	cfg, _ = config.Load(home)
	if cfg.Find("artist").Publish.Isolation != nil {
		t.Fatalf("expected Isolation to be reset to nil on process downgrade, got %+v", cfg.Find("artist").Publish.Isolation)
	}
}
