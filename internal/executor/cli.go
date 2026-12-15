package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

// CLI runs a native coding agent CLI (`claude` or `codex`) directly inside a Space's folder
// for each incoming request, persisting CLI session IDs so follow-up turns resume the same
// Agent session cleanly. No external ACP adapter or PTY is needed.
type CLI struct {
	space          config.Space
	bin            string
	socket         string
	axpaceBin      string
	sessions       SessionStore
	connectors     []config.Connector
	connectorToken func(string) string
	workSpace      *WorkSpace
	filesDir       string
	turn           func(context.Context, *a2asrv.ExecutorContext) func()
	log            *slog.Logger

	mu       sync.Mutex
	cancels  map[a2a.TaskID]context.CancelFunc
	ctxLocks map[string]*sync.Mutex
	stopCh   chan struct{}
	stopOnce sync.Once
}

var _ a2asrv.AgentExecutor = (*CLI)(nil)

// NewCLI builds a native CLI executor for a claude or codex space.
func NewCLI(space config.Space, d Deps) (*CLI, error) {
	if space.Runner != config.RunnerClaude && space.Runner != config.RunnerCodex {
		return nil, fmt.Errorf("CLI 러너는 claude 또는 codex만 지원합니다: %s", space.Runner)
	}
	bin := space.Bin
	if bin == "" {
		bin = space.Runner
	}
	if space.Cwd != "" && d.WorkSpace == nil {
		if fi, err := os.Stat(space.Cwd); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("스페이스 폴더 %q가 없습니다", space.Cwd)
		}
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return &CLI{
		space:          space,
		bin:            bin,
		socket:         d.Socket,
		axpaceBin:      d.AxpaceBin,
		sessions:       d.Sessions,
		connectors:     append([]config.Connector(nil), d.Connectors...),
		connectorToken: d.ConnectorToken,
		workSpace:      d.WorkSpace,
		filesDir:       d.FilesDir,
		turn:           d.Turn,
		log:            log,
		cancels:        map[a2a.TaskID]context.CancelFunc{},
		ctxLocks:       map[string]*sync.Mutex{},
		stopCh:         make(chan struct{}),
	}, nil
}

// Execute implements a2asrv.AgentExecutor.
func (c *CLI) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		fail := func(msg string) {
			m := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(msg))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, m), nil)
		}

		// Serialize turns belonging to the same conversation so --resume never races.
		unlock := c.lockContext(ec.ContextID)
		defer unlock()

		runCtx, cancel := context.WithCancel(ctx)
		c.mu.Lock()
		select {
		case <-c.stopCh:
			c.mu.Unlock()
			cancel()
			return
		default:
		}
		c.cancels[ec.TaskID] = cancel
		c.mu.Unlock()
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.cancels, ec.TaskID)
			c.mu.Unlock()
		}()

		var endTurn func()
		if c.turn != nil {
			endTurn = c.turn(runCtx, ec)
			defer endTurn()
		}

		from := metaString(ec.Message, MetaFrom)
		remote := isRemoteSender(from)
		workDir := c.space.Cwd
		if remote && c.workSpace != nil {
			dir, err := c.workSpace.Dir(ec.ContextID)
			if err != nil {
				fail("작업 폴더를 만들지 못했습니다: " + err.Error())
				return
			}
			workDir = dir
		}
		if workDir == "" {
			if wd, err := os.Getwd(); err == nil {
				workDir = wd
			}
		}

		prompt := TextOf(ec.Message)
		if files := c.extractFiles(ec, remote, workDir); len(files) > 0 {
			prompt += "\n\n[첨부 파일]\n"
			for _, f := range files {
				prompt += "- " + f + "\n"
			}
		}

		var sessionID string
		if c.sessions != nil && ec.ContextID != "" {
			if sid, ok, err := c.sessions.Get(runCtx, ec.ContextID); err == nil && ok {
				sessionID = sid
			}
		}

		var (
			result    string
			newSessID string
			err       error
		)
		switch c.space.Runner {
		case config.RunnerClaude:
			result, newSessID, err = c.runClaude(runCtx, ec, workDir, remote, sessionID, prompt)
		case config.RunnerCodex:
			result, newSessID, err = c.runCodex(runCtx, ec, workDir, remote, sessionID, prompt)
		default:
			err = fmt.Errorf("지원하지 않는 러너: %s", c.space.Runner)
		}

		if runCtx.Err() != nil {
			// Canceled by Cancel() or hub shutdown; Cancel() emits TaskStateCanceled.
			return
		}
		if newSessID != "" && c.sessions != nil && ec.ContextID != "" {
			if serr := c.sessions.Put(context.WithoutCancel(ctx), ec.ContextID, newSessID); serr != nil {
				c.log.Warn("세션 ID 저장 실패", "space", c.space.Name, "err", serr)
			}
		}
		if err != nil {
			fail(err.Error())
			return
		}

		if result != "" {
			art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(result))
			art.Artifact.Name = "reply"
			art.LastChunk = true
			if !yield(art, nil) {
				return
			}
		}
		var doneMsg *a2a.Message
		if result != "" {
			doneMsg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(result))
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, doneMsg), nil)
	}
}

// Cancel implements a2asrv.AgentExecutor: stops the running CLI subprocess and emits canceled.
func (c *CLI) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	c.mu.Lock()
	cancel := c.cancels[ec.TaskID]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// Shutdown cancels all running agent subprocesses when the hub stops or the space is removed.
func (c *CLI) Shutdown(context.Context) error {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		close(c.stopCh)
		for _, fn := range c.cancels {
			fn()
		}
		c.mu.Unlock()
	})
	return nil
}

func (c *CLI) runClaude(ctx context.Context, ec *a2asrv.ExecutorContext, workDir string, remote bool, sessionID, prompt string) (result, newSession string, err error) {
	args := []string{"-p", "--output-format", "json"}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	if c.space.Model != "" {
		args = append(args, "--model", c.space.Model)
	}
	if remote {
		// Isolate external peer requests: no shell/network tools, no MCP servers, confined to workDir.
		args = append(args, "--restricted", "--strict-mcp-config", "--permission-mode", "acceptEdits", "--permission-prompts", "none")
	} else {
		strict := len(c.connectors) > 0 || c.space.StrictConnectors
		if (c.axpaceBin != "" && c.socket != "") || len(c.connectors) > 0 || strict {
			cfgJSON, merr := BuildClaudeMCPConfig(c.axpaceBin, c.socket, c.space.Name, ec.ContextID, c.connectors, c.connectorToken)
			if merr == nil {
				args = append(args, "--mcp-config", cfgJSON)
				if strict {
					// Load ONLY axpace + this space's selected connectors, ignoring global ~/.claude.json MCP servers.
					args = append(args, "--strict-mcp-config")
				}
				var allowed []string
				if c.axpaceBin != "" && c.socket != "" {
					allowed = append(allowed, "mcp__axpace__*")
				}
				for _, conn := range c.connectors {
					allowed = append(allowed, "mcp__"+conn.Name+"__*")
				}
				if len(allowed) > 0 {
					args = append(args, "--allowedTools", strings.Join(allowed, ","))
				}
			}
		}
	}

	stdout, stderr, runErr := c.execCLI(ctx, workDir, remote, ec.ContextID, args, prompt)
	parsed, ok := parseClaudeJSON(stdout)
	if ok {
		newSession = parsed.SessionID
		result = parsed.Result
		if parsed.IsError {
			if result == "" {
				result = strings.TrimSpace(stderr)
			}
			if result == "" {
				result = "claude 실행 오류"
			}
			return "", newSession, errors.New(result)
		}
		if runErr == nil {
			return result, newSession, nil
		}
	}
	if runErr != nil {
		return "", newSession, cliError("claude", runErr, stdout, stderr)
	}
	return strings.TrimSpace(stdout), newSession, nil
}

func (c *CLI) runCodex(ctx context.Context, ec *a2asrv.ExecutorContext, workDir string, remote bool, sessionID, prompt string) (result, newSession string, err error) {
	tmp, err := os.CreateTemp("", "axpace-codex-*.txt")
	if err != nil {
		return "", "", err
	}
	outFile := tmp.Name()
	tmp.Close()
	defer os.Remove(outFile)

	var args []string
	if sessionID == "" {
		args = []string{"exec", "--json", "--skip-git-repo-check", "--cd", workDir, "-o", outFile, "--sandbox", "workspace-write"}
		if c.space.Model != "" {
			args = append(args, "--model", c.space.Model)
		}
		if remote {
			args = append(args, "--ignore-user-config")
		} else {
			args = append(args, BuildCodexMCPArgs(c.axpaceBin, c.socket, c.space.Name, ec.ContextID, c.connectors, c.connectorToken, c.space.StrictConnectors)...)
		}
		args = append(args, "-")
	} else {
		args = []string{"exec", "resume", "--json", "--skip-git-repo-check", "-o", outFile}
		if c.space.Model != "" {
			args = append(args, "--model", c.space.Model)
		}
		if remote {
			args = append(args, "--ignore-user-config")
		} else {
			args = append(args, BuildCodexMCPArgs(c.axpaceBin, c.socket, c.space.Name, ec.ContextID, c.connectors, c.connectorToken, c.space.StrictConnectors)...)
		}
		args = append(args, sessionID, "-")
	}

	stdout, stderr, runErr := c.execCLI(ctx, workDir, remote, ec.ContextID, args, prompt)
	tid, fallbackMsg := parseCodexJSONL(stdout)
	if tid != "" {
		newSession = tid
	} else {
		newSession = sessionID
	}
	if b, rerr := os.ReadFile(outFile); rerr == nil && strings.TrimSpace(string(b)) != "" {
		result = strings.TrimSpace(string(b))
	} else if fallbackMsg != "" {
		result = fallbackMsg
	} else {
		result = strings.TrimSpace(stdout)
	}
	if runErr != nil {
		return "", newSession, cliError("codex", runErr, result, stderr)
	}
	return result, newSession, nil
}

func (c *CLI) execCLI(ctx context.Context, workDir string, remote bool, contextID string, args []string, prompt string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Dir = workDir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = c.childEnv(remote, contextID)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func (c *CLI) childEnv(remote bool, contextID string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case EnvSocket, EnvSpace, EnvAgent, EnvContext:
			continue
		}
		out = append(out, kv)
	}
	if !remote {
		if c.socket != "" {
			out = append(out, EnvSocket+"="+c.socket)
		}
		out = append(out, EnvSpace+"="+c.space.Name, EnvAgent+"="+c.space.Name)
		if contextID != "" {
			out = append(out, EnvContext+"="+contextID)
		}
	}
	return out
}

func (c *CLI) extractFiles(ec *a2asrv.ExecutorContext, remote bool, workDir string) []string {
	if ec.Message == nil {
		return nil
	}
	var inDir string
	if remote && workDir != "" {
		inDir = filepath.Join(workDir, "in")
	} else if c.filesDir != "" {
		inDir = filepath.Join(c.filesDir, "in", SafeName(string(ec.TaskID)))
	}
	var out []string
	for i, p := range ec.Message.Parts {
		if raw, ok := p.Content.(a2a.Raw); ok && inDir != "" {
			path, err := saveRawFile(inDir, i, p, raw)
			if err != nil {
				c.log.Warn("첨부 파일 저장 실패", "task", ec.TaskID, "err", err)
				continue
			}
			out = append(out, path)
		}
	}
	return out
}

func (c *CLI) lockContext(contextID string) func() {
	if contextID == "" {
		return func() {}
	}
	c.mu.Lock()
	mu := c.ctxLocks[contextID]
	if mu == nil {
		mu = &sync.Mutex{}
		c.ctxLocks[contextID] = mu
	}
	c.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// BuildClaudeMCPConfig produces the JSON string passed to `claude --mcp-config` (and printed by
// `axpace space connectors <space> --mcp-json`) containing Axpace's own MCP server plus ONLY the
// connectors selected for that space.
func BuildClaudeMCPConfig(bin, socket, space, contextID string, connectors []config.Connector, tokenFn func(string) string) (string, error) {
	servers := map[string]any{}
	if bin != "" && socket != "" {
		env := map[string]string{
			EnvSocket: socket,
			EnvSpace:  space,
			EnvAgent:  space,
		}
		if contextID != "" {
			env[EnvContext] = contextID
		}
		servers["axpace"] = map[string]any{
			"command": bin,
			"args":    []string{"mcp", "--as", space},
			"env":     env,
		}
	}
	for _, conn := range connectors {
		servers[conn.Name] = claudeConnectorEntry(conn, tokenFn)
	}
	cfg := map[string]any{"mcpServers": servers}
	b, err := json.Marshal(cfg)
	return string(b), err
}

func claudeConnectorEntry(conn config.Connector, tokenFn func(string) string) map[string]any {
	switch conn.Transport {
	case config.ConnectorHTTP, config.ConnectorSSE:
		entry := map[string]any{
			"type": conn.Transport,
			"url":  conn.URL,
		}
		headers := mergedConnectorHeaders(conn, tokenFn)
		if len(headers) > 0 {
			entry["headers"] = headers
		}
		return entry
	default: // stdio
		entry := map[string]any{
			"command": conn.Command,
		}
		if len(conn.Args) > 0 {
			entry["args"] = conn.Args
		}
		if len(conn.Env) > 0 {
			entry["env"] = conn.Env
		}
		return entry
	}
}

// BuildCodexMCPArgs builds Codex CLI flags (`--ignore-user-config` + `-c mcp_servers.<name>...`)
// so a Codex space loads ONLY the connectors selected for it (plus `axpace`).
func BuildCodexMCPArgs(bin, socket, space, contextID string, connectors []config.Connector, tokenFn func(string) string, strict bool) []string {
	var args []string
	isolate := len(connectors) > 0 || strict
	if isolate {
		// Ignore global ~/.codex/config.toml MCP servers while keeping user auth intact.
		args = append(args, "--ignore-user-config")
	}
	if bin != "" && socket != "" && isolate {
		env := map[string]string{
			EnvSocket: socket,
			EnvSpace:  space,
			EnvAgent:  space,
		}
		if contextID != "" {
			env[EnvContext] = contextID
		}
		args = append(args, codexStdioArgs("axpace", bin, []string{"mcp", "--as", space}, env)...)
	}
	for _, conn := range connectors {
		switch conn.Transport {
		case config.ConnectorHTTP, config.ConnectorSSE:
			prefix := "mcp_servers." + conn.Name + "."
			args = append(args, "-c", prefix+"url="+strconv.Quote(conn.URL))
			if headers := mergedConnectorHeaders(conn, tokenFn); len(headers) > 0 {
				args = append(args, "-c", prefix+"http_headers="+tomlInlineTable(headers))
			}
		default: // stdio
			args = append(args, codexStdioArgs(conn.Name, conn.Command, conn.Args, conn.Env)...)
		}
	}
	return args
}

func codexStdioArgs(name, command string, cmdArgs []string, env map[string]string) []string {
	prefix := "mcp_servers." + name + "."
	out := []string{"-c", prefix + "command=" + strconv.Quote(command)}
	if len(cmdArgs) > 0 {
		quoted := make([]string, len(cmdArgs))
		for i, a := range cmdArgs {
			quoted[i] = strconv.Quote(a)
		}
		out = append(out, "-c", prefix+"args=["+strings.Join(quoted, ", ")+"]")
	}
	if len(env) > 0 {
		out = append(out, "-c", prefix+"env="+tomlInlineTable(env))
	}
	return out
}

func mergedConnectorHeaders(conn config.Connector, tokenFn func(string) string) map[string]string {
	if len(conn.Headers) == 0 && !conn.HasToken {
		return nil
	}
	out := make(map[string]string, len(conn.Headers)+1)
	for k, v := range conn.Headers {
		out[k] = v
	}
	if conn.HasToken && tokenFn != nil {
		if tok := tokenFn(conn.Name); tok != "" {
			out["Authorization"] = "Bearer " + tok
		}
	}
	return out
}

func tomlInlineTable(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, strconv.Quote(k)+" = "+strconv.Quote(m[k]))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

type claudeOutput struct {
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
	IsError   bool   `json:"is_error"`
}

func parseClaudeJSON(stdout string) (claudeOutput, bool) {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return claudeOutput{}, false
	}
	var one claudeOutput
	if json.Unmarshal([]byte(s), &one) == nil && (one.SessionID != "" || one.Result != "" || one.IsError) {
		return one, true
	}
	// If stdout contains multiple JSON lines, look for the last result object.
	var last claudeOutput
	found := false
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var item claudeOutput
		if json.Unmarshal([]byte(line), &item) == nil && (item.SessionID != "" || item.Result != "" || item.IsError) {
			last = item
			found = true
		}
	}
	return last, found
}

func parseCodexJSONL(stdout string) (threadID, lastMessage string) {
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			ThreadID  string `json:"thread_id"`
			SessionID string `json:"session_id"`
			Item      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.ThreadID != "" {
			threadID = ev.ThreadID
		} else if ev.SessionID != "" && threadID == "" {
			threadID = ev.SessionID
		}
		if ev.Item.Text != "" && (ev.Item.Type == "agent_message" || ev.Item.Type == "message") {
			lastMessage = ev.Item.Text
		}
	}
	return threadID, lastMessage
}

func cliError(runner string, runErr error, stdout, stderr string) error {
	var execErr *exec.Error
	if errors.As(runErr, &execErr) {
		return fmt.Errorf("%s CLI를 찾을 수 없습니다 (PATH에 설치되어 있는지 확인하세요): %w", runner, runErr)
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = strings.TrimSpace(stdout)
	}
	if len(detail) > 400 {
		detail = detail[:400] + "…"
	}
	if detail != "" {
		return fmt.Errorf("%s 실행 실패 (%v): %s", runner, runErr, detail)
	}
	return fmt.Errorf("%s 실행 실패: %w", runner, runErr)
}
