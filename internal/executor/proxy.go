package executor

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"math"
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
	// MetaHoldID carries an optional escrow hold ID reserved on the central ledger.
	MetaHoldID = "axpace/credits/holdId"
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

// Links stores which task on the other hub/server a local task stands for.
type Links interface {
	PutLink(ctx context.Context, l store.RemoteLink) error
	Link(ctx context.Context, localTask string) (store.RemoteLink, bool, error)
	RemoteContext(ctx context.Context, peerAgent, localContext string) (string, error)
}

// PushSubscription is a live webhook listener for one local task.
type PushSubscription struct {
	Config *a2a.PushConfig
	Token  string
	Events <-chan a2a.Event
	Close  func()
}

// PushReceiver registers per-task push webhook callbacks on the hub's public entrance.
type PushReceiver interface {
	// Subscribe returns a push subscription for localTask (reusing existingToken if non-empty),
	// or (nil, nil) if this hub has no public URL for receiving push webhooks.
	Subscribe(localTask a2a.TaskID, existingToken string) (*PushSubscription, error)
}

// Proxy stands in for a remote A2A agent on this hub — either another person's peer agent
// (peer/space, gated by user confirmation) or the user's own remote-a2a space (authenticated
// via `axpace space login`). It forwards requests, listens for push webhooks (when available)
// with polling fallback, and copies results, questions, and files back into a local task.
type Proxy struct {
	// Ref is the target's name: peer/space (peer) or space (remote-a2a).
	Ref string
	// PersonalSpace is true for the user's own remote-a2a space (false for another person's peer).
	PersonalSpace bool
	// Dial connects to the remote A2A agent.
	Dial  func(ctx context.Context, sub string) (RemoteClient, error)
	Links Links
	// CanPush optionally reports whether the remote card advertises PushNotifications.
	// Nil means attempt push whenever Push is non-nil.
	CanPush func() bool
	// Push registers webhook callbacks when this hub has a public URL.
	Push PushReceiver
	// FilesDir receives the files the agent returns: FilesDir/<local task>/<name>.
	FilesDir string
	// PollMin and PollMax bound how often the remote task is checked (default 1s and 15s).
	PollMin, PollMax time.Duration
	// OnComplete is invoked when a remote task transitions to completed (e.g. to co-sign credit receipts).
	OnComplete func(ctx context.Context, localTaskID a2a.TaskID, remote *a2a.Task)
	// OnTerminal is invoked when sending fails or a remote task ends in failed/rejected/canceled
	// (e.g. to release an unacknowledged or lingering escrow hold).
	OnTerminal func(ctx context.Context, localTaskID a2a.TaskID, holdID string, state a2a.TaskState, reason string)
	Logger     *slog.Logger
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
		var initialHoldID string
		if !p.PersonalSpace && ec.StoredTask == nil && ec.Message != nil && ec.Message.Metadata != nil {
			if hid, ok := ec.Message.Metadata[MetaHoldID].(string); ok {
				initialHoldID = strings.TrimSpace(hid)
			}
		}
		linked := false
		fail := func(err error) {
			if !linked && initialHoldID != "" && p.OnTerminal != nil {
				p.OnTerminal(context.WithoutCancel(ctx), ec.TaskID, initialHoldID, a2a.TaskStateFailed, err.Error())
			}
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(err.Error()))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
		}
		subName, _ := ec.Message.Metadata[MetaFrom].(string)
		subName = strings.TrimPrefix(strings.TrimPrefix(subName, "space:"), "agent:")
		c, err := p.Dial(ctx, subName)
		if err != nil {
			fail(fmt.Errorf("%s에 연결할 수 없습니다: %w", p.Ref, err))
			return
		}
		defer c.Destroy()

		link, isLinked, err := p.Links.Link(ctx, string(ec.TaskID))
		if err != nil {
			fail(err)
			return
		}
		linked = isLinked
		meta := map[string]any{
			MetaHops: Hops(ec.Message),
		}
		if !p.PersonalSpace {
			maxSpend := 0
			if ec.Message != nil && ec.Message.Metadata != nil {
				switch v := ec.Message.Metadata[MetaCredits].(type) {
				case int:
					maxSpend = max(v, 0)
				case int64:
					if v > 0 {
						if v > int64(math.MaxInt) {
							maxSpend = math.MaxInt
						} else {
							maxSpend = int(v)
						}
					}
				case float64:
					if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
						if v >= float64(math.MaxInt) {
							maxSpend = math.MaxInt
						} else {
							maxSpend = int(v)
						}
					}
				}
			}
			meta[MetaCredits] = maxSpend
			if !linked && initialHoldID != "" {
				meta[MetaHoldID] = initialHoldID
			}
		}
		out := &a2a.Message{
			ID:       a2a.NewMessageID(),
			Role:     a2a.MessageRoleUser,
			Parts:    p.outgoingParts(ec.Message.Parts),
			Metadata: meta,
		}
		if linked {
			out.TaskID, out.ContextID = a2a.TaskID(link.RemoteTask), link.RemoteContext
		} else if rc, err := p.Links.RemoteContext(ctx, p.Ref, ec.ContextID); err != nil {
			fail(err)
			return
		} else {
			out.ContextID = rc
		}

		// Subscribe for push webhooks if this hub has a public URL and the remote supports push.
		var pushSub *PushSubscription
		if p.Push != nil && (p.CanPush == nil || p.CanPush()) {
			if s, perr := p.Push.Subscribe(ec.TaskID, link.PushToken); perr == nil && s != nil {
				pushSub = s
				defer func() {
					if pushSub != nil {
						pushSub.Close()
					}
				}()
			}
		}

		sendCfg := &a2a.SendMessageConfig{ReturnImmediately: true}
		if pushSub != nil {
			sendCfg.PushConfig = pushSub.Config
		}
		res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: out, Config: sendCfg})
		if err != nil && pushSub != nil && isPushUnsupported(err) {
			// Remote server declined push notifications; gracefully retry without PushConfig.
			p.log().Debug("상대 서버가 푸시 알림을 지원하지 않아 폴링으로 전환합니다", "ref", p.Ref, "err", err)
			pushSub.Close()
			pushSub = nil
			sendCfg.PushConfig = nil
			res, err = c.SendMessage(ctx, &a2a.SendMessageRequest{Message: out, Config: sendCfg})
		}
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
		pushToken := link.PushToken
		if pushSub != nil {
			pushToken = pushSub.Token
		}
		if err := p.Links.PutLink(ctx, store.RemoteLink{
			LocalTask:     string(ec.TaskID),
			LocalContext:  ec.ContextID,
			PeerAgent:     p.Ref,
			RemoteTask:    string(remote.ID),
			RemoteContext: remote.ContextID,
			PushToken:     pushToken,
		}); err != nil {
			fail(err)
			return
		}
		p.follow(ctx, ec, c, remote, pushSub, yield)
	}
}

func isPushUnsupported(err error) bool {
	if errors.Is(err, a2a.ErrPushNotificationNotSupported) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "push notification") || strings.Contains(low, "push_notification")
}

// outgoingParts expands local file:// URL parts into inline Raw bytes for personal remote-a2a spaces
// (peers already read files via proposals, while direct `axpace send <remote-a2a> --file ...` passes file:// URLs).
func (p *Proxy) outgoingParts(parts []*a2a.Part) []*a2a.Part {
	if !p.PersonalSpace {
		return parts
	}
	out := make([]*a2a.Part, 0, len(parts))
	for _, part := range parts {
		u, ok := part.Content.(a2a.URL)
		if !ok {
			out = append(out, part)
			continue
		}
		pu, err := url.Parse(string(u))
		if err != nil || pu.Scheme != "file" || pu.Path == "" {
			out = append(out, part)
			continue
		}
		b, err := os.ReadFile(pu.Path)
		if err != nil {
			out = append(out, part)
			continue
		}
		np := a2a.NewRawPart(b)
		np.Filename = part.Filename
		if np.Filename == "" {
			np.Filename = filepath.Base(pu.Path)
		}
		np.MediaType = part.MediaType
		if np.MediaType == "" {
			np.MediaType = mime.TypeByExtension(filepath.Ext(np.Filename))
		}
		if np.MediaType == "" {
			np.MediaType = "application/octet-stream"
		}
		out = append(out, np)
	}
	return out
}

// follow mirrors the remote task into the local one until it ends or asks a question.
// When pushSub is non-nil, webhook events wake follow immediately instead of waiting for poll intervals.
func (p *Proxy) follow(ctx context.Context, ec *a2asrv.ExecutorContext, c RemoteClient, remote *a2a.Task, pushSub *PushSubscription, yield func(a2a.Event, error) bool) {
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
	var pushCh <-chan a2a.Event
	if pushSub != nil {
		pushCh = pushSub.Events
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
			if st == a2a.TaskStateCompleted && p.OnComplete != nil {
				p.OnComplete(context.WithoutCancel(ctx), ec.TaskID, remote)
			} else if (st == a2a.TaskStateFailed || st == a2a.TaskStateRejected || st == a2a.TaskStateCanceled) && p.OnTerminal != nil {
				if hid := proxyHoldID(ec); hid != "" {
					p.OnTerminal(context.WithoutCancel(ctx), ec.TaskID, hid, st, note)
				}
			}
			st, msg := p.finalStatusMessage(ec, st, remote.Status.Message, note)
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

		waitFor := delay
		if pushCh != nil {
			// Push webhook is active: only poll slowly as a safety net against dropped webhooks.
			waitFor = max(pollMax*4, 60*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case pev, ok := <-pushCh:
			if !ok {
				pushCh = nil
				continue
			}
			switch v := pev.(type) {
			case *a2a.Task:
				failures = 0
				remote = v
				continue
			case *a2a.TaskArtifactUpdateEvent:
				if v.Artifact != nil && !seen[v.Artifact.ID] {
					seen[v.Artifact.ID] = true
					ev := a2a.NewArtifactEvent(ec, p.localParts(ec, v.Artifact.Parts)...)
					ev.Artifact.Name, ev.Artifact.Description = v.Artifact.Name, v.Artifact.Description
					ev.Artifact.Metadata = map[string]any{"axpace/remoteArtifact": string(v.Artifact.ID)}
					ev.LastChunk = true
					if !yield(ev, nil) {
						return
					}
				}
				continue
			case *a2a.TaskStatusUpdateEvent:
				pst := v.Status.State
				pnote := ""
				if v.Status.Message != nil {
					pnote = TextOf(v.Status.Message)
				}
				if pst.Terminal() || pst == a2a.TaskStateInputRequired || pst == a2a.TaskStateAuthRequired {
					// Fetch full remote task once so we never miss artifacts not sent as separate events.
					if t, err := c.GetTask(ctx, &a2a.GetTaskRequest{ID: remote.ID}); err == nil && t != nil {
						remote = t
						continue
					}
					if pst == a2a.TaskStateCompleted && p.OnComplete != nil {
						p.OnComplete(context.WithoutCancel(ctx), ec.TaskID, &a2a.Task{ID: remote.ID, Status: v.Status})
					} else if (pst == a2a.TaskStateFailed || pst == a2a.TaskStateRejected || pst == a2a.TaskStateCanceled) && p.OnTerminal != nil {
						if hid := proxyHoldID(ec); hid != "" {
							p.OnTerminal(context.WithoutCancel(ctx), ec.TaskID, hid, pst, pnote)
						}
					}
					st, msg := p.finalStatusMessage(ec, pst, v.Status.Message, pnote)
					yield(a2a.NewStatusUpdateEvent(ec, st, msg), nil)
					return
				}
				if pst != lastState || pnote != lastNote {
					if pnote == "" && pst == a2a.TaskStateSubmitted {
						pnote = "상대 허브가 요청을 받았습니다"
					}
					var msg *a2a.Message
					if pnote != "" {
						msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(pnote))
					}
					if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, msg), nil) {
						return
					}
					lastState, lastNote = pst, pnote
				}
				continue
			case *a2a.Message:
				parts := p.localParts(ec, v.Parts)
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, parts...)
				art := a2a.NewArtifactEvent(ec, parts...)
				art.LastChunk = true
				if yield(art, nil) {
					yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, msg), nil)
				}
				return
			}
			continue
		case <-time.After(waitFor):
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

func (p *Proxy) finalStatusMessage(ec *a2asrv.ExecutorContext, st a2a.TaskState, orig *a2a.Message, note string) (a2a.TaskState, *a2a.Message) {
	if st == a2a.TaskStateAuthRequired {
		st = a2a.TaskStateFailed
		if p.PersonalSpace {
			text := fmt.Sprintf("원격 스페이스 인증이 필요합니다 (`axpace space login %s`)", p.Ref)
			if note != "" {
				text += ": " + note
			}
			return st, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(text))
		}
		return st, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("상대 에이전트가 추가 인증을 요구합니다: "+note))
	}
	if orig != nil {
		return st, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, p.localParts(ec, orig.Parts)...)
	}
	if st == a2a.TaskStateRejected && note == "" {
		return st, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("상대가 요청을 거절했습니다"))
	}
	return st, nil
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

// Resume follows an unfinished remote task recovered after a hub restart (using push webhooks
// if link.PushToken was set, with polling fallback) and persists updates via persist.
func (p *Proxy) Resume(ctx context.Context, localTask *a2a.Task, link store.RemoteLink, persist func(context.Context, a2a.TaskState, string, []*a2a.Artifact) error) {
	if localTask == nil || link.RemoteTask == "" {
		return
	}
	subName := ""
	if len(localTask.History) > 0 {
		subName = metaString(localTask.History[0], MetaFrom)
	}
	subName = strings.TrimPrefix(strings.TrimPrefix(subName, "space:"), "agent:")
	c, err := p.Dial(ctx, subName)
	if err != nil {
		p.log().Warn("복구된 상대 작업 연결 실패", "agent", p.Ref, "task", localTask.ID, "err", err)
		return
	}
	defer c.Destroy()

	var pushCh <-chan a2a.Event
	if p.Push != nil && link.PushToken != "" {
		if sub, perr := p.Push.Subscribe(localTask.ID, link.PushToken); perr == nil && sub != nil {
			defer sub.Close()
			pushCh = sub.Events
		}
	}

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
				if st == a2a.TaskStateCompleted && p.OnComplete != nil {
					p.OnComplete(context.WithoutCancel(ctx), localTask.ID, remote)
				} else if (st == a2a.TaskStateFailed || st == a2a.TaskStateRejected || st == a2a.TaskStateCanceled) && p.OnTerminal != nil {
					if hid := proxyHoldID(ec); hid != "" {
						p.OnTerminal(context.WithoutCancel(ctx), localTask.ID, hid, st, note)
					}
				}
				if st == a2a.TaskStateAuthRequired {
					st = a2a.TaskStateFailed
					if p.PersonalSpace {
						note = fmt.Sprintf("원격 스페이스 인증이 필요합니다 (`axpace space login %s`): %s", p.Ref, note)
					} else {
						note = "상대 에이전트가 추가 인증을 요구합니다: " + note
					}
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
		waitFor := delay
		if pushCh != nil {
			waitFor = max(pollMax*4, 60*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-pushCh:
			if !ok {
				pushCh = nil
			}
			// Woke up by webhook: immediately re-sync remote state on next loop iteration.
			continue
		case <-time.After(waitFor):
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

func proxyHoldID(ec *a2asrv.ExecutorContext) string {
	if ec == nil {
		return ""
	}
	if ec.Message != nil {
		if hid := strings.TrimSpace(metaString(ec.Message, MetaHoldID)); hid != "" {
			return hid
		}
	}
	if ec.StoredTask != nil {
		for _, m := range ec.StoredTask.History {
			if hid := strings.TrimSpace(metaString(m, MetaHoldID)); hid != "" {
				return hid
			}
		}
	}
	return ""
}

func (p *Proxy) log() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}
