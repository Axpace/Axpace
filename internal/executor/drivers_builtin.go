package executor

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/axpace/axpace/internal/config"
)

func init() {
	registerBuiltinDriver(&claudeDriver{})
	registerBuiltinDriver(&codexDriver{})
	registerBuiltinDriver(&agyDriver{})
	registerBuiltinDriver(&geminiDriver{})
	registerBuiltinDriver(&opencodeDriver{})
	registerBuiltinDriver(&cursorDriver{})
	registerBuiltinDriver(&gooseDriver{})
	registerBuiltinDriver(&aiderDriver{})
	registerBuiltinDriver(&execDriver{})
}

func templateVars(req InvokeRequest) map[string]string {
	return map[string]string{
		"prompt":     req.Prompt,
		"cwd":        req.ExecWorkDir,
		"model":      req.Space.Model,
		"session_id": req.SessionID,
	}
}

// withSpaceArgs appends the Space's extra (template-expanded) args.
func withSpaceArgs(args []string, req InvokeRequest) []string {
	extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
	return append(args, extra...)
}

// withModel appends "<flag> <model>" when the Space sets a model.
func withModel(args []string, req InvokeRequest, flag string) []string {
	if req.Space.Model != "" {
		args = append(args, flag, req.Space.Model)
	}
	return args
}

// runErrorMessage picks the first non-empty error message, falling back to "<runner> 실행 오류".
func runErrorMessage(runner string, candidates ...string) error {
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c != "" {
			return errors.New(c)
		}
	}
	return errors.New(runner + " 실행 오류")
}

// parseJSONOutput handles CLIs that print a single JSON object or a JSONL stream
// (see parseFlexibleJSON), keeping prevSession when the output carries no session ID.
func parseJSONOutput(runner, resultField, sessionField, stdout, stderr string, runErr error, prevSession string) (InvokeResult, error) {
	text, sid, isErr, errMsg, ok := parseFlexibleJSON(stdout, resultField, sessionField)
	if sid == "" {
		sid = prevSession
	}
	if ok && isErr {
		return InvokeResult{SessionID: sid}, runErrorMessage(runner, errMsg, text, stderr)
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError(runner, runErr, stdout, stderr)
	}
	if text == "" {
		text = strings.TrimSpace(stdout)
	}
	return InvokeResult{Text: text, SessionID: sid}, nil
}

// parseTextOutput returns trimmed stdout as the response.
func parseTextOutput(runner, stdout, stderr string, runErr error, session string) (InvokeResult, error) {
	if runErr != nil {
		return InvokeResult{SessionID: session}, cliError(runner, runErr, stdout, stderr)
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: session}, nil
}

// --- claude ---

type claudeDriver struct{}

func (d *claudeDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerClaude,
		DefaultBin:  "claude",
		Description: "Claude Code CLI (네이티브 MCP 주입, --resume, --restricted 지원)",
		Caps: DriverCaps{
			Sessions:          true,
			MCPInject:         true,
			HasNativeRestrict: true,
		},
	}
}

func (d *claudeDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"-p", "--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	args = withModel(args, req, "--model")
	if req.Remote {
		// Isolate external peer requests: no shell/network tools, no MCP servers, confined to workDir.
		args = append(args, "--restricted", "--strict-mcp-config", "--permission-mode", "acceptEdits", "--permission-prompts", "none")
	} else if req.AxpaceBin != "" && req.Socket != "" {
		cfgJSON, merr := buildClaudeMCPConfig(req.AxpaceBin, req.Socket, req.Space.Name, req.ContextID)
		if merr == nil {
			args = append(args, "--mcp-config", cfgJSON, "--allowedTools", "mcp__axpace__*")
		}
	}
	return Invocation{Args: withSpaceArgs(args, req), Stdin: req.Prompt}, nil
}

func (d *claudeDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, _ string) (InvokeResult, error) {
	parsed, ok := parseClaudeJSON(stdout)
	if ok && parsed.IsError {
		return InvokeResult{SessionID: parsed.SessionID}, runErrorMessage("claude", parsed.Result, stderr)
	}
	if ok && runErr == nil {
		return InvokeResult{Text: parsed.Result, SessionID: parsed.SessionID}, nil
	}
	return parseTextOutput("claude", stdout, stderr, runErr, parsed.SessionID)
}

// --- codex ---

type codexDriver struct{}

func (d *codexDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerCodex,
		DefaultBin:  "codex",
		Description: "OpenAI Codex CLI (exec resume, --sandbox workspace-write 지원)",
		Caps: DriverCaps{
			Sessions:          true,
			HasNativeRestrict: true,
		},
	}
}

func (d *codexDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	outerIsolation := req.Remote && req.IsolationMode != config.IsolationProcess
	// With an outer sandbox/container, keep codex's -o output inside workDir so the mount can
	// write to it without exposing host temp directories (and outside out/ so it is not sent
	// as an artifact).
	dir, pattern := "", "axpace-codex-*.txt"
	if outerIsolation {
		dir, pattern = req.WorkDir, ".axpace-codex-out-*.txt"
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return Invocation{}, err
	}
	hostOutFile := tmp.Name()
	tmp.Close()
	execOutFile := hostOutFile
	if outerIsolation {
		execOutFile = displayPathFor(req.Remote, req.IsolationMode, req.WorkDir, hostOutFile)
	}
	cleanup := func() { _ = os.Remove(hostOutFile) }

	var args []string
	if req.SessionID == "" {
		sandboxMode := "workspace-write"
		if outerIsolation {
			// Outer container/OS sandbox confines filesystem & network; nested codex Seatbelt/bwrap fails inside it.
			sandboxMode = "danger-full-access"
		}
		args = []string{"exec", "--json", "--skip-git-repo-check", "--cd", req.ExecWorkDir, "-o", execOutFile, "--sandbox", sandboxMode}
	} else {
		args = []string{"exec", "resume", "--json", "--skip-git-repo-check", "-o", execOutFile}
	}
	args = withModel(args, req, "--model")
	if req.Remote {
		args = append(args, "--ignore-user-config")
	}
	args = withSpaceArgs(args, req)
	if req.SessionID != "" {
		args = append(args, req.SessionID)
	}
	args = append(args, "-")
	return Invocation{Args: args, Stdin: req.Prompt, OutFile: hostOutFile, Cleanup: cleanup}, nil
}

func (d *codexDriver) ParseOutput(stdout, stderr string, outFile []byte, runErr error, prevSession string) (InvokeResult, error) {
	tid, fallbackMsg := parseCodexJSONL(stdout)
	newSession := tid
	if newSession == "" {
		newSession = prevSession
	}
	var result string
	if s := strings.TrimSpace(string(outFile)); s != "" {
		result = s
	} else if fallbackMsg != "" {
		result = fallbackMsg
	} else {
		result = strings.TrimSpace(stdout)
	}
	if runErr != nil {
		return InvokeResult{SessionID: newSession}, cliError("codex", runErr, result, stderr)
	}
	return InvokeResult{Text: result, SessionID: newSession}, nil
}

// --- agy (Google Antigravity CLI) ---

type agyDriver struct{}

func (d *agyDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerAgy,
		DefaultBin:  "agy",
		Description: "Google Antigravity CLI (--output-format json, --resume, --sandbox 지원)",
		Caps: DriverCaps{
			Sessions:          true,
			HasNativeRestrict: true,
		},
	}
}

func (d *agyDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	args = withModel(args, req, "--model")
	if req.Remote {
		args = append(args, "--disable-slash-commands", "--mode", "accept-edits")
		if req.IsolationMode == config.IsolationProcess {
			// Avoid nested sandboxing inside outer OS sandbox/container.
			args = append(args, "--sandbox")
		}
	}
	return Invocation{Args: append(withSpaceArgs(args, req), "-p", req.Prompt)}, nil
}

func (d *agyDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	return parseJSONOutput("agy", "", "", stdout, stderr, runErr, prevSession)
}

// --- gemini ---

type geminiDriver struct{}

func (d *geminiDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerGemini,
		DefaultBin:  "gemini",
		Description: "Google Gemini CLI (--output-format json, --resume 지원)",
		Caps:        DriverCaps{Sessions: true},
	}
}

func (d *geminiDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	args = withModel(args, req, "--model")
	return Invocation{Args: append(withSpaceArgs(args, req), "-p", req.Prompt)}, nil
}

func (d *geminiDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	return parseJSONOutput("gemini", "response", "", stdout, stderr, runErr, prevSession)
}

// --- opencode ---

type opencodeDriver struct{}

func (d *opencodeDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerOpenCode,
		DefaultBin:  "opencode",
		Description: "OpenCode CLI (run --format json, --session 지원)",
		Caps:        DriverCaps{Sessions: true},
	}
}

func (d *opencodeDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"run", "--format", "json"}
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	args = withModel(args, req, "--model")
	return Invocation{Args: append(withSpaceArgs(args, req), req.Prompt)}, nil
}

func (d *opencodeDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	sid, text := parseOpenCodeJSONL(stdout)
	if sid == "" {
		sid = prevSession
	}
	if text == "" {
		t, fs, isErr, errMsg, ok := parseFlexibleJSON(stdout, "", "")
		if fs != "" && sid == prevSession {
			sid = fs
		}
		if ok && isErr {
			return InvokeResult{SessionID: sid}, runErrorMessage("opencode", errMsg, stderr)
		}
		text = t
	}
	if runErr != nil || text == "" {
		return parseTextOutput("opencode", stdout, stderr, runErr, sid)
	}
	return InvokeResult{Text: text, SessionID: sid}, nil
}

func parseOpenCodeJSONL(stdout string) (sessionID, text string) {
	var parts []string
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionID"`
			SessionSn string `json:"session_id"`
			Text      string `json:"text"`
			Part      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"part"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.SessionID != "" {
			sessionID = ev.SessionID
		} else if ev.SessionSn != "" && sessionID == "" {
			sessionID = ev.SessionSn
		}
		if ev.Type == "text" || ev.Part.Type == "text" {
			if ev.Part.Text != "" {
				parts = append(parts, ev.Part.Text)
			} else if ev.Text != "" {
				parts = append(parts, ev.Text)
			}
		}
	}
	return sessionID, strings.TrimSpace(strings.Join(parts, ""))
}

// --- cursor ---

type cursorDriver struct{}

func (d *cursorDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerCursor,
		DefaultBin:  "agent",
		Description: "Cursor Agent CLI (`agent -p --output-format json`, --resume 지원)",
		Caps:        DriverCaps{Sessions: true},
	}
}

func (d *cursorDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"-p", "--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	args = withModel(args, req, "--model")
	return Invocation{Args: append(withSpaceArgs(args, req), req.Prompt)}, nil
}

func (d *cursorDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	return parseJSONOutput("cursor", "", "", stdout, stderr, runErr, prevSession)
}

// --- goose ---

type gooseDriver struct{}

func (d *gooseDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerGoose,
		DefaultBin:  "goose",
		Description: "Block Goose CLI (`goose run --output-format json`, --name/--resume 지원)",
		Caps:        DriverCaps{Sessions: true},
	}
}

func (d *gooseDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"run", "--output-format", "json"}
	sessName := req.SessionID
	if sessName != "" {
		args = append(args, "--name", sessName, "--resume")
	} else if req.ContextID != "" {
		sessName = "axpace-" + SafeName(req.ContextID)
		args = append(args, "--name", sessName)
	}
	args = append(withSpaceArgs(args, req), "--text", req.Prompt)
	var env map[string]string
	if req.Space.Model != "" && !req.Remote {
		env = map[string]string{"GOOSE_MODEL": req.Space.Model}
	}
	return Invocation{Args: args, SessionID: sessName, Env: env}, nil
}

func (d *gooseDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	text := parseGooseOutput(stdout)
	sid := prevSession
	if text == "" {
		t, fs, isErr, errMsg, ok := parseFlexibleJSON(stdout, "", "")
		if fs != "" {
			sid = fs
		}
		if ok && isErr {
			return InvokeResult{SessionID: sid}, runErrorMessage("goose", errMsg, stderr)
		}
		text = t
	}
	if runErr != nil || text == "" {
		return parseTextOutput("goose", stdout, stderr, runErr, sid)
	}
	return InvokeResult{Text: text, SessionID: sid}, nil
}

func parseGooseOutput(stdout string) string {
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload) != nil {
		return ""
	}
	for i := len(payload.Messages) - 1; i >= 0; i-- {
		m := payload.Messages[i]
		if m.Role != "assistant" && m.Role != "" {
			continue
		}
		var texts []string
		for _, c := range m.Content {
			if c.Text != "" {
				texts = append(texts, c.Text)
			}
		}
		if len(texts) > 0 {
			return strings.TrimSpace(strings.Join(texts, "\n"))
		}
	}
	return ""
}

// --- aider ---

type aiderDriver struct{}

func (d *aiderDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerAider,
		DefaultBin:  "aider",
		Description: "Aider CLI (`aider --yes-always --no-stream --message`)",
	}
}

func (d *aiderDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := withModel([]string{"--yes-always", "--no-stream"}, req, "--model")
	return Invocation{Args: append(withSpaceArgs(args, req), "--message", req.Prompt)}, nil
}

func (d *aiderDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, _ string) (InvokeResult, error) {
	return parseTextOutput("aider", stdout, stderr, runErr, "")
}

// --- exec (generic executable/script) ---

type execDriver struct{}

func (d *execDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerExec,
		DefaultBin:  "",
		Description: "범용 로컬 실행 파일/스크립트 (--bin 필수, stdin 또는 {{prompt}} 템플릿)",
	}
}

func (d *execDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args, usedPrompt := expandArgsTemplate(req.Space.Args, templateVars(req))
	stdin := req.Prompt
	if usedPrompt {
		stdin = ""
	}
	return Invocation{Args: args, Stdin: stdin}, nil
}

func (d *execDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, _ string) (InvokeResult, error) {
	return parseTextOutput("exec", stdout, stderr, runErr, "")
}
