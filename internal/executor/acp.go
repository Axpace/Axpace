package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/integrations/executor/a2aacp"

	"github.com/axpace/axpace/internal/config"
)

// Environment variables the hub gives to local agent processes and to the Axpace MCP server.
const (
	EnvSocket  = "AXPACE_SOCKET"
	EnvAgent   = "AXPACE_AGENT"
	EnvContext = "AXPACE_CONTEXT"
)

// MCPServerName is the name of the MCP server the hub adds to every local agent session.
// Agents see its tools as e.g. mcp__axpace__send_message.
const MCPServerName = "axpace"

// Deps are what executors need from the hub.
type Deps struct {
	// Caller sends messages to other agents (echo agents use it directly).
	Caller Caller
	// Socket is the hub's Unix socket, given to agent processes and the MCP server.
	Socket string
	// AxpaceBin is the axpace executable that serves the MCP tools (`axpace mcp --as <agent>`).
	AxpaceBin string
	// LogDir receives the stderr of agent processes. Discarded if empty.
	LogDir string
	// Sessions remembers which ACP session belongs to which A2A context.
	Sessions a2aacp.SessionStore
	// Turn is called when an agent starts working on a task; the returned func when it stops.
	Turn func(ctx context.Context, ec *a2asrv.ExecutorContext) (end func())
	// Abandoned stores the final state of a task that waited for an answer when its agent stopped.
	Abandoned func(ctx context.Context, ev *a2a.TaskStatusUpdateEvent)
	// Sandbox runs a published agent in its own folder without the Axpace tools (design §5.1).
	Sandbox *Sandbox
	Logger  *slog.Logger
}

// Sandbox is where a published agent works on other people's requests: like a guest room, it gets
// its own folder per conversation (Root/<conversation>), its results go in out/ there, it has no
// Axpace tools (so it can't reach the user's other agents), and it may only read, edit, search and
// think. Shell commands and network access are refused unless AllowTools lists them.
type Sandbox struct {
	Root       string
	AllowTools []string
}

// SandboxTools are the tool kinds a published agent may use without asking.
var SandboxTools = []string{"read", "edit", "search", "think"}

// OutDir is the folder in a sandbox conversation whose files are returned as results.
const OutDir = "out"

// Dir returns the folder of one conversation, creating it with its out/ folder.
func (s *Sandbox) Dir(contextID string) (string, error) {
	dir := filepath.Join(s.Root, SafeName(contextID))
	if err := os.MkdirAll(filepath.Join(dir, OutDir), 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// SafeName turns an ID that may come from another hub into a file name.
func SafeName(id string) string {
	ok := id != "" && len(id) <= 64
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			ok = false
			break
		}
	}
	if ok {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "x" + hex.EncodeToString(sum[:12])
}

// answer decides a published agent's permission request: allowed kinds pass, everything else is
// refused. The requester is never asked: it is the provider's computer, not theirs. Questions
// that are not about tools (forms) go to the requester.
func (s *Sandbox) answer(q a2aacp.Question) (a2aacp.Answer, bool) {
	if q.Tool == nil {
		return a2aacp.Answer{}, false
	}
	allowed := false
	for _, k := range append(append([]string{}, SandboxTools...), s.AllowTools...) {
		if k == q.Tool.Kind {
			allowed = true
		}
	}
	ids := []string{a2aacp.OptionReject, a2aacp.OptionRejectAlways, a2aacp.OptionCancel}
	if allowed {
		ids = []string{a2aacp.OptionOnce, a2aacp.OptionAlways}
	}
	for _, id := range ids {
		for _, o := range q.Options {
			if o == id {
				return a2aacp.Answer{Option: id}, true
			}
		}
	}
	return a2aacp.Answer{Option: a2aacp.OptionCancel}, true
}

// New returns the executor for an agent's kind.
func New(agent config.Agent, d Deps) (a2asrv.AgentExecutor, error) {
	switch agent.Kind {
	case config.KindEcho:
		return &Echo{Name: agent.Name, Caller: d.Caller}, nil
	case config.KindLocalACP:
		return NewACP(agent, d)
	default:
		return nil, config.ValidateKind(agent.Kind)
	}
}

// ACP runs a local coding agent (Claude Code, Codex, ...) through its ACP adapter.
type ACP struct {
	*a2aacp.Executor
	logFile io.Closer
}

// NewACP builds the executor of a local-acp agent. The agent process starts on the first task,
// so a missing adapter doesn't stop the hub; that task fails with the reason instead.
func NewACP(agent config.Agent, d Deps) (*ACP, error) {
	argv, err := config.SplitCmd(agent.Cmd)
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return nil, errors.New("local-acp 에이전트에는 cmd가 필요합니다 (예: claude-agent-acp)")
	}
	if d.AxpaceBin == "" {
		return nil, errors.New("axpace 실행 파일 경로가 필요합니다")
	}
	cwd := agent.Cwd
	if cwd == "" {
		if cwd, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	if d.Sandbox != nil {
		// The agent never sees the user's own folder.
		cwd = d.Sandbox.Root
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			return nil, err
		}
	}
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("작업 폴더 %q가 없습니다", cwd)
	}

	proc := a2aacp.Process{
		Argv: argv,
		Dir:  cwd,
		Env:  []string{EnvSocket + "=" + d.Socket, EnvAgent + "=" + agent.Name},
	}
	if d.Sandbox != nil {
		// No way back to the hub from a published agent's process.
		proc.Env = []string{EnvSocket + "=", EnvAgent + "=" + agent.Name}
	}
	var logFile *os.File
	if d.LogDir != "" {
		if err := os.MkdirAll(d.LogDir, 0o700); err != nil {
			return nil, err
		}
		logFile, err = os.OpenFile(filepath.Join(d.LogDir, agent.Name+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		proc.Stderr = logFile
	}

	rules := a2aacp.ToolRules{Allow: agent.Allow, Deny: agent.Deny}
	cfg := &a2aacp.Config{
		// One process serves every conversation of the agent; it starts on demand and stops when idle.
		Pool: &a2aacp.PoolConfig{
			Key:         func(context.Context, string) (string, error) { return "", nil },
			IdleTimeout: 30 * time.Minute,
		},
		StartTimeout: 2 * time.Minute,
		SessionStore: d.Sessions,
		Session: func(_ context.Context, ec *a2asrv.ExecutorContext) (a2aacp.SessionParams, error) {
			if d.Sandbox != nil {
				dir, err := d.Sandbox.Dir(ec.ContextID)
				if err != nil {
					return a2aacp.SessionParams{}, err
				}
				return a2aacp.SessionParams{Cwd: dir, MCPServers: []json.RawMessage{}}, nil
			}
			srv, err := MCPServerJSON(d.AxpaceBin, d.Socket, agent.Name, ec.ContextID)
			if err != nil {
				return a2aacp.SessionParams{}, err
			}
			return a2aacp.SessionParams{Cwd: cwd, MCPServers: []json.RawMessage{srv}}, nil
		},
		AutoAnswer: a2aacp.AutoAnswerFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext, q a2aacp.Question) (a2aacp.Answer, bool) {
			if d.Sandbox != nil {
				return d.Sandbox.answer(q)
			}
			if a, ok := rules.AutoAnswer(ctx, ec, q); ok {
				return a, true
			}
			return allowAxpaceTools(q)
		}),
		Turn:      d.Turn,
		Abandoned: d.Abandoned,
	}
	exec, err := a2aacp.NewExecutor(context.Background(), proc, cfg)
	if err != nil {
		if logFile != nil {
			logFile.Close()
		}
		return nil, err
	}
	a := &ACP{Executor: exec}
	if logFile != nil {
		a.logFile = logFile
	}
	return a, nil
}

// Shutdown stops the agent processes, waiting up to ctx for running tasks.
func (a *ACP) Shutdown(ctx context.Context) error {
	err := a.Executor.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, a.Executor.Close())
	}
	if a.logFile != nil {
		err = errors.Join(err, a.logFile.Close())
	}
	return err
}

// allowAxpaceTools approves calls of the hub's own MCP tools: asking the user before an agent may
// talk to another of the user's agents would make every hand-off wait. Agents name MCP tools
// differently (Claude Code: mcp__axpace__send_message), so this matches the server name in the title.
func allowAxpaceTools(q a2aacp.Question) (a2aacp.Answer, bool) {
	if q.Tool == nil {
		return a2aacp.Answer{}, false
	}
	if !isAxpaceTool(q.Tool.Title) {
		return a2aacp.Answer{}, false
	}
	for _, id := range []string{a2aacp.OptionOnce, a2aacp.OptionAlways} {
		for _, o := range q.Options {
			if o == id {
				return a2aacp.Answer{Option: id}, true
			}
		}
	}
	return a2aacp.Answer{}, false
}

// AxpaceTools are the tools of the Axpace MCP server (see package mcpserver).
var AxpaceTools = []string{"list_agents", "find_agents", "propose_recipients", "send_message", "get_task", "reply", "cancel_task"}

// isAxpaceTool reports whether a permission title names one of the Axpace MCP tools,
// e.g. "mcp__axpace__send_message" (Claude Code) or "axpace.send_message".
func isAxpaceTool(title string) bool {
	title = strings.ToLower(title)
	if !strings.Contains(title, MCPServerName) {
		return false
	}
	for _, t := range AxpaceTools {
		for _, sep := range []string{"__", ".", "/", ":", " "} {
			if strings.Contains(title, MCPServerName+sep+t) {
				return true
			}
		}
	}
	return false
}

// MCPServerJSON is the ACP McpServer entry (stdio) that runs `axpace mcp --as <agent>` for one conversation.
func MCPServerJSON(bin, socket, agent, contextID string) (json.RawMessage, error) {
	type envVar struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	return json.Marshal(struct {
		Name    string   `json:"name"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Env     []envVar `json:"env"`
	}{
		Name:    MCPServerName,
		Command: bin,
		Args:    []string{"mcp", "--as", agent},
		Env: []envVar{
			{EnvSocket, socket},
			{EnvAgent, agent},
			{EnvContext, contextID},
		},
	})
}
