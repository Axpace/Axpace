// Package mcpserver is the Axpace MCP server (`axpace mcp --as <space>`). Its tools let an agent
// running inside a space hand work to other spaces and pull/complete incoming work from a mailbox.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

// Version is reported to MCP clients.
const Version = "0.4.0"

// DefaultWait is how long send_message and reply wait for a result before returning the task to check later.
const DefaultWait = 10 * time.Minute

// Server holds which space the tools act for.
type Server struct {
	// Socket is the hub's socket.
	Socket string
	// Space is the space using the tools. Every call is made in its name.
	Space string
	// Context is the agent session's conversation, which links its calls to the task it works on.
	Context string
}

// New returns the MCP server with Axpace's tools.
func New(s *Server) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "axpace", Version: Version}, &mcp.ServerOptions{
		Instructions: "Axpace connects agents running inside your Spaces (dedicated working folders for Claude Code, Codex, or mailbox workers) " +
			"and with Spaces other people published (for example an art expert's space). To hand out work: use list_spaces and send_message for the user's own spaces, " +
			"or find_spaces and propose_recipients for other people's spaces (the user confirms before anything is sent), then get_task and reply. " +
			"For mailbox-runner spaces: use list_work or watch_work (with claim=true) to receive incoming tasks, process them in the space folder, " +
			"and call complete_work, ask_question, or fail_work.",
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_spaces",
		Description: "List the user's other spaces you can send work to, with each space's runner, folder, and purpose.",
	}, s.listSpaces)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "find_spaces",
		Description: "Find spaces that could do a task: the user's own spaces and spaces other people published (named peer/space), " +
			"from the user's catalog and from the central directory (people the user has no link with yet). " +
			"Returns their cards (description, skills, tags, input and output types, the user's earlier ratings). There is no score: " +
			"read the cards and decide yourself which fit best, then use propose_recipients for other people's spaces.",
	}, s.findSpaces)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "propose_recipients",
		Description: "Ask the user to send a request to another person's space. List the candidates from find_spaces in your order " +
			"of preference with a short reason each. The user sees the candidates, the full text and the files, picks one (or none) " +
			"and confirms; only then is it sent. This waits for the user's choice and then for the result, like send_message. " +
			"Never put secrets or private code in text or files unless the task needs it: it goes to another person.",
	}, s.proposeRecipients)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "send_message",
		Description: "Send a task or question to another of the user's spaces (starting or resuming an agent session there) and wait for its answer. " +
			"Pass context_id from an earlier result to continue the same conversation in that space. " +
			"If the agent is still working when the wait ends, you get the task_id to check with get_task.",
	}, s.sendMessage)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_task",
		Description: "Get the state and result of a task you sent (or of a proposal still waiting for the user's choice). " +
			"Optionally wait up to wait_seconds for it to finish.",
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
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_work",
		Description: "List incoming tasks waiting in or claimed from your own mailbox.",
	}, s.listWork)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "watch_work",
		Description: "Wait for a new incoming task in your mailbox (up to wait_seconds, default 60). " +
			"Set claim=true to immediately mark the received task as working.",
	}, s.watchWork)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "claim_work",
		Description: "Claim a pending task from your mailbox and mark it as working.",
	}, s.claimWork)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "complete_work",
		Description: "Finish a task from your mailbox and return the result text (and optional file paths) to the sender. " +
			"For external requests (remote=true), keep work inside workDir and return files via outDir or files.",
	}, s.completeWork)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ask_question",
		Description: "Ask the sender a clarifying question for a task in your mailbox (transitions to input-required).",
	}, s.askQuestion)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "fail_work",
		Description: "Report that a task from your mailbox could not be completed, with a reason.",
	}, s.failWork)
	return srv
}

// Run serves the tools over stdio until the client disconnects.
func Run(ctx context.Context, s *Server) error {
	return New(s).Run(ctx, &mcp.StdioTransport{})
}

// --- tool inputs and outputs ---

type listSpacesIn struct{}

// SpaceOut describes one space.
type SpaceOut struct {
	Name        string `json:"name"`
	Runner      string `json:"runner"`
	Cwd         string `json:"cwd,omitempty"`
	Description string `json:"description"`
}

type listSpacesOut struct {
	Spaces []SpaceOut `json:"spaces"`
}

type findIn struct {
	Query  string `json:"query" jsonschema:"what you need done, e.g. 2D character concept art"`
	Output string `json:"output,omitempty" jsonschema:"MIME type the result must have, e.g. image/png"`
}

type findOut struct {
	Candidates []hub.Candidate `json:"candidates"`
	Note       string          `json:"note"`
}

type candidateIn struct {
	Agent  string `json:"agent" jsonschema:"peer/space from find_spaces"`
	Reason string `json:"reason" jsonschema:"why this space fits, shown to the user"`
}

type proposeIn struct {
	Candidates  []candidateIn `json:"candidates" jsonschema:"other people's agents, best first"`
	Text        string        `json:"text" jsonschema:"the request; include everything the agent needs, it does not see your conversation"`
	Files       []string      `json:"files,omitempty" jsonschema:"paths of files to attach (20 MB in total)"`
	ContextID   string        `json:"context_id,omitempty" jsonschema:"continue an earlier conversation with the same agent"`
	WaitSeconds *int          `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the user's choice and the result (default 600)"`
}

type sendIn struct {
	To          string `json:"to" jsonschema:"name of the space, from list_spaces (or peer/space from find_spaces: the user confirms first)"`
	Text        string `json:"text" jsonschema:"the request; include everything the agent in that space needs, it does not see your conversation"`
	ContextID   string `json:"context_id,omitempty" jsonschema:"continue an earlier conversation in the same space"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result (default 600, 0 returns right away)"`
}

type taskIn struct {
	TaskID      string `json:"task_id"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"wait up to this long for the task to finish or ask something (default 0)"`
}

type replyIn struct {
	TaskID      string `json:"task_id"`
	Text        string `json:"text" jsonschema:"your answer"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result (default 600)"`
}

type cancelIn struct {
	TaskID string `json:"task_id"`
}

type listWorkIn struct {
	Status string `json:"status,omitempty" jsonschema:"filter by status: pending, claimed, or all (default all)"`
}

type listWorkOut struct {
	Items []executor.WorkItem `json:"items"`
}

type watchWorkIn struct {
	WaitSeconds *int `json:"wait_seconds,omitempty" jsonschema:"how long to wait for a pending task (default 60)"`
	Claim       bool `json:"claim,omitempty" jsonschema:"immediately claim the task when one arrives"`
}

type watchWorkOut struct {
	Item *executor.WorkItem `json:"item,omitempty"`
	Note string             `json:"note,omitempty"`
}

type claimWorkIn struct {
	TaskID string `json:"task_id"`
}

type completeWorkIn struct {
	TaskID string   `json:"task_id"`
	Text   string   `json:"text" jsonschema:"the result text to return to the sender"`
	Files  []string `json:"files,omitempty" jsonschema:"optional file paths to attach to the result"`
}

type askQuestionIn struct {
	TaskID   string `json:"task_id"`
	Question string `json:"question" jsonschema:"the clarifying question for the sender"`
}

type failWorkIn struct {
	TaskID string `json:"task_id"`
	Reason string `json:"reason" jsonschema:"why the task failed"`
}

type workStatusOut struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

// TaskOut is what the tools report about a task.
type TaskOut struct {
	// ProposalID is set while the user hasn't chosen a recipient yet; pass it to get_task to keep waiting.
	ProposalID string `json:"proposal_id,omitempty"`
	TaskID     string `json:"task_id"`
	Space      string `json:"space"`
	ContextID  string `json:"context_id"`
	// State is submitted, working, input-required, completed, failed, canceled or rejected.
	State string `json:"state"`
	// Result is the agent's answer so far.
	Result string `json:"result,omitempty"`
	// Question is what the agent asks when State is input-required; answer it with reply.
	Question string `json:"question,omitempty"`
	// Files are paths of files the agent returned.
	Files []string `json:"files,omitempty"`
	// Note explains what to do next, if anything.
	Note string `json:"note,omitempty"`
}

// --- handlers ---

func (s *Server) listSpaces(ctx context.Context, _ *mcp.CallToolRequest, _ listSpacesIn) (*mcp.CallToolResult, listSpacesOut, error) {
	var all []hub.SpaceInfo
	if err := hub.Admin(ctx, s.Socket, "/axpace/api/spaces", &all); err != nil {
		return nil, listSpacesOut{}, hubErr(err)
	}
	out := listSpacesOut{Spaces: []SpaceOut{}}
	for _, sp := range all {
		if sp.Name == s.Space {
			continue
		}
		out.Spaces = append(out.Spaces, SpaceOut{Name: sp.Name, Runner: sp.Runner, Cwd: sp.Cwd, Description: sp.Description})
	}
	return nil, out, nil
}

func (s *Server) sendMessage(ctx context.Context, _ *mcp.CallToolRequest, in sendIn) (*mcp.CallToolResult, TaskOut, error) {
	if in.To == "" || in.Text == "" {
		return nil, TaskOut{}, errors.New("to와 text가 필요합니다 (to and text are required)")
	}
	if in.To == s.Space {
		return nil, TaskOut{}, errors.New("자기 자신 스페이스에는 보낼 수 없습니다 (you cannot send to your own space)")
	}
	if hub.IsPeerRef(in.To) {
		out, err := s.propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: in.To}}, Text: in.Text, ContextID: in.ContextID}, waitFor(in.WaitSeconds))
		return nil, out, err
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(in.Text))
	msg.ContextID = in.ContextID
	t, err := s.send(ctx, in.To, msg)
	if err != nil {
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, in.To, t, waitFor(in.WaitSeconds))
	return nil, out, err
}

func (s *Server) findSpaces(ctx context.Context, _ *mcp.CallToolRequest, in findIn) (*mcp.CallToolResult, findOut, error) {
	q := url.Values{"q": {in.Query}, "output": {in.Output}, "exclude": {s.Space}}
	var res hub.FindResult
	if err := hub.Admin(ctx, s.Socket, "/axpace/api/find?"+q.Encode(), &res); err != nil {
		return nil, findOut{}, hubErr(err)
	}
	c := res.Candidates
	note := "Decide which candidates fit best. For the user's own spaces (mine) use send_message; for other people's spaces " +
		"(peer/space, source catalog or directory) call propose_recipients with your choices in order and a reason each. " +
		"Spaces from the directory belong to people the user hasn't connected with yet; the user still confirms before sending."
	if len(c) == 0 {
		note = "No candidates. The user can set a directory with `axpace directory use <url>` or add other people's spaces with `axpace peer add <link>`."
	}
	if res.DirectoryError != "" {
		note += " (The directory could not be searched: " + res.DirectoryError + ")"
	}
	return nil, findOut{Candidates: c, Note: note}, nil
}

func (s *Server) proposeRecipients(ctx context.Context, _ *mcp.CallToolRequest, in proposeIn) (*mcp.CallToolResult, TaskOut, error) {
	req := hub.ProposeRequest{Text: in.Text, ContextID: in.ContextID}
	for _, c := range in.Candidates {
		req.Candidates = append(req.Candidates, store.Candidate{Agent: c.Agent, Reason: c.Reason})
	}
	for _, f := range in.Files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, TaskOut{}, err
		}
		req.Files = append(req.Files, abs)
	}
	out, err := s.propose(ctx, req, waitFor(in.WaitSeconds))
	return nil, out, err
}

// propose asks the user to confirm a request to another person's space, then follows it.
func (s *Server) propose(ctx context.Context, req hub.ProposeRequest, d time.Duration) (TaskOut, error) {
	req.From, req.FromContext = s.Space, s.Context
	var p store.Proposal
	if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/proposals", req, &p); err != nil {
		return TaskOut{}, hubErr(err)
	}
	return s.waitProposal(ctx, &p, d)
}

// waitProposal waits for the user's choice and then for the task, within d in total.
func (s *Server) waitProposal(ctx context.Context, p *store.Proposal, d time.Duration) (TaskOut, error) {
	deadline := time.Now().Add(d)
	delay := 500 * time.Millisecond
	for p.Status == store.ProposalPending && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return pendingOut(p), nil
		case <-time.After(min(delay, time.Until(deadline))):
		}
		delay = min(delay*2, 3*time.Second)
		if err := hub.Admin(ctx, s.Socket, "/axpace/api/proposals/"+p.ID, p); err != nil {
			return TaskOut{}, hubErr(err)
		}
	}
	switch p.Status {
	case store.ProposalPending:
		return pendingOut(p), nil
	case store.ProposalCanceled:
		return TaskOut{ProposalID: p.ID, State: "canceled", Note: "The user decided not to send this request."}, nil
	case store.ProposalFailed:
		return TaskOut{ProposalID: p.ID, State: "failed", Note: p.Error}, nil
	}
	if p.TaskID == "" {
		return TaskOut{ProposalID: p.ID, State: "submitted", Note: "Being sent. Check again with get_task."}, nil
	}
	ti, err := s.task(ctx, p.TaskID)
	if err != nil {
		return TaskOut{}, err
	}
	out, err := s.wait(ctx, ti.Space, ti.Task, max(time.Until(deadline), 0))
	out.ProposalID = p.ID
	return out, err
}

func pendingOut(p *store.Proposal) TaskOut {
	return TaskOut{ProposalID: p.ID, State: "awaiting-user",
		Note: "Waiting for the user to choose a recipient and confirm (`axpace inbox`, then `axpace choose " + p.ID + " <number>`). " +
			"Tell the user, and check later with get_task(" + p.ID + ")."}
}

func (s *Server) getTask(ctx context.Context, _ *mcp.CallToolRequest, in taskIn) (*mcp.CallToolResult, TaskOut, error) {
	ti, err := s.task(ctx, in.TaskID)
	if err != nil {
		var p store.Proposal
		if perr := hub.Admin(ctx, s.Socket, "/axpace/api/proposals/"+in.TaskID, &p); perr == nil {
			out, err := s.waitProposal(ctx, &p, time.Duration(max(in.WaitSeconds, 0))*time.Second)
			return nil, out, err
		}
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, ti.Space, ti.Task, time.Duration(max(in.WaitSeconds, 0))*time.Second)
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
	if hub.IsPeerRef(ti.Space) {
		// The answer goes to another person: the user confirms it like the request itself.
		out, err := s.propose(ctx, hub.ProposeRequest{ReplyTo: in.TaskID, Text: in.Text}, waitFor(in.WaitSeconds))
		return nil, out, err
	}
	msg := a2a.NewMessageForTask(a2a.MessageRoleUser, ti.Task, a2a.NewTextPart(in.Text))
	t, err := s.send(ctx, ti.Space, msg)
	if err != nil {
		return nil, TaskOut{}, err
	}
	out, err := s.wait(ctx, ti.Space, t, waitFor(in.WaitSeconds))
	return nil, out, err
}

func (s *Server) cancelTask(ctx context.Context, _ *mcp.CallToolRequest, in cancelIn) (*mcp.CallToolResult, TaskOut, error) {
	ti, err := s.task(ctx, in.TaskID)
	if err != nil {
		return nil, TaskOut{}, err
	}
	c, err := s.client(ctx, ti.Space)
	if err != nil {
		return nil, TaskOut{}, err
	}
	defer c.Destroy()
	t, err := c.CancelTask(ctx, &a2a.CancelTaskRequest{ID: ti.Task.ID})
	if err != nil {
		return nil, TaskOut{}, err
	}
	return nil, describe(ti.Space, t), nil
}

func (s *Server) listWork(ctx context.Context, _ *mcp.CallToolRequest, in listWorkIn) (*mcp.CallToolResult, listWorkOut, error) {
	q := url.Values{"space": {s.Space}}
	if in.Status != "" {
		q.Set("status", in.Status)
	}
	var items []executor.WorkItem
	if err := hub.Admin(ctx, s.Socket, "/axpace/api/work?"+q.Encode(), &items); err != nil {
		return nil, listWorkOut{}, hubErr(err)
	}
	if items == nil {
		items = []executor.WorkItem{}
	}
	return nil, listWorkOut{Items: items}, nil
}

func (s *Server) watchWork(ctx context.Context, _ *mcp.CallToolRequest, in watchWorkIn) (*mcp.CallToolResult, watchWorkOut, error) {
	wait := 60 * time.Second
	if in.WaitSeconds != nil {
		wait = time.Duration(max(*in.WaitSeconds, 0)) * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		sec := 25
		rem := time.Until(deadline)
		if wait == 0 {
			sec = 0
		} else if rem <= 0 {
			return nil, watchWorkOut{Note: "No pending work arrived within the wait window."}, nil
		} else if int(rem.Seconds()) < sec {
			sec = max(int(rem.Seconds()), 1)
		}
		q := url.Values{
			"space":  {s.Space},
			"status": {executor.WorkPending},
			"wait":   {strconv.Itoa(sec)},
		}
		var items []executor.WorkItem
		if err := hub.Admin(ctx, s.Socket, "/axpace/api/work?"+q.Encode(), &items); err != nil {
			return nil, watchWorkOut{}, hubErr(err)
		}
		if len(items) > 0 {
			item := items[0]
			if in.Claim {
				var claimed executor.WorkItem
				if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/work/"+url.PathEscape(item.TaskID)+"/claim", nil, &claimed); err != nil {
					return nil, watchWorkOut{}, hubErr(err)
				}
				item = claimed
			}
			return nil, watchWorkOut{Item: &item}, nil
		}
		if wait == 0 || ctx.Err() != nil {
			return nil, watchWorkOut{Note: "No pending work right now."}, nil
		}
	}
}

func (s *Server) claimWork(ctx context.Context, _ *mcp.CallToolRequest, in claimWorkIn) (*mcp.CallToolResult, executor.WorkItem, error) {
	if in.TaskID == "" {
		return nil, executor.WorkItem{}, errors.New("task_id가 필요합니다 (task_id is required)")
	}
	var item executor.WorkItem
	if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/work/"+url.PathEscape(in.TaskID)+"/claim", nil, &item); err != nil {
		return nil, executor.WorkItem{}, hubErr(err)
	}
	return nil, item, nil
}

func (s *Server) completeWork(ctx context.Context, _ *mcp.CallToolRequest, in completeWorkIn) (*mcp.CallToolResult, workStatusOut, error) {
	if in.TaskID == "" {
		return nil, workStatusOut{}, errors.New("task_id가 필요합니다 (task_id is required)")
	}
	absFiles := make([]string, 0, len(in.Files))
	for _, f := range in.Files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, workStatusOut{}, err
		}
		absFiles = append(absFiles, abs)
	}
	req := hub.WorkDoneRequest{Text: in.Text, Files: absFiles}
	if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/work/"+url.PathEscape(in.TaskID)+"/done", req, nil); err != nil {
		return nil, workStatusOut{}, hubErr(err)
	}
	return nil, workStatusOut{TaskID: in.TaskID, State: "completed"}, nil
}

func (s *Server) askQuestion(ctx context.Context, _ *mcp.CallToolRequest, in askQuestionIn) (*mcp.CallToolResult, workStatusOut, error) {
	if in.TaskID == "" || in.Question == "" {
		return nil, workStatusOut{}, errors.New("task_id와 question이 필요합니다 (task_id and question are required)")
	}
	body := map[string]string{"question": in.Question}
	if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/work/"+url.PathEscape(in.TaskID)+"/ask", body, nil); err != nil {
		return nil, workStatusOut{}, hubErr(err)
	}
	return nil, workStatusOut{TaskID: in.TaskID, State: "input-required"}, nil
}

func (s *Server) failWork(ctx context.Context, _ *mcp.CallToolRequest, in failWorkIn) (*mcp.CallToolResult, workStatusOut, error) {
	if in.TaskID == "" {
		return nil, workStatusOut{}, errors.New("task_id가 필요합니다 (task_id is required)")
	}
	body := map[string]string{"error": in.Reason}
	if err := hub.AdminDo(ctx, s.Socket, http.MethodPost, "/axpace/api/work/"+url.PathEscape(in.TaskID)+"/fail", body, nil); err != nil {
		return nil, workStatusOut{}, hubErr(err)
	}
	return nil, workStatusOut{TaskID: in.TaskID, State: "failed"}, nil
}

// --- helpers ---

func waitFor(sec *int) time.Duration {
	if sec == nil {
		return DefaultWait
	}
	return time.Duration(max(*sec, 0)) * time.Second
}

func (s *Server) client(ctx context.Context, to string) (interface {
	SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error)
	CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error)
	Destroy() error
}, error) {
	return hub.NewClient(ctx, s.Socket, to, hub.Identity{Space: s.Space, Context: s.Context})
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

func describe(space string, t *a2a.Task) TaskOut {
	out := TaskOut{TaskID: string(t.ID), Space: space, ContextID: t.ContextID, State: stateName(t.Status.State)}
	out.Result = artifactText(t)
	out.Files = artifactFiles(t)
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

// artifactFiles lists local paths of files in a task's artifacts (files from other people's agents are saved locally).
func artifactFiles(t *a2a.Task) []string {
	var out []string
	for _, art := range t.Artifacts {
		for _, p := range art.Parts {
			if u, ok := p.Content.(a2a.URL); ok {
				if pu, err := url.Parse(string(u)); err == nil && pu.Scheme == "file" {
					out = append(out, pu.Path)
				}
			}
		}
	}
	return out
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
