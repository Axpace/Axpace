package executor

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/store"
)

// Metadata keys for requests between hubs.
const (
	// MetaProposal names the confirmed proposal that lets a request go to another person's agent.
	MetaProposal = "axpace/proposal"
	// MetaCredits is the most the requester will pay, in credits (always 0 for now, design §8).
	MetaCredits = "axpace/credits/maxSpend"
	// MetaFromAgent is the requesting agent on the other hub (informational).
	MetaFromAgent = "axpace/fromAgent"
)

// RemoteClient is the part of an A2A client the proxy uses.
type RemoteClient interface {
	SendMessage(ctx context.Context, req *a2a.SendMessageRequest) (a2a.SendMessageResult, error)
	GetTask(ctx context.Context, req *a2a.GetTaskRequest) (*a2a.Task, error)
	CancelTask(ctx context.Context, req *a2a.CancelTaskRequest) (*a2a.Task, error)
	Destroy() error
}

// Links stores which task on the other hub a local task stands for.
type Links interface {
	PutLink(ctx context.Context, l store.RemoteLink) error
	Link(ctx context.Context, localTask string) (store.RemoteLink, bool, error)
	RemoteContext(ctx context.Context, peerAgent, localContext string) (string, error)
}

// Proxy stands in for another person's agent on this hub: like a forwarding desk, it passes each
// request to the other hub, keeps checking on it and copies the answer, questions and files back
// into a local task. Requests only reach it after the user confirmed them (the hub checks that).
type Proxy struct {
	// Ref is the agent's name in the catalog, peer/agent.
	Ref string
	// Dial connects to the other hub's agent, signing every request with the hub key.
	Dial  func(ctx context.Context, sub string) (RemoteClient, error)
	Links Links
	// FilesDir receives the files the agent returns: FilesDir/<local task>/<name>.
	FilesDir string
	// PollMin and PollMax bound how often the remote task is checked (default 1s and 15s).
	PollMin, PollMax time.Duration
	Logger           *slog.Logger
}

var _ a2asrv.AgentExecutor = (*Proxy)(nil)

// Execute implements a2asrv.AgentExecutor.
func (p *Proxy) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		fail := func(err error) {
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(err.Error()))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
		}
		sub, _ := ec.Message.Metadata[MetaFrom].(string)
		c, err := p.Dial(ctx, strings.TrimPrefix(sub, "agent:"))
		if err != nil {
			fail(fmt.Errorf("%s에 연결할 수 없습니다: %w", p.Ref, err))
			return
		}
		defer c.Destroy()

		link, linked, err := p.Links.Link(ctx, string(ec.TaskID))
		if err != nil {
			fail(err)
			return
		}
		out := &a2a.Message{
			ID:    a2a.NewMessageID(),
			Role:  a2a.MessageRoleUser,
			Parts: ec.Message.Parts,
			Metadata: map[string]any{
				MetaCredits: 0,
				MetaHops:    Hops(ec.Message),
			},
		}
		if linked {
			out.TaskID, out.ContextID = a2a.TaskID(link.RemoteTask), link.RemoteContext
		} else if rc, err := p.Links.RemoteContext(ctx, p.Ref, ec.ContextID); err != nil {
			fail(err)
			return
		} else {
			out.ContextID = rc
		}
		res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: out, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if err != nil {
			fail(fmt.Errorf("%s에게 보내기 실패: %w", p.Ref, err))
			return
		}
		var remote *a2a.Task
		switch v := res.(type) {
		case *a2a.Message:
			// Answered right away without a task.
			parts := p.localParts(ec, v.Parts)
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, parts...)
			art := a2a.NewArtifactEvent(ec, parts...)
			art.LastChunk = true
			if yield(art, nil) {
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, msg), nil)
			}
			return
		case *a2a.Task:
			remote = v
		default:
			fail(fmt.Errorf("예상하지 못한 응답 %T", res))
			return
		}
		if err := p.Links.PutLink(ctx, store.RemoteLink{LocalTask: string(ec.TaskID), LocalContext: ec.ContextID,
			PeerAgent: p.Ref, RemoteTask: string(remote.ID), RemoteContext: remote.ContextID}); err != nil {
			fail(err)
			return
		}
		p.follow(ctx, ec, c, remote, yield)
	}
}

// follow mirrors the remote task into the local one until it ends or asks a question.
func (p *Proxy) follow(ctx context.Context, ec *a2asrv.ExecutorContext, c RemoteClient, remote *a2a.Task, yield func(a2a.Event, error) bool) {
	pollMin, pollMax := p.PollMin, p.PollMax
	if pollMin <= 0 {
		pollMin = time.Second
	}
	if pollMax <= 0 {
		pollMax = 15 * time.Second
	}
	seen := map[a2a.ArtifactID]bool{}
	if ec.StoredTask != nil {
		for _, a := range ec.StoredTask.Artifacts {
			if a.Metadata != nil {
				if id, ok := a.Metadata["axpace/remoteArtifact"].(string); ok {
					seen[a2a.ArtifactID(id)] = true
				}
			}
		}
	}
	lastState, lastNote := a2a.TaskStateUnspecified, ""
	delay := pollMin
	failures := 0
	for {
		for _, art := range remote.Artifacts {
			if seen[art.ID] {
				continue
			}
			seen[art.ID] = true
			ev := a2a.NewArtifactEvent(ec, p.localParts(ec, art.Parts)...)
			ev.Artifact.Name, ev.Artifact.Description = art.Name, art.Description
			ev.Artifact.Metadata = map[string]any{"axpace/remoteArtifact": string(art.ID)}
			ev.LastChunk = true
			if !yield(ev, nil) {
				return
			}
		}
		st := remote.Status.State
		note := ""
		if remote.Status.Message != nil {
			note = TextOf(remote.Status.Message)
		}
		switch {
		case st.Terminal() || st == a2a.TaskStateInputRequired || st == a2a.TaskStateAuthRequired:
			if st == a2a.TaskStateAuthRequired {
				st = a2a.TaskStateFailed
				note = "상대 에이전트가 추가 인증을 요구합니다: " + note
			}
			var msg *a2a.Message
			if remote.Status.Message != nil {
				msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, p.localParts(ec, remote.Status.Message.Parts)...)
			} else if st == a2a.TaskStateRejected && note == "" {
				msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("상대가 요청을 거절했습니다"))
			}
			yield(a2a.NewStatusUpdateEvent(ec, st, msg), nil)
			return
		case st != lastState || note != lastNote:
			// submitted on the other side means "waiting for the provider's approval": still working for us.
			if note == "" && st == a2a.TaskStateSubmitted {
				note = "상대 허브가 요청을 받았습니다"
			}
			var msg *a2a.Message
			if note != "" {
				msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(note))
			}
			if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, msg), nil) {
				return
			}
			lastState, lastNote = remote.Status.State, note
			delay = pollMin
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, pollMax)
		t, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: remote.ID})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failures++
			p.log().Warn("상대 작업 확인 실패", "agent", p.Ref, "task", remote.ID, "err", err)
			if failures >= 20 || errors.Is(err, a2a.ErrTaskNotFound) {
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("상대 허브에서 작업을 확인할 수 없습니다: "+err.Error()))
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
				return
			}
			delay = pollMax
			continue
		}
		failures = 0
		remote = t
	}
}

// localParts keeps text and data as they are and saves files to disk, replacing them with
// file:// links, so the local database stays small and agents get a path they can open.
func (p *Proxy) localParts(ec *a2asrv.ExecutorContext, parts []*a2a.Part) []*a2a.Part {
	out := make([]*a2a.Part, 0, len(parts))
	for i, part := range parts {
		raw, ok := part.Content.(a2a.Raw)
		if !ok || p.FilesDir == "" {
			out = append(out, part)
			continue
		}
		path, err := p.save(string(ec.TaskID), i, part, raw)
		if err != nil {
			p.log().Warn("받은 파일 저장 실패", "task", ec.TaskID, "err", err)
			out = append(out, part)
			continue
		}
		np := a2a.NewFileURLPart(a2a.URL((&url.URL{Scheme: "file", Path: path}).String()), part.MediaType)
		np.Filename = filepath.Base(path)
		out = append(out, np)
	}
	return out
}

func (p *Proxy) save(taskID string, i int, part *a2a.Part, raw []byte) (string, error) {
	dir := filepath.Join(p.FilesDir, SafeName(taskID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Base(filepath.Clean("/" + part.Filename))
	if name == "/" || name == "." || name == "" {
		name = fmt.Sprintf("file-%d", i+1)
		if exts, _ := mime.ExtensionsByType(part.MediaType); len(exts) > 0 {
			name += exts[0]
		}
	}
	path := filepath.Join(dir, name)
	for n := 2; ; n++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		ext := filepath.Ext(name)
		path = filepath.Join(dir, fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), n, ext))
	}
	return path, os.WriteFile(path, raw, 0o600)
}

// Resume polls an unfinished remote task recovered after a hub restart and persists updates
// via persist until the remote task reaches a terminal or input-required state (or ctx ends).
func (p *Proxy) Resume(ctx context.Context, localTask *a2a.Task, link store.RemoteLink, persist func(context.Context, a2a.TaskState, string, []*a2a.Artifact) error) {
	if localTask == nil || link.RemoteTask == "" {
		return
	}
	sub := ""
	if len(localTask.History) > 0 {
		sub = metaString(localTask.History[0], MetaFrom)
	}
	c, err := p.Dial(ctx, strings.TrimPrefix(sub, "agent:"))
	if err != nil {
		p.log().Warn("복구된 상대 작업 연결 실패", "agent", p.Ref, "task", localTask.ID, "err", err)
		return
	}
	defer c.Destroy()

	ec := &a2asrv.ExecutorContext{TaskID: localTask.ID, ContextID: localTask.ContextID, StoredTask: localTask}
	pollMin, pollMax := p.PollMin, p.PollMax
	if pollMin <= 0 {
		pollMin = time.Second
	}
	if pollMax <= 0 {
		pollMax = 15 * time.Second
	}
	seen := map[a2a.ArtifactID]bool{}
	for _, a := range localTask.Artifacts {
		if a.Metadata != nil {
			if id, ok := a.Metadata["axpace/remoteArtifact"].(string); ok {
				seen[a2a.ArtifactID(id)] = true
			}
		}
	}
	lastState, lastNote := localTask.Status.State, ""
	delay := pollMin
	failures := 0
	for {
		remote, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(link.RemoteTask)})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failures++
			p.log().Warn("복구된 상대 작업 확인 실패", "agent", p.Ref, "task", link.RemoteTask, "err", err)
			if failures >= 20 || errors.Is(err, a2a.ErrTaskNotFound) {
				_ = persist(context.WithoutCancel(ctx), a2a.TaskStateFailed, "상대 허브에서 작업을 확인할 수 없습니다: "+err.Error(), nil)
				return
			}
			delay = pollMax
		} else {
			failures = 0
			var newArts []*a2a.Artifact
			for _, art := range remote.Artifacts {
				if seen[art.ID] {
					continue
				}
				seen[art.ID] = true
				newArts = append(newArts, &a2a.Artifact{
					ID:          a2a.NewArtifactID(),
					Name:        art.Name,
					Description: art.Description,
					Parts:       p.localParts(ec, art.Parts),
					Metadata:    map[string]any{"axpace/remoteArtifact": string(art.ID)},
				})
			}
			st := remote.Status.State
			note := ""
			if remote.Status.Message != nil {
				note = TextOf(remote.Status.Message)
			}
			switch {
			case st.Terminal() || st == a2a.TaskStateInputRequired || st == a2a.TaskStateAuthRequired:
				if st == a2a.TaskStateAuthRequired {
					st = a2a.TaskStateFailed
					note = "상대 에이전트가 추가 인증을 요구합니다: " + note
				} else if st == a2a.TaskStateRejected && note == "" {
					note = "상대가 요청을 거절했습니다"
				}
				_ = persist(ctx, st, note, newArts)
				return
			case len(newArts) > 0 || st != lastState || note != lastNote:
				if note == "" && st == a2a.TaskStateSubmitted {
					note = "상대 허브가 요청을 받았습니다"
				}
				_ = persist(ctx, a2a.TaskStateWorking, note, newArts)
				lastState, lastNote = st, note
				delay = pollMin
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, pollMax)
	}
}

// Cancel implements a2asrv.AgentExecutor: it cancels the task on the other hub too.
func (p *Proxy) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if link, ok, err := p.Links.Link(ctx, string(ec.TaskID)); err == nil && ok {
			if c, err := p.Dial(ctx, ""); err == nil {
				if _, err := c.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(link.RemoteTask)}); err != nil {
					p.log().Warn("상대 작업 취소 실패", "agent", p.Ref, "err", err)
				}
				c.Destroy()
			}
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

func (p *Proxy) log() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}
