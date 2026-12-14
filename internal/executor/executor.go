// Package executor holds the a2asrv.AgentExecutor implementations behind each agent kind.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

// Metadata keys Axpace sets on messages (design §6.4).
const (
	MetaHops       = "axpace/hops"
	MetaParentTask = "axpace/parentTask"
	MetaFrom       = "axpace/from"
)

// Environment variables local agents can use with `axpace work`, `axpace send` and `axpace mcp`.
const (
	EnvSocket  = "AXPACE_SOCKET"
	EnvAgent   = "AXPACE_AGENT"
	EnvContext = "AXPACE_CONTEXT"
)

// OutDir is the folder in a published agent's isolated work folder whose files are returned as results.
const OutDir = "out"

// Deps are what executors need from the hub.
type Deps struct {
	// Caller sends messages to other agents (echo agents use it directly).
	Caller Caller
	// Turn is called when an agent starts working on a task; the returned func when it stops.
	Turn func(ctx context.Context, ec *a2asrv.ExecutorContext) (end func())
	// WorkSpace isolates published agents' remote requests under Root/<conversation>/out.
	WorkSpace *WorkSpace
	// FilesDir stores files attached to incoming local requests.
	FilesDir string
	// Persist updates a task recovered after a hub restart directly in SQLite.
	Persist func(ctx context.Context, taskID a2a.TaskID, state a2a.TaskState, text string, artifacts []*a2a.Artifact) error
	// OutFiles collects result files from a published agent's out/ folder when a recovered remote task completes.
	OutFiles func(contextID string) []*a2a.Artifact
	Logger   *slog.Logger
}

// WorkSpace gives each external conversation of a published agent its own folder
// (Root/<conversation>) with an out/ folder for result files.
type WorkSpace struct {
	Root string
}

// Dir returns the folder of one conversation, creating it with its out/ folder.
func (w *WorkSpace) Dir(contextID string) (string, error) {
	dir := filepath.Join(w.Root, SafeName(contextID))
	if err := os.MkdirAll(filepath.Join(dir, OutDir), 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// SafeName turns an ID that may come from another hub into a safe file name.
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

// New returns the executor for an agent's kind.
func New(agent config.Agent, d Deps) (a2asrv.AgentExecutor, error) {
	switch agent.Kind {
	case config.KindEcho:
		return &Echo{Name: agent.Name, Caller: d.Caller}, nil
	case config.KindLocal:
		return NewMailbox(agent, d), nil
	default:
		return nil, config.ValidateKind(agent.Kind)
	}
}

// Caller lets an agent send a message to another agent on the same hub.
// The hub implements it; the call goes through the hub's A2A endpoint like any other request.
type Caller interface {
	Send(ctx context.Context, from, to string, msg *a2a.Message) (a2a.SendMessageResult, error)
}

// Hops reads the hop count from message metadata. JSON numbers decode as float64.
func Hops(m *a2a.Message) int {
	if m == nil || m.Metadata == nil {
		return 0
	}
	switch v := m.Metadata[MetaHops].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// TextOf joins the text parts of a message.
func TextOf(m *a2a.Message) string {
	if m == nil {
		return ""
	}
	s := ""
	for _, p := range m.Parts {
		if t, ok := p.Content.(a2a.Text); ok {
			if s != "" {
				s += "\n"
			}
			s += string(t)
		}
	}
	return s
}

// ResultText extracts readable text from a SendMessage result: the reply message,
// or the task's artifacts, or its final status message.
func ResultText(r a2a.SendMessageResult) string {
	switch v := r.(type) {
	case *a2a.Message:
		return TextOf(v)
	case *a2a.Task:
		s := ""
		for _, art := range v.Artifacts {
			// Concatenate text parts within one artifact and insert newlines between separate artifacts.
			part := ""
			for _, p := range art.Parts {
				if t, ok := p.Content.(a2a.Text); ok {
					part += string(t)
				}
			}
			if part != "" {
				if s != "" {
					s += "\n"
				}
				s += part
			}
		}
		if s == "" && v.Status.Message != nil {
			s = TextOf(v.Status.Message)
		}
		return s
	}
	return fmt.Sprintf("%v", r)
}
