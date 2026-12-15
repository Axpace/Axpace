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
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if req.Remote {
		// Isolate external peer requests: no shell/network tools, no MCP servers, confined to workDir.
		args = append(args, "--restricted", "--strict-mcp-config", "--permission-mode", "acceptEdits", "--permission-prompts", "none")
	} else if req.AxpaceBin != "" && req.Socket != "" {
		cfgJSON, merr := buildClaudeMCPConfig(req.AxpaceBin, req.Socket, req.Space.Name, req.ContextID)
		if merr == nil {
			args = append(args, "--mcp-config", cfgJSON, "--allowedTools", "mcp__axpace__*")
		}
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	return Invocation{Args: args, Stdin: req.Prompt}, nil
}

func (d *claudeDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, _ string) (InvokeResult, error) {
	parsed, ok := parseClaudeJSON(stdout)
	if ok {
		if parsed.IsError {
			msg := parsed.Result
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "claude 실행 오류"
			}
			return InvokeResult{SessionID: parsed.SessionID}, errors.New(msg)
		}
		if runErr == nil {
			return InvokeResult{Text: parsed.Result, SessionID: parsed.SessionID}, nil
		}
	}
	if runErr != nil {
		return InvokeResult{SessionID: parsed.SessionID}, cliError("claude", runErr, stdout, stderr)
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: parsed.SessionID}, nil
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
	var (
		hostOutFile string
		execOutFile string
	)
	if req.Remote && req.IsolationMode != config.IsolationProcess {
		// Keep codex's -o output inside workDir so sandbox/container mounts can write to it
		// without exposing host temp directories (and outside out/ so it is not sent as an artifact).
		tmp, err := os.CreateTemp(req.WorkDir, ".axpace-codex-out-*.txt")
		if err != nil {
			return Invocation{}, err
		}
		hostOutFile = tmp.Name()
		tmp.Close()
		execOutFile = displayPathFor(req.Remote, req.IsolationMode, req.WorkDir, hostOutFile)
	} else {
		tmp, err := os.CreateTemp("", "axpace-codex-*.txt")
		if err != nil {
			return Invocation{}, err
		}
		hostOutFile = tmp.Name()
		tmp.Close()
		execOutFile = hostOutFile
	}
	cleanup := func() { _ = os.Remove(hostOutFile) }

	sandboxMode := "workspace-write"
	if req.Remote && req.IsolationMode != config.IsolationProcess {
		// Outer container/OS sandbox confines filesystem & network; nested codex Seatbelt/bwrap fails inside it.
		sandboxMode = "danger-full-access"
	}

	var args []string
	if req.SessionID == "" {
		args = []string{"exec", "--json", "--skip-git-repo-check", "--cd", req.ExecWorkDir, "-o", execOutFile, "--sandbox", sandboxMode}
		if req.Space.Model != "" {
			args = append(args, "--model", req.Space.Model)
		}
		if req.Remote {
			args = append(args, "--ignore-user-config")
		}
		if len(req.Space.Args) > 0 {
			extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
			args = append(args, extra...)
		}
		args = append(args, "-")
	} else {
		args = []string{"exec", "resume", "--json", "--skip-git-repo-check", "-o", execOutFile}
		if req.Space.Model != "" {
			args = append(args, "--model", req.Space.Model)
		}
		if req.Remote {
			args = append(args, "--ignore-user-config")
		}
		if len(req.Space.Args) > 0 {
			extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
			args = append(args, extra...)
		}
		args = append(args, req.SessionID, "-")
	}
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
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if req.Remote {
		args = append(args, "--disable-slash-commands", "--mode", "accept-edits")
		if req.IsolationMode == config.IsolationProcess {
			// Avoid nested sandboxing inside outer OS sandbox/container.
			args = append(args, "--sandbox")
		}
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, "-p", req.Prompt)
	return Invocation{Args: args}, nil
}

func (d *agyDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	text, sid, isErr, errMsg, ok := parseFlexibleJSON(stdout, "", "")
	if sid == "" {
		sid = prevSession
	}
	if ok {
		if isErr {
			msg := errMsg
			if msg == "" {
				msg = text
			}
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "agy 실행 오류"
			}
			return InvokeResult{SessionID: sid}, errors.New(msg)
		}
		if runErr == nil && text != "" {
			return InvokeResult{Text: text, SessionID: sid}, nil
		}
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError("agy", runErr, stdout, stderr)
	}
	if text != "" {
		return InvokeResult{Text: text, SessionID: sid}, nil
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: sid}, nil
}

// --- gemini ---

type geminiDriver struct{}

func (d *geminiDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerGemini,
		DefaultBin:  "gemini",
		Description: "Google Gemini CLI (--output-format json, --resume 지원)",
		Caps: DriverCaps{
			Sessions: true,
		},
	}
}

func (d *geminiDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, "-p", req.Prompt)
	return Invocation{Args: args}, nil
}

func (d *geminiDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	text, sid, isErr, errMsg, ok := parseFlexibleJSON(stdout, "response", "")
	if sid == "" {
		sid = prevSession
	}
	if ok {
		if isErr {
			msg := errMsg
			if msg == "" {
				msg = text
			}
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "gemini 실행 오류"
			}
			return InvokeResult{SessionID: sid}, errors.New(msg)
		}
		if runErr == nil && text != "" {
			return InvokeResult{Text: text, SessionID: sid}, nil
		}
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError("gemini", runErr, stdout, stderr)
	}
	if text != "" {
		return InvokeResult{Text: text, SessionID: sid}, nil
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: sid}, nil
}

// --- opencode ---

type opencodeDriver struct{}

func (d *opencodeDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerOpenCode,
		DefaultBin:  "opencode",
		Description: "OpenCode CLI (run --format json, --session 지원)",
		Caps: DriverCaps{
			Sessions: true,
		},
	}
}

func (d *opencodeDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"run", "--format", "json"}
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, req.Prompt)
	return Invocation{Args: args}, nil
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
			msg := errMsg
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "opencode 실행 오류"
			}
			return InvokeResult{SessionID: sid}, errors.New(msg)
		}
		text = t
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError("opencode", runErr, stdout, stderr)
	}
	if text == "" {
		text = strings.TrimSpace(stdout)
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
		Caps: DriverCaps{
			Sessions: true,
		},
	}
}

func (d *cursorDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	args := []string{"-p", "--output-format", "json"}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, req.Prompt)
	return Invocation{Args: args}, nil
}

func (d *cursorDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	text, sid, isErr, errMsg, ok := parseFlexibleJSON(stdout, "", "")
	if sid == "" {
		sid = prevSession
	}
	if ok {
		if isErr {
			msg := errMsg
			if msg == "" {
				msg = text
			}
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "cursor 실행 오류"
			}
			return InvokeResult{SessionID: sid}, errors.New(msg)
		}
		if runErr == nil && text != "" {
			return InvokeResult{Text: text, SessionID: sid}, nil
		}
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError("cursor", runErr, stdout, stderr)
	}
	if text != "" {
		return InvokeResult{Text: text, SessionID: sid}, nil
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: sid}, nil
}

// --- goose ---

type gooseDriver struct{}

func (d *gooseDriver) Info() DriverInfo {
	return DriverInfo{
		Name:        config.RunnerGoose,
		DefaultBin:  "goose",
		Description: "Block Goose CLI (`goose run --output-format json`, --name/--resume 지원)",
		Caps: DriverCaps{
			Sessions: true,
		},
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
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, "--text", req.Prompt)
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
			msg := errMsg
			if msg == "" {
				msg = strings.TrimSpace(stderr)
			}
			if msg == "" {
				msg = "goose 실행 오류"
			}
			return InvokeResult{SessionID: sid}, errors.New(msg)
		}
		text = t
	}
	if runErr != nil {
		return InvokeResult{SessionID: sid}, cliError("goose", runErr, stdout, stderr)
	}
	if text == "" {
		text = strings.TrimSpace(stdout)
	}
	return InvokeResult{Text: text, SessionID: sid}, nil
}

func parseGooseOutput(stdout string) string {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return ""
	}
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(s), &payload) == nil && len(payload.Messages) > 0 {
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
	args := []string{"--yes-always", "--no-stream"}
	if req.Space.Model != "" {
		args = append(args, "--model", req.Space.Model)
	}
	if len(req.Space.Args) > 0 {
		extra, _ := expandArgsTemplate(req.Space.Args, templateVars(req))
		args = append(args, extra...)
	}
	args = append(args, "--message", req.Prompt)
	return Invocation{Args: args}, nil
}

func (d *aiderDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, _ string) (InvokeResult, error) {
	if runErr != nil {
		return InvokeResult{}, cliError("aider", runErr, stdout, stderr)
	}
	return InvokeResult{Text: strings.TrimSpace(stdout)}, nil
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
	if runErr != nil {
		return InvokeResult{}, cliError("exec", runErr, stdout, stderr)
	}
	return InvokeResult{Text: strings.TrimSpace(stdout)}, nil
}
