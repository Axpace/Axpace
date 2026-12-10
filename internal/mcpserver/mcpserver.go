// Package mcpserver is the Axpace MCP server the hub adds to every local agent session
// (`axpace mcp --as <agent>`). Its tools let the agent find the user's other agents,
// hand them work through the hub and follow up on it.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

// Version is reported to MCP clients.
const Version = "0.3.0"

// DefaultWait is how long send_message and reply wait for a result before returning the task to
// check later, when a local agent calls. Agents run their tools without a short timeout.
const DefaultWait = 10 * time.Minute

// UserWait is the default wait when the user's own app (Claude Desktop, an interactive Claude Code)
// calls: those apps may give up on a tool call after a minute or two.
const UserWait = 50 * time.Second

// Server holds who the tools act for.
type Server struct {
	// Socket is the hub's socket.
	Socket string
	// Agent is the agent using the tools. Every call is made in its name.
	// Empty means the user: the tools are added to the user's own app, e.g. Claude Desktop.
	Agent string
	// Context is the agent's conversation, which links its calls to the task it works on.
	Context string
}

// New returns the MCP server with Axpace's tools.
func New(s *Server) *mcp.Server {
	instr := "Axpace connects you with the user's other AI agents (for example Claude Code and Codex). " +
		"Use list_agents to see who is available, send_message to hand one of them a task and get its answer, " +
		"get_task to check on work that is still running, and reply when an agent asks a question (state input-required)."
	if s.Agent == "" {
		instr += " You act for the user. When an agent asks for permission or a decision, ask the user and pass on their answer with reply; " +
			"don't approve on your own. Agents work in the background and long tasks keep running: if send_message returns while the task is still working, check again with get_task(wait_seconds=50)."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "axpace", Version: Version}, &mcp.ServerOptions{Instructions: instr})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_agents",
		Description: "List the user's other agents you can send work to, with what each one does.",
	}, s.listAgents)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "send_message",
		Description: "Send a task or question to another of the user's agents and wait for its answer. " +
			"Pass context_id from an earlier result to continue the same conversation with that agent. " +
			"If the agent is still working when the wait ends, you get the task_id to check with get_task.",
	}, s.sendMessage)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_task",
		Description: "Get the state and result of a task you sent. Optionally wait up to wait_seconds for it to finish.",
	}, s.getTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "reply",
		Description: "Answer a task that is in state input-required (the agent asked a question or needs permission), " +
			"then wait for the task to continue. For permission questions answer with one of the offered options, e.g. once or reject.",
	}, s.reply)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cancel_task",
		Description: "Cancel a task you sent that is no longer needed.",
	}, s.cancelTask)
	return srv
}

// Run serves the tools over stdio until the client disconnects.
func Run(ctx context.Context, s *Server) error {
	return New(s).Run(ctx, &mcp.StdioTransport{})
}

// --- tool inputs and outputs ---

type listAgentsIn struct{}

// AgentOut describes one agent.
type AgentOut struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

type listAgentsOut struct {
	Agents []AgentOut `json:"agents"`
}

type sendIn struct {
	To          string `json:"to" jsonschema:"name of the agent, from list_agents"`
	Text        string `json:"text" jsonschema:"the request; include everything the agent needs, it does not see your conversation"`
	ContextID   string `json:"context_id,omitempty" jsonschema:"continue an earlier conversation with the same agent"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result (default 600 for agents, 50 in the user's app; 0 returns right away)"`
}

type taskIn struct {
	TaskID      string `json:"task_id"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"wait up to this long for the task to finish or ask something (default 0)"`
}

type replyIn struct {
	TaskID      string `json:"task_id"`
	Text        string `json:"text" jsonschema:"your answer"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result (default 600 for agents, 50 in the user's app)"`
}

type cancelIn struct {
	TaskID string `json:"task_id"`
}

// TaskOut is what the tools report about a task.
type TaskOut struct {
	TaskID    string `json:"task_id"`
	Agent     string `json:"agent"`
	ContextID string `json:"context_id"`
	// State is submitted, working, input-required, completed, failed, canceled or rejected.
	State string `json:"state"`
	// Result is the agent's answer so far.
	Result string `json:"result,omitempty"`
	// Question is what the agent asks when State is input-required; answer it with reply.
	Question string `json:"question,omitempty"`
	// Note explains what to do next, if anything.
	Note string `json:"note,omitempty"`
}

// --- handlers ---

func (s *Server) listAgents(ctx context.Context, _ *mcp.CallToolRequest, _ listAgentsIn) (*mcp.CallToolResult, listAgentsOut, error) {
	var all []hub.AgentInfo
	if err := hub.Admin(ctx, s.Socket, "/axpace/api/agents", &all); err != nil {
		return nil, listAgentsOut{}, hubErr(err)
	}
	out := listAgentsOut{Agents: []AgentOut{}}
	for _, a := range all {
		if a.Name == s.Agent {
			continue
		}
		out.Agents = append(out.Agents, AgentOut{Name: a.Name, Kind: a.Kind, Description: a.Description})
	}
	return nil, out, nil
}

func (s *Server) sendMessage(ctx context.Context, _ *mcp.CallToolRequest, in sendIn) (*mcp.CallToolResult, TaskOut, error) {
	if in.To == "" || in.Text == "" {
		return nil, TaskOut{}, errors.New("to와 text가 필요합니다 (to and text are required)")
	}
	if s.Agent != "" && in.To == s.Agent {
		return nil, TaskOut{}, errors.New("자기 자신에게는 보낼 수 없습니다 (you cannot send to yourself)")
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(in.Text))
	msg.ContextID = in.ContextID
	t, err := s.send(ctx, in.To, msg)
	if err != nil {
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, in.To, t, s.waitFor(in.WaitSeconds))
	return nil, out, err
}

func (s *Server) getTask(ctx context.Context, _ *mcp.CallToolRequest, in taskIn) (*mcp.CallToolResult, TaskOut, error) {
	ti, err := s.task(ctx, in.TaskID)
	if err != nil {
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, ti.Agent, ti.Task, time.Duration(max(in.WaitSeconds, 0))*time.Second)
	return nil, out, err
}

func (s *Server) reply(ctx context.Context, _ *mcp.CallToolRequest, in replyIn) (*mcp.CallToolResult, TaskOut, error) {
	ti, err := s.task(ctx, in.TaskID)
	if err != nil {
		return nil, TaskOut{}, err
	}
	if ti.Task.Status.State != a2a.TaskStateInputRequired {
		return nil, TaskOut{}, fmt.Errorf("작업이 답을 기다리지 않습니다: %s (the task is not waiting for an answer)", stateName(ti.Task.Status.State))
	}
	msg := a2a.NewMessageForTask(a2a.MessageRoleUser, ti.Task, a2a.NewTextPart(in.Text))
	t, err := s.send(ctx, ti.Agent, msg)
	if err != nil {
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, ti.Agent, t, s.waitFor(in.WaitSeconds))
	return nil, out, err
}

func (s *Server) cancelTask(ctx context.Context, _ *mcp.CallToolRequest, in cancelIn) (*mcp.CallToolResult, TaskOut, error) {
	ti, err := s.task(ctx, in.TaskID)
	if err != nil {
		return nil, TaskOut{}, err
	}
	c, err := s.client(ctx, ti.Agent)
	if err != nil {
		return nil, TaskOut{}, err
	}
	defer c.Destroy()
	t, err := c.CancelTask(ctx, &a2a.CancelTaskRequest{ID: ti.Task.ID})
	if err != nil {
		return nil, TaskOut{}, err
	}
	return nil, describe(ti.Agent, t), nil
}

// --- helpers ---

func (s *Server) waitFor(sec *int) time.Duration {
	if sec == nil {
		if s.Agent == "" {
			return UserWait
		}
		return DefaultWait
	}
	return time.Duration(max(*sec, 0)) * time.Second
}

func (s *Server) client(ctx context.Context, to string) (interface {
	SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error)
	CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error)
	Destroy() error
}, error) {
	return hub.NewClient(ctx, s.Socket, to, hub.Identity{Agent: s.Agent, Context: s.Context})
}

// send hands the message to the hub without waiting; waiting happens in wait, so that a long task
// returns its ID instead of holding the tool call forever.
func (s *Server) send(ctx context.Context, to string, msg *a2a.Message) (*a2a.Task, error) {
	c, err := s.client(ctx, to)
	if err != nil {
		return nil, err
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return nil, fmt.Errorf("%s에게 보내기 실패 (sending to %s failed): %w", to, to, hubErr(err))
	}
	switch v := res.(type) {
	case *a2a.Task:
		return v, nil
	case *a2a.Message:
		// The agent answered right away without a task.
		return &a2a.Task{ID: v.TaskID, ContextID: v.ContextID, Status: a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: v}}, nil
	}
	return nil, fmt.Errorf("예상하지 못한 응답 %T", res)
}

func (s *Server) task(ctx context.Context, id string) (hub.TaskInfo, error) {
	var ti hub.TaskInfo
	if id == "" {
		return ti, errors.New("task_id가 필요합니다 (task_id is required)")
	}
	if err := hub.Admin(ctx, s.Socket, "/axpace/api/tasks/"+id, &ti); err != nil {
		if errors.Is(err, hub.ErrNotFound) {
			return ti, fmt.Errorf("작업 %s이 없습니다 (no such task)", id)
		}
		return ti, hubErr(err)
	}
	return ti, nil
}

// wait polls the task until it needs attention (finished or asking) or d passes.
func (s *Server) wait(ctx context.Context, agent string, t *a2a.Task, d time.Duration) (TaskOut, error) {
	deadline := time.Now().Add(d)
	delay := 200 * time.Millisecond
	for !settled(t) && time.Now().Before(deadline) && t.ID != "" {
		select {
		case <-ctx.Done():
			return describe(agent, t), nil
		case <-time.After(min(delay, time.Until(deadline))):
		}
		delay = min(delay*2, 2*time.Second)
		var ti hub.TaskInfo
		if err := hub.Admin(ctx, s.Socket, "/axpace/api/tasks/"+string(t.ID), &ti); err != nil {
			return TaskOut{}, hubErr(err)
		}
		t = ti.Task
	}
	return describe(agent, t), nil
}

func settled(t *a2a.Task) bool {
	return t.Status.State.Terminal() || t.Status.State == a2a.TaskStateInputRequired || t.Status.State == a2a.TaskStateAuthRequired
}

func describe(agent string, t *a2a.Task) TaskOut {
	out := TaskOut{TaskID: string(t.ID), Agent: agent, ContextID: t.ContextID, State: stateName(t.Status.State)}
	out.Result = artifactText(t)
	switch {
	case t.Status.State == a2a.TaskStateInputRequired:
		out.Question = executor.TextOf(t.Status.Message)
		out.Note = "The agent is waiting for an answer. Answer with reply, or ask the user if you are not sure."
	case t.Status.State == a2a.TaskStateCompleted:
		if out.Result == "" {
			out.Result = executor.TextOf(t.Status.Message)
		}
		out.Note = "Pass context_id to send_message to continue this conversation."
	case t.Status.State.Terminal():
		out.Note = executor.TextOf(t.Status.Message)
	default:
		out.Note = "Still running. Check later with get_task."
	}
	return out
}

func artifactText(t *a2a.Task) string {
	s := ""
	for _, art := range t.Artifacts {
		for _, p := range art.Parts {
			if tx, ok := p.Content.(a2a.Text); ok {
				s += string(tx)
			}
		}
	}
	return s
}

func stateName(s a2a.TaskState) string {
	switch s {
	case a2a.TaskStateSubmitted:
		return "submitted"
	case a2a.TaskStateWorking:
		return "working"
	case a2a.TaskStateInputRequired:
		return "input-required"
	case a2a.TaskStateAuthRequired:
		return "auth-required"
	case a2a.TaskStateCompleted:
		return "completed"
	case a2a.TaskStateFailed:
		return "failed"
	case a2a.TaskStateCanceled:
		return "canceled"
	case a2a.TaskStateRejected:
		return "rejected"
	}
	return string(s)
}

// hubErr explains a failure to reach the hub; other errors pass through.
func hubErr(err error) error {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return fmt.Errorf("Axpace 허브에 연결할 수 없습니다 (is `axpace serve` running?): %w", err)
	}
	return err
}
