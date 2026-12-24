package hub

import (
	"context"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/store"
)

// RecoveryReport summarizes what Hub.Recover did on startup.
type RecoveryReport struct {
	MailboxRestored   int
	ApprovalsPending  int
	ApprovalsExpired  int
	InputRequiredKept int
	PeersToResume     int
	FailedUnrecovered int
}

type recoveredPeer struct {
	agent string
	task  *a2a.Task
	link  store.RemoteLink
}

// Recover restores unfinished state from SQLite when the hub restarts:
//   - pending incoming approvals (within PendingHours) stay pending for `axpace approve`/`reject`
//   - input-required tasks stay intact for `axpace reply`
//   - unfinished local mailbox tasks are restored into their agent's mailbox
//   - unfinished outgoing peer tasks (with remote_links) are queued to resume polling in Background
//   - truly unrecoverable tasks (echo, removed agents, broken links) are marked failed
func (h *Hub) Recover(ctx context.Context) (RecoveryReport, error) {
	var rep RecoveryReport
	db := h.opts.DB
	now := h.opts.Now()

	approvals, err := db.PendingApprovals(ctx)
	if err != nil {
		return rep, err
	}
	pendingAp := map[string]store.Approval{}
	for _, ap := range approvals {
		s, ok := h.space(ap.Agent)
		if !ok || s.cfg.Publish == nil || s.pubExec == nil {
			reason := "허브 재시작 후 공개 스페이스를 찾을 수 없어 요청이 취소되었습니다"
			h.releaseTaskHold(ctx, a2a.TaskID(ap.TaskID), reason)
			_ = db.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: reason})
			_ = db.SetTaskStatus(ctx, ap.Agent, a2a.TaskID(ap.TaskID), a2a.TaskStateRejected, reason)
			rep.ApprovalsExpired++
			continue
		}
		lim := s.cfg.Publish.Approval.Limits.WithDefaults()
		if now.After(ap.CreatedAt.Add(time.Duration(lim.PendingHours) * time.Hour)) {
			reason := fmt.Sprintf("제공자가 %d시간 안에 승인하지 않았습니다", lim.PendingHours)
			h.releaseTaskHold(ctx, a2a.TaskID(ap.TaskID), "승인 시간 초과")
			_ = db.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: "승인 시간 초과"})
			_ = db.SetTaskStatus(ctx, ap.Agent, a2a.TaskID(ap.TaskID), a2a.TaskStateRejected, reason)
			rep.ApprovalsExpired++
			continue
		}
		pendingAp[ap.TaskID] = ap
		rep.ApprovalsPending++
	}

	unfinished, err := db.Unfinished(ctx)
	if err != nil {
		return rep, err
	}
	var peers []recoveredPeer
	for _, at := range unfinished {
		t := at.Task
		if t.Status.State == a2a.TaskStateInputRequired {
			rep.InputRequiredKept++
			continue
		}
		if _, waiting := pendingAp[string(t.ID)]; waiting {
			continue
		}
		if IsPeerRef(at.Agent) {
			if link, ok, err := db.Link(ctx, string(t.ID)); err == nil && ok {
				peers = append(peers, recoveredPeer{agent: at.Agent, task: t, link: link})
				rep.PeersToResume++
				continue
			}
			h.releaseTaskHold(ctx, t.ID, "허브 재시작으로 중단된 작업입니다")
			_ = db.SetTaskStatus(ctx, at.Agent, t.ID, a2a.TaskStateFailed, "허브 재시작으로 중단된 작업입니다")
			rep.FailedUnrecovered++
			continue
		}
		s, ok := h.space(at.Agent)
		if ok && s.mailbox != nil {
			if err := s.mailbox.Restore(t); err == nil {
				rep.MailboxRestored++
				continue
			}
		}
		if ok && s.exec != nil {
			if _, isProxy := s.exec.(*executor.Proxy); isProxy {
				if link, hasLink, err := db.Link(ctx, string(t.ID)); err == nil && hasLink {
					peers = append(peers, recoveredPeer{agent: at.Agent, task: t, link: link})
					rep.PeersToResume++
					continue
				}
			}
		}
		h.releaseTaskHold(ctx, t.ID, "허브 재시작으로 중단된 작업입니다")
		_ = db.SetTaskStatus(ctx, at.Agent, t.ID, a2a.TaskStateFailed, "허브 재시작으로 중단된 작업입니다")
		rep.FailedUnrecovered++
	}

	if len(peers) > 0 {
		h.recMu.Lock()
		h.recoveredPeers = append(h.recoveredPeers, peers...)
		h.recMu.Unlock()
	}
	return rep, nil
}

func (h *Hub) startRecoveredPeers(ctx context.Context) {
	h.recMu.Lock()
	list := h.recoveredPeers
	h.recoveredPeers = nil
	h.recMu.Unlock()
	for _, rp := range list {
		go func() {
			var s *space
			var err error
			if IsPeerRef(rp.agent) {
				s, err = h.peerAgent(ctx, rp.agent)
			} else {
				var ok bool
				if s, ok = h.space(rp.agent); !ok {
					err = fmt.Errorf("스페이스 %s를 찾을 수 없습니다", rp.agent)
				}
			}
			if err != nil {
				h.log.Warn("복구된 원격 스페이스 로드 실패", "target", rp.agent, "task", rp.task.ID, "err", err)
				return
			}
			proxy, ok := s.exec.(*executor.Proxy)
			if !ok {
				return
			}
			proxy.Resume(ctx, rp.task, rp.link, func(c context.Context, st a2a.TaskState, text string, arts []*a2a.Artifact) error {
				return h.opts.DB.SetTaskStatus(c, rp.agent, rp.task.ID, st, text, arts...)
			})
		}()
	}
}

// collectOutFiles reads new regular files from a published agent's out/ folder using os.OpenRoot
// so symlinks planted inside out/ (or out/ itself) cannot leak host files.
func (h *Hub) collectOutFiles(agentName string, ws *executor.WorkSpace, contextID string) []*a2a.Artifact {
	dir, err := ws.Dir(contextID)
	if err != nil {
		return nil
	}
	workRoot, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer workRoot.Close()
	outRoot, err := workRoot.OpenRoot(executor.OutDir)
	if err != nil {
		return nil
	}
	defer outRoot.Close()
	entries, err := os.ReadDir(filepath.Join(dir, executor.OutDir))
	if err != nil {
		return nil
	}
	key := agentName + "/" + contextID
	h.gate.mu.Lock()
	sent := h.gate.sent[key]
	if sent == nil {
		sent = map[string]bool{}
		h.gate.sent[key] = sent
	}
	h.gate.mu.Unlock()

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	const maxOutTotal = 20 << 20
	var out []*a2a.Artifact
	var total int64
	for _, n := range names {
		info, err := outRoot.Lstat(n)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		id := fmt.Sprintf("%s:%d:%d", n, info.Size(), info.ModTime().UnixNano())
		h.gate.mu.Lock()
		done := sent[id]
		h.gate.mu.Unlock()
		if done || total+info.Size() > maxOutTotal {
			continue
		}
		f, err := outRoot.Open(n)
		if err != nil {
			continue
		}
		remain := maxOutTotal - total
		b, rerr := io.ReadAll(io.LimitReader(f, remain+1))
		f.Close()
		if rerr != nil || int64(len(b)) > remain {
			continue
		}
		total += int64(len(b))
		part := a2a.NewRawPart(b)
		part.Filename = n
		part.MediaType = mime.TypeByExtension(filepath.Ext(n))
		if part.MediaType == "" {
			part.MediaType = "application/octet-stream"
		}
		out = append(out, &a2a.Artifact{ID: a2a.NewArtifactID(), Name: n, Parts: a2a.ContentParts{part}})
		h.gate.mu.Lock()
		sent[id] = true
		h.gate.mu.Unlock()
	}
	return out
}

// runRecoveredApproval executes an approved remote request recovered across a hub restart for
// non-mailbox runners (native claude/codex CLI or echo) and persists the outcome to SQLite.
func (h *Hub) runRecoveredApproval(s *space, task *a2a.Task, sender string) {
	g, ok := s.pubExec.(*gate)
	if !ok {
		return
	}
	var msg *a2a.Message
	for i := len(task.History) - 1; i >= 0; i-- {
		if task.History[i].Role == a2a.MessageRoleUser {
			msg = task.History[i]
			break
		}
	}
	if msg == nil {
		msg = a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart(""))
	}
	ec := &a2asrv.ExecutorContext{
		TaskID:     task.ID,
		ContextID:  task.ContextID,
		Message:    msg,
		StoredTask: task,
	}
	go func() {
		ctx := context.Background()
		finalState := a2a.TaskStateFailed
		finalText := "작업이 정상 종료되지 않았습니다"
		var finalMeta map[string]any
		var arts []*a2a.Artifact
		g.run(ctx, ec, sender, func(ev a2a.Event, err error) bool {
			if err != nil {
				finalState = a2a.TaskStateFailed
				finalText = err.Error()
				return false
			}
			switch v := ev.(type) {
			case *a2a.TaskArtifactUpdateEvent:
				if v.Artifact != nil {
					arts = append(arts, v.Artifact)
				}
			case *a2a.TaskStatusUpdateEvent:
				if v.Status.State == a2a.TaskStateWorking {
					_ = h.opts.DB.SetTaskStatus(ctx, s.cfg.Name, task.ID, a2a.TaskStateWorking, "")
				}
				if v.Status.State.Terminal() || v.Status.State == a2a.TaskStateInputRequired {
					finalState = v.Status.State
					finalText = executor.TextOf(v.Status.Message)
					if v.Status.Message != nil && len(v.Status.Message.Metadata) > 0 {
						finalMeta = v.Status.Message.Metadata
					}
				}
			}
			return true
		})
		if finalState == a2a.TaskStateFailed || finalState == a2a.TaskStateRejected || finalState == a2a.TaskStateCanceled {
			h.releaseTaskHold(ctx, task.ID, string(finalState))
		}
		if err := h.opts.DB.SetTaskStatusWithMeta(ctx, s.cfg.Name, task.ID, finalState, finalText, finalMeta, arts...); err == nil {
			h.notifyRecoveredPush(ctx, s.cfg.Name, task.ID)
		}
	}()
}
