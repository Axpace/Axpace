package executor_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
)

func TestBuildClaudeAndCodexMCPConfigs(t *testing.T) {
	conns := []config.Connector{
		{
			Name:      "github",
			Transport: config.ConnectorStdio,
			Command:   "npx",
			Args:      []string{"-y", "@mcp/github"},
			Env:       map[string]string{"GITHUB_ORG": "axpace"},
		},
		{
			Name:      "linear",
			Transport: config.ConnectorHTTP,
			URL:       "https://mcp.linear.app/mcp",
			Headers:   map[string]string{"X-Team": "core"},
			HasToken:  true,
		},
	}
	tokFn := func(name string) string {
		if name == "linear" {
			return "lin-secret"
		}
		return ""
	}

	raw, err := executor.BuildClaudeMCPConfig("/usr/local/bin/axpace", "/tmp/ax.sock", "review", "ctx-1", conns, tokFn)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.MCPServers) != 3 {
		t.Fatalf("expected 3 servers (axpace, github, linear), got %v", parsed.MCPServers)
	}
	if parsed.MCPServers["github"]["command"] != "npx" {
		t.Fatalf("github entry = %+v", parsed.MCPServers["github"])
	}
	linHeaders := parsed.MCPServers["linear"]["headers"].(map[string]any)
	if linHeaders["Authorization"] != "Bearer lin-secret" || linHeaders["X-Team"] != "core" {
		t.Fatalf("linear headers = %+v", linHeaders)
	}

	codexArgs := executor.BuildCodexMCPArgs("/usr/local/bin/axpace", "/tmp/ax.sock", "review", "ctx-1", conns, tokFn, false)
	joined := strings.Join(codexArgs, " ")
	for _, want := range []string{
		"--ignore-user-config",
		`mcp_servers.axpace.command="/usr/local/bin/axpace"`,
		`mcp_servers.github.command="npx"`,
		`mcp_servers.github.args=["-y", "@mcp/github"]`,
		`mcp_servers.linear.url="https://mcp.linear.app/mcp"`,
		`"Authorization" = "Bearer lin-secret"`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("codex args missing %q:\n%s", want, joined)
		}
	}
}

func TestCLIRunnerPerSpaceConnectorIsolation(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "argv.txt")
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		"printf '{\"session_id\":\"s1\",\"result\":\"ok\",\"is_error\":false}\\n'\n"
	if err := os.WriteFile(fakeClaude, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	githubConn := config.Connector{Name: "github", Transport: config.ConnectorStdio, Command: "mcp-gh"}
	figmaConn := config.Connector{Name: "figma", Transport: config.ConnectorHTTP, URL: "https://mcp.figma.com/mcp", HasToken: true}

	// Space "review" attaches ONLY github (not figma).
	execReview, err := executor.NewCLI(config.Space{
		Name:       "review",
		Runner:     config.RunnerClaude,
		Cwd:        dir,
		Bin:        fakeClaude,
		Connectors: []string{"github"},
	}, executor.Deps{
		Socket:         "/tmp/ax.sock",
		AxpaceBin:      "/usr/local/bin/axpace",
		Connectors:     []config.Connector{githubConn},
		ConnectorToken: func(string) string { return "tok" },
	})
	if err != nil {
		t.Fatal(err)
	}
	ec := &a2asrv.ExecutorContext{
		TaskID:    "t1",
		ContextID: "c1",
		Message: &a2a.Message{
			ID:       "m1",
			Role:     a2a.MessageRoleUser,
			Parts:    a2a.ContentParts{a2a.NewTextPart("check pr")},
			Metadata: map[string]any{executor.MetaFrom: "local:me"},
		},
	}
	for _, err := range execReview.Execute(context.Background(), ec) {
		if err != nil {
			t.Fatal(err)
		}
	}
	argvBytes, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	argv := string(argvBytes)
	if !strings.Contains(argv, "--strict-mcp-config") {
		t.Fatalf("expected --strict-mcp-config when space has connectors:\n%s", argv)
	}
	if !strings.Contains(argv, `"github"`) || !strings.Contains(argv, "mcp__github__*") {
		t.Fatalf("expected github connector injected:\n%s", argv)
	}
	if strings.Contains(argv, `"figma"`) {
		t.Fatalf("figma must NOT be injected into review space:\n%s", argv)
	}

	// Space "design" attaches ONLY figma with Bearer token.
	execDesign, err := executor.NewCLI(config.Space{
		Name:       "design",
		Runner:     config.RunnerClaude,
		Cwd:        dir,
		Bin:        fakeClaude,
		Connectors: []string{"figma"},
	}, executor.Deps{
		Socket:         "/tmp/ax.sock",
		AxpaceBin:      "/usr/local/bin/axpace",
		Connectors:     []config.Connector{figmaConn},
		ConnectorToken: func(name string) string { return "figma-tok-1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range execDesign.Execute(context.Background(), ec) {
		if err != nil {
			t.Fatal(err)
		}
	}
	argvBytes, _ = os.ReadFile(argsFile)
	argv = string(argvBytes)
	if !strings.Contains(argv, `"figma"`) || !strings.Contains(argv, "Bearer figma-tok-1") {
		t.Fatalf("expected figma connector + token:\n%s", argv)
	}
	if strings.Contains(argv, `"github"`) {
		t.Fatalf("github must NOT be injected into design space:\n%s", argv)
	}

	// Remote external request must NOT receive any user connectors.
	remoteEC := &a2asrv.ExecutorContext{
		TaskID:    "t2",
		ContextID: "c2",
		Message: &a2a.Message{
			ID:       "m2",
			Role:     a2a.MessageRoleUser,
			Parts:    a2a.ContentParts{a2a.NewTextPart("external req")},
			Metadata: map[string]any{executor.MetaFrom: "hub:deadbeef"},
		},
	}
	for _, err := range execDesign.Execute(context.Background(), remoteEC) {
		if err != nil {
			t.Fatal(err)
		}
	}
	argvBytes, _ = os.ReadFile(argsFile)
	argv = string(argvBytes)
	if !strings.Contains(argv, "--restricted") || strings.Contains(argv, `"figma"`) {
		t.Fatalf("external request must be restricted without user connectors:\n%s", argv)
	}
}
