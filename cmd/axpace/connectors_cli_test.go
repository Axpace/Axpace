package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPerSpaceConnectorsCLI(t *testing.T) {
	home := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("AXPACE_HOME", home)
	t.Setenv("AXPACE_CREDENTIAL_STORE", "file")

	if out, err := runStep5CLI(t, "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}

	// Register two connectors: stdio github + http linear (with secret token in keychain/file store).
	if out, err := runStep5CLI(t, "connector", "add", "github",
		"--command", "npx", "--arg", "-y", "--arg", "@mcp/github",
		"--env", "GITHUB_ORG=axpace", "--description", "GitHub PR"); err != nil {
		t.Fatalf("connector add github: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "connector", "add", "linear",
		"--url", "https://mcp.linear.app/mcp", "--token", "lin-secret-99",
		"--description", "Linear issues"); err != nil {
		t.Fatalf("connector add linear: %v\n%s", err, out)
	}

	// Secret token must NOT be written into plain config.yaml.
	cfgBytes, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgBytes), "lin-secret-99") {
		t.Fatalf("secret token leaked into config.yaml:\n%s", string(cfgBytes))
	}

	// Create two spaces with different connector sets.
	if out, err := runStep5CLI(t, "space", "add", "review", "--runner", "claude", "--cwd", workDir, "--connector", "github"); err != nil {
		t.Fatalf("space add review: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "add", "pm", "--runner", "codex", "--cwd", workDir, "--connector", "linear"); err != nil {
		t.Fatalf("space add pm: %v\n%s", err, out)
	}

	// Attach linear to review as well, then inspect --mcp-json for both spaces.
	if out, err := runStep5CLI(t, "space", "connect", "review", "linear"); err != nil {
		t.Fatalf("space connect: %v\n%s", err, out)
	}

	reviewJSON, err := runStep5CLI(t, "space", "connectors", "review", "--mcp-json")
	if err != nil {
		t.Fatalf("review --mcp-json: %v\n%s", err, reviewJSON)
	}
	var reviewCfg struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(reviewJSON), &reviewCfg); err != nil {
		t.Fatalf("unmarshal review mcp-json: %v\n%s", err, reviewJSON)
	}
	if _, ok := reviewCfg.MCPServers["github"]; !ok {
		t.Fatalf("review missing github: %+v", reviewCfg.MCPServers)
	}
	if _, ok := reviewCfg.MCPServers["linear"]; !ok {
		t.Fatalf("review missing linear: %+v", reviewCfg.MCPServers)
	}
	linHeaders := reviewCfg.MCPServers["linear"]["headers"].(map[string]any)
	if linHeaders["Authorization"] != "Bearer lin-secret-99" {
		t.Fatalf("linear Authorization header = %v", linHeaders["Authorization"])
	}

	// PM space must ONLY have axpace + linear (NOT github).
	pmJSON, err := runStep5CLI(t, "space", "connectors", "pm", "--mcp-json")
	if err != nil {
		t.Fatalf("pm --mcp-json: %v\n%s", err, pmJSON)
	}
	var pmCfg struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(pmJSON), &pmCfg); err != nil {
		t.Fatal(err)
	}
	if _, hasGH := pmCfg.MCPServers["github"]; hasGH {
		t.Fatalf("pm must not have github connector: %+v", pmCfg.MCPServers)
	}
	if _, hasLin := pmCfg.MCPServers["linear"]; !hasLin {
		t.Fatalf("pm missing linear connector: %+v", pmCfg.MCPServers)
	}

	// Removing a connector in use without --force must fail.
	if _, err := runStep5CLI(t, "connector", "rm", "github"); err == nil {
		t.Fatal("expected connector rm github to fail while attached to review")
	}

	// Disconnect github from review, toggle --strict=true, then remove github cleanly.
	if out, err := runStep5CLI(t, "space", "disconnect", "review", "github"); err != nil {
		t.Fatalf("disconnect: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "connectors", "review", "--strict=true"); err != nil {
		t.Fatalf("strict toggle: %v\n%s", err, out)
	}
	if out, err := runStep5CLI(t, "connector", "rm", "github"); err != nil {
		t.Fatalf("connector rm github after disconnect: %v\n%s", err, out)
	}

	// Verify connector list & space list render cleanly.
	if out, err := runStep5CLI(t, "connector", "list"); err != nil || !strings.Contains(out, "linear") {
		t.Fatalf("connector list: err=%v out=%s", err, out)
	}
	if out, err := runStep5CLI(t, "space", "list"); err != nil || !strings.Contains(out, "linear") {
		t.Fatalf("space list: err=%v out=%s", err, out)
	}
}
