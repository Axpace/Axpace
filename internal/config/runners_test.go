package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCustomRunnersLifecycleAndConfigLoad(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, &Config{}); err != nil {
		t.Fatal(err)
	}

	r := CustomRunner{
		Name:         "my-bot",
		Description:  "커스텀 로컬 봇",
		Bin:          "mybot-cli",
		Args:         []string{"run", "--json"},
		ResumeArgs:   []string{"run", "--json", "--resume", "{{session_id}}"},
		ModelFlag:    "--model",
		PromptVia:    "arg",
		OutputFormat: "json",
		ResultField:  "data.text",
		SessionField: "meta.session",
		Env:          map[string]string{"MYBOT_MODE": "fast"},
	}
	if err := SaveCustomRunner(home, r); err != nil {
		t.Fatalf("SaveCustomRunner: %v", err)
	}

	cfg, err := Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.IsCLIRunner("my-bot") {
		t.Fatal("expected IsCLIRunner(my-bot) to be true")
	}
	if err := cfg.ValidateRunner("my-bot"); err != nil {
		t.Fatalf("ValidateRunner(my-bot): %v", err)
	}
	got, ok := cfg.CustomRunners["my-bot"]
	if !ok {
		t.Fatal("my-bot missing from CustomRunners")
	}
	if got.Bin != "mybot-cli" || got.PromptVia != "arg" || got.OutputFormat != "json" {
		t.Fatalf("unexpected loaded custom runner: %+v", got)
	}

	// Default name from filename when YAML omits name.
	ymlPath := filepath.Join(home, RunnersDir, "from-file.yml")
	if err := os.WriteFile(ymlPath, []byte("bin: echo\npromptVia: stdin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(home)
	if err != nil {
		t.Fatalf("Load with yml: %v", err)
	}
	if !cfg2.IsCLIRunner("from-file") {
		t.Fatal("expected from-file custom runner to be loaded")
	}

	removed, err := RemoveCustomRunner(home, "my-bot")
	if err != nil || !removed {
		t.Fatalf("RemoveCustomRunner: removed=%v err=%v", removed, err)
	}
	removedAgain, err := RemoveCustomRunner(home, "my-bot")
	if err != nil || removedAgain {
		t.Fatalf("RemoveCustomRunner second call: removed=%v err=%v", removedAgain, err)
	}
}

func TestValidateCustomRunnerErrors(t *testing.T) {
	cases := []struct {
		name string
		r    CustomRunner
	}{
		{name: "invalid name", r: CustomRunner{Name: "Bad_Name", Bin: "x"}},
		{name: "reserved name", r: CustomRunner{Name: "me", Bin: "x"}},
		{name: "collides with builtin", r: CustomRunner{Name: "agy", Bin: "x"}},
		{name: "collides with mailbox", r: CustomRunner{Name: "mailbox", Bin: "x"}},
		{name: "missing bin", r: CustomRunner{Name: "bot", Bin: "   "}},
		{name: "bad promptVia", r: CustomRunner{Name: "bot", Bin: "x", PromptVia: "file"}},
		{name: "bad outputFormat", r: CustomRunner{Name: "bot", Bin: "x", OutputFormat: "xml"}},
		{name: "bad env key", r: CustomRunner{Name: "bot", Bin: "x", Env: map[string]string{"BAD-KEY": "1"}}},
		{name: "axpace env key", r: CustomRunner{Name: "bot", Bin: "x", Env: map[string]string{"AXPACE_SECRET": "1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateCustomRunner(tc.r); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
