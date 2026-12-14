package hub

import (
	"context"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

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
		a, ok := h.agent(ap.Agent)
		if !ok || a.cfg.Publish == nil || a.mailbox == nil {
			reason := "허브 재시작 후 공개 에이전트를 찾을 수 없어 요청이 취소되었습니다"
			_ = db.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: reason})
			_ = db.SetTaskStatus(ctx, ap.Agent, a2a.TaskID(ap.TaskID), a2a.TaskStateRejected, reason)
			rep.ApprovalsExpired++
			continue
		}
		lim := a.cfg.Publish.Approval.Limits.WithDefaults()
		if now.After(ap.CreatedAt.Add(time.Duration(lim.PendingHours) * time.Hour)) {
			reason := fmt.Sprintf("제공자가 %d시간 안에 승인하지 않았습니다", lim.PendingHours)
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
			_ = db.SetTaskStatus(ctx, at.Agent, t.ID, a2a.TaskStateFailed, "허브 재시작으로 중단된 작업입니다")
			rep.FailedUnrecovered++
			continue
		}
		a, ok := h.agent(at.Agent)
		if ok && a.mailbox != nil {
			if err := a.mailbox.Restore(t); err == nil {
				rep.MailboxRestored++
				continue
			}
		}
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
			a, err := h.peerAgent(ctx, rp.agent)
			if err != nil {
				h.log.Warn("복구된 피어 에이전트 로드 실패", "peer", rp.agent, "task", rp.task.ID, "err", err)
				return
			}
			proxy, ok := a.exec.(*executor.Proxy)
			if !ok {
				return
			}
			proxy.Resume(ctx, rp.task, rp.link, func(c context.Context, st a2a.TaskState, text string, arts []*a2a.Artifact) error {
				return h.opts.DB.SetTaskStatus(c, rp.agent, rp.task.ID, st, text, arts...)
			})
		}()
	}
}

// collectOutFiles reads new files from a published agent's out/ folder for a recovered remote task.
func (h *Hub) collectOutFiles(agentName string, ws *executor.WorkSpace, contextID string) []*a2a.Artifact {
	dir, err := ws.Dir(contextID)
	if err != nil {
		return nil
	}
	outDir := filepath.Join(dir, executor.OutDir)
	entries, err := os.ReadDir(outDir)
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
	var out []*a2a.Artifact
	var total int64
	for _, n := range names {
		info, err := os.Stat(filepath.Join(outDir, n))
		if err != nil {
			continue
		}
		id := fmt.Sprintf("%s:%d:%d", n, info.Size(), info.ModTime().UnixNano())
		h.gate.mu.Lock()
		done := sent[id]
		h.gate.mu.Unlock()
		if done || total+info.Size() > 20<<20 {
			continue
		}
		b, err := os.ReadFile(filepath.Join(outDir, n))
		if err != nil {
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
