// Package executor holds the a2asrv.AgentExecutor implementations behind each agent kind.
package executor

import (
	"context"
	"fmt"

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

// Caller lets an agent send a message to another agent on the same hub.
// The hub implements it; the call goes through the hub's A2A endpoint like any other request.
type Caller interface {
	Send(ctx context.Context, from, to string, msg *a2a.Message) (a2a.SendMessageResult, error)
}

// New returns the executor for an agent's kind.
func New(agent config.Agent, caller Caller) (a2asrv.AgentExecutor, error) {
	switch agent.Kind {
	case config.KindEcho:
		return &Echo{Name: agent.Name, Caller: caller}, nil
	default:
		return nil, config.ValidateKind(agent.Kind)
	}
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
			for _, p := range art.Parts {
				if t, ok := p.Content.(a2a.Text); ok {
					if s != "" {
						s += "\n"
					}
					s += string(t)
				}
			}
		}
		if s == "" && v.Status.Message != nil {
			s = TextOf(v.Status.Message)
		}
		return s
	}
	return fmt.Sprintf("%v", r)
}
