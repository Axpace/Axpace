// Package executor holds the a2asrv.AgentExecutor implementations behind each space runner.
package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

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

// Environment variables passed to agent sessions inside a space and used by CLI / MCP.
const (
	EnvSocket  = "AXPACE_SOCKET"
	EnvSpace   = "AXPACE_SPACE"
	EnvAgent   = "AXPACE_AGENT" // legacy fallback for EnvSpace
	EnvContext = "AXPACE_CONTEXT"
)

// OutDir is the folder in a published space's isolated work folder whose files are returned as results.
const OutDir = "out"

// SessionStore remembers which native CLI session/thread ID belongs to an A2A conversation.
type SessionStore interface {
	Get(ctx context.Context, contextID string) (string, bool, error)
	Put(ctx context.Context, contextID, sessionID string) error
}

// Deps are what executors need from the hub.
type Deps struct {
	// Caller sends messages to other spaces (echo runner uses it directly).
	Caller Caller
	// Socket is the hub's Unix socket, passed to agent sessions in owner spaces.
	Socket string
	// AxpaceBin is the axpace executable used to inject the Axpace MCP server into claude sessions.
	AxpaceBin string
	// Sessions persists A2A contextId → native CLI session ID per space.
	Sessions SessionStore
	// Turn is called when an agent session starts working on a task; the returned func when it stops.
	Turn func(ctx context.Context, ec *a2asrv.ExecutorContext) (end func())
	// WorkSpace isolates published spaces' remote requests under Root/<conversation>/out.
	WorkSpace *WorkSpace
	// Isolation configures OS or container isolation for external requests (published CLI spaces only).
	Isolation *config.Isolation
	// CustomRunners holds declarative custom CLI runner definitions loaded from <home>/runners/*.yaml.
	CustomRunners map[string]config.CustomRunner
	// FilesDir stores files attached to incoming local requests.
	FilesDir string
	// Persist updates a task recovered after a hub restart directly in SQLite.
	Persist func(ctx context.Context, taskID a2a.TaskID, state a2a.TaskState, text string, artifacts []*a2a.Artifact) error
	// OutFiles collects result files from a published space's out/ folder when a recovered remote task completes.
	OutFiles func(contextID string) []*a2a.Artifact
	// RemoteA2A dependencies (step 5: RunnerRemoteA2A).
	Links      Links
	RemoteDial func(ctx context.Context, sub string) (RemoteClient, error)
	CanPush    func() bool
	Push       PushReceiver
	PollMin    time.Duration
	PollMax    time.Duration
	Logger     *slog.Logger
}

// WorkSpace gives each external conversation of a published space its own folder
// (Root/<conversation>) with an out/ folder for result files.
type WorkSpace struct {
	Root string
}

// Dir returns the folder of one conversation, creating it with its out/ folder.
// It rejects symlinks on out/ using os.OpenRoot so untrusted work inside dir cannot redirect host reads.
func (w *WorkSpace) Dir(contextID string) (string, error) {
	dir := filepath.Join(w.Root, SafeName(contextID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if fi, err := root.Lstat(OutDir); err == nil {
		if !fi.IsDir() {
			return "", fmt.Errorf("%s/%s가 디렉터리가 아닙니다", dir, OutDir)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if merr := root.Mkdir(OutDir, 0o700); merr != nil {
			return "", merr
		}
	} else {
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

// New returns the executor for a space's runner.
func New(space config.Space, d Deps) (a2asrv.AgentExecutor, error) {
	switch space.Runner {
	case config.RunnerEcho:
		return &Echo{Name: space.Name, Caller: d.Caller}, nil
	case config.RunnerMailbox, config.RunnerRemoteBridge, config.RunnerHuman:
		return NewMailbox(space, d), nil
	case config.RunnerRemoteA2A:
		if d.RemoteDial == nil || d.Links == nil {
			return nil, fmt.Errorf("remote-a2a 스페이스 %s의 원격 연결 설정이 없습니다", space.Name)
		}
		return &Proxy{
			Ref:           space.Name,
			PersonalSpace: true,
			Dial:          d.RemoteDial,
			Links:         d.Links,
			CanPush:       d.CanPush,
			Push:          d.Push,
			FilesDir:      d.FilesDir,
			PollMin:       d.PollMin,
			PollMax:       d.PollMax,
			Logger:        d.Logger,
		}, nil
	default:
		if config.IsBuiltinCLIRunner(space.Runner) {
			return NewCLI(space, d)
		}
		if d.CustomRunners != nil {
			if _, ok := d.CustomRunners[space.Runner]; ok {
				return NewCLI(space, d)
			}
		}
		return nil, config.ValidateRunner(space.Runner)
	}
}

// Caller lets an agent send a message to another space on the same hub.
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
