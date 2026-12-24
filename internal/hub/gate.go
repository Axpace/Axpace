package hub

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/store"
)

// The gate stands in front of a published agent like a reception desk (design §6.3): a request
// from another person waits there until the policy or the user lets it in. It checks the sender's
// daily limit, the request size and how many requests already run, then
//
//	auto   → the agent starts right away
//	manual → the task stays "submitted" ("제공자 승인 대기 중") until `axpace approve` or `reject`
//	deny   → the task is rejected
//
// Requests from the user's own side (the socket) pass straight through.

// PendingNote is the status message of a request waiting for the provider's approval.
const PendingNote = "제공자 승인 대기 중"

type decision struct {
	approve bool
	reason  string
}

// gateState is shared by the gates of all agents and survives agents being rebuilt.
type gateState struct {
	mu      sync.Mutex
	waiting map[a2a.TaskID]chan decision
	running map[string]int // remote requests running per agent
	sent    map[string]map[string]bool
}

func newGateState() *gateState {
	return &gateState{waiting: map[a2a.TaskID]chan decision{}, running: map[string]int{}, sent: map[string]map[string]bool{}}
}

type gate struct {
	inner     a2asrv.AgentExecutor
	hub       *Hub
	space     string
	policy    config.Approval
	price     int
	workSpace *executor.WorkSpace
	isolation *config.Isolation
}

var _ a2asrv.AgentExecutor = (*gate)(nil)

// Shutdown lets the hub stop the inner agent.
func (g *gate) Shutdown(ctx context.Context) error { return shutdownExec(ctx, g.inner) }

func senderOf(m *a2a.Message) string {
	if m == nil || m.Metadata == nil {
		return ""
	}
	s, _ := m.Metadata[executor.MetaFrom].(string)
	return s
}

func isRemote(sender string) bool { return sender == Anonymous || strings.HasPrefix(sender, "hub:") }

// Execute implements a2asrv.AgentExecutor.
func (g *gate) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		sender := senderOf(ec.Message)
		if !isRemote(sender) || ec.StoredTask != nil {
			// The user's own request, or the requester answering a question of a task already let in.
			g.run(ctx, ec, sender, yield)
			return
		}
		holdID := messageHoldID(ec.Message)
		holdOwned := false
		releaseHold := func(reason string) {
			if !holdOwned || holdID == "" || !isRemote(sender) || sender == Anonymous {
				return
			}
			g.hub.releaseHoldID(ctx, holdID, reason)
		}

		db := g.hub.opts.DB
		task := a2a.NewSubmittedTask(ec, ec.Message)
		reject := func(reason string) {
			if g.hub.mGateRequests != nil {
				g.hub.mGateRequests.With(g.space, "rejected").Inc()
			}
			releaseHold(reason)
			_ = db.PutApproval(context.WithoutCancel(ctx), store.Approval{TaskID: string(ec.TaskID), Agent: g.space, Sender: sender, Status: store.ApprovalRejected, Reason: reason})
			if !yield(task, nil) {
				return
			}
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reason))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, msg), nil)
		}

		limits := g.policy.Limits.WithDefaults()
		if size := messageSize(ec.Message); size > int64(limits.MaxInputMB)<<20 {
			reject(fmt.Sprintf("요청이 너무 큽니다 (%d MB 이하만 받습니다)", limits.MaxInputMB))
			return
		}
		n, err := db.CountRequests(ctx, g.space, sender, g.hub.opts.Now().Add(-24*time.Hour))
		if err != nil {
			reject("요청을 확인하지 못했습니다: " + err.Error())
			return
		}
		if n >= limits.PerPeerPerDay {
			reject(fmt.Sprintf("하루 요청 한도(%d건)를 넘었습니다", limits.PerPeerPerDay))
			return
		}
		if g.price > 0 {
			if sender == Anonymous {
				reject("유료 스페이스는 서명된 허브 요청만 받습니다")
				return
			}
			if maxSpend := messageMaxSpend(ec.Message); maxSpend < g.price {
				reject(fmt.Sprintf("크레딧 한도(%d)가 가격(%d)보다 낮습니다", maxSpend, g.price))
				return
			}
			if holdID == "" {
				reject("유료 스페이스 요청에는 중앙 원장 에스크로 홀드(holdId)가 필요합니다")
				return
			}
			lc, lerr := g.hub.ledgerClient()
			if lerr != nil {
				reject("중앙 원장이 설정되지 않아 에스크로 홀드를 확인할 수 없습니다")
				return
			}
			hold, herr := lc.AckHold(ctx, holdID, ledger.AckHoldRequest{
				TaskID:       string(ec.TaskID),
				RequesterHub: sender,
				Space:        g.space,
				MinAmount:    int64(g.price),
			})
			if herr != nil {
				reject("에스크로 홀드 확인 실패: " + herr.Error())
				return
			}
			if hold.Status != ledger.HoldStatusActive ||
				hold.RequesterHub != sender ||
				hold.ProviderHub != g.hub.opts.HubID ||
				hold.Space != g.space ||
				hold.Amount < int64(g.price) ||
				g.hub.opts.Now().After(hold.ExpiresAt) {
				reject("유효하지 않거나 만료된 에스크로 홀드입니다")
				return
			}
			holdOwned = true
		}
		action := g.policy.Decide(sender)
		if sender == Anonymous {
			action = stricter(action, g.hub.opts.Public.Anonymous)
		}
		switch action {
		case config.ApproveDeny:
			if g.hub.mGateRequests != nil {
				g.hub.mGateRequests.With(g.space, "denied").Inc()
			}
			reject("이 스페이스는 요청을 받지 않습니다")
			return
		case config.ApproveAuto:
			if g.hub.mGateRequests != nil {
				g.hub.mGateRequests.With(g.space, "auto").Inc()
			}
			_ = db.Record(ctx, string(ec.TaskID), store.LedgerIn, sender, g.space, g.price)
			_ = db.PutApproval(ctx, store.Approval{TaskID: string(ec.TaskID), Agent: g.space, Sender: sender, Status: store.ApprovalAuto})
		default:
			if g.hub.mGateRequests != nil {
				g.hub.mGateRequests.With(g.space, "pending").Inc()
			}
			_ = db.Record(ctx, string(ec.TaskID), store.LedgerIn, sender, g.space, g.price)
			ch := make(chan decision, 1)
			g.hub.gate.mu.Lock()
			g.hub.gate.waiting[ec.TaskID] = ch
			g.hub.gate.mu.Unlock()
			defer func() {
				g.hub.gate.mu.Lock()
				delete(g.hub.gate.waiting, ec.TaskID)
				g.hub.gate.mu.Unlock()
			}()
			if err := db.PutApproval(ctx, store.Approval{TaskID: string(ec.TaskID), Agent: g.space, Sender: sender, Status: store.ApprovalPending}); err != nil {
				reject("요청을 기록하지 못했습니다: " + err.Error())
				return
			}
			g.hub.emitEvent("approval.created", map[string]any{
				"taskId": string(ec.TaskID),
				"agent":  g.space,
				"sender": sender,
				"text":   executor.TextOf(ec.Message),
			})
			task.Status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(PendingNote))
			if !yield(task, nil) {
				return
			}
			g.hub.log.Info("다른 허브의 요청이 승인을 기다립니다", "space", g.space, "task", ec.TaskID, "from", sender)
			timer := time.NewTimer(time.Duration(limits.PendingHours) * time.Hour)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				releaseHold("승인 시간 초과")
				_ = db.PutApproval(context.WithoutCancel(ctx), store.Approval{TaskID: string(ec.TaskID), Agent: g.space, Sender: sender, Status: store.ApprovalRejected, Reason: "승인 시간 초과"})
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(fmt.Sprintf("제공자가 %d시간 안에 승인하지 않았습니다", limits.PendingHours)))
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, msg), nil)
				return
			case d := <-ch:
				if !d.approve {
					if g.hub.mGateRequests != nil {
						g.hub.mGateRequests.With(g.space, "rejected").Inc()
					}
					reason := d.reason
					if reason == "" {
						reason = "제공자가 요청을 거절했습니다"
					}
					releaseHold(reason)
					msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reason))
					yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, msg), nil)
					return
				}
				if g.hub.mGateRequests != nil {
					g.hub.mGateRequests.With(g.space, "approved").Inc()
				}
			}
			ec2 := *ec
			ec2.StoredTask = task
			ec = &ec2
		}

		// Concurrency is checked when the work starts, so approved requests wait their turn instead of failing.
		g.hub.gate.mu.Lock()
		busy := g.hub.gate.running[g.space] >= limits.Concurrent
		if !busy {
			g.hub.gate.running[g.space]++
		}
		g.hub.gate.mu.Unlock()
		if busy {
			if g.hub.mGateRequests != nil {
				g.hub.mGateRequests.With(g.space, "busy").Inc()
			}
			if ec.StoredTask == nil {
				reject(fmt.Sprintf("지금은 바쁩니다 (동시에 %d건까지 처리합니다). 잠시 뒤 다시 보내세요", limits.Concurrent))
				return
			}
			reason := fmt.Sprintf("지금은 바쁩니다 (동시에 %d건까지 처리합니다). 잠시 뒤 다시 보내세요", limits.Concurrent)
			releaseHold(reason)
			msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reason))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, msg), nil)
			return
		}
		defer func() {
			g.hub.gate.mu.Lock()
			g.hub.gate.running[g.space]--
			g.hub.gate.mu.Unlock()
		}()
		_ = db.Record(ctx, string(ec.TaskID), store.LedgerIn, sender, g.space, g.price)
		g.run(ctx, ec, sender, yield)
	}
}

func (g *gate) promptWorkDir(hostDir string) string {
	switch g.isolation.EffectiveMode() {
	case config.IsolationContainer:
		return executor.ContainerWorkDir
	case config.IsolationSandbox:
		if runtime.GOOS == "linux" {
			return executor.ContainerWorkDir
		}
	}
	return hostDir
}

// run hands the task to the agent. For a published agent with a WorkSpace, a remote request gets
// a note on its dedicated folder, and any files left in out/ go back as artifacts when it finishes.
func (g *gate) run(ctx context.Context, ec *a2asrv.ExecutorContext, sender string, yield func(a2a.Event, error) bool) {
	startedAt := g.hub.opts.Now()
	finalState := "unknown"
	defer func() {
		if isRemote(sender) && g.hub.mGateDuration != nil {
			g.hub.mGateDuration.With(g.space, finalState).Observe(max(g.hub.opts.Now().Sub(startedAt).Seconds(), 0))
		}
	}()
	if g.workSpace != nil && isRemote(sender) && ec.Message != nil {
		dir, _ := g.workSpace.Dir(ec.ContextID)
		ec2 := *ec
		m := *ec.Message
		note := a2a.NewTextPart(fmt.Sprintf("[Axpace] 이 요청은 다른 사람(%s)이 보냈습니다. 전용 폴더(%s) 안에서 처리하고, "+
			"결과 파일은 %s/ 폴더에 두세요.", sender, g.promptWorkDir(dir), executor.OutDir))
		m.Parts = append([]*a2a.Part{note}, onlySafeParts(ec.Message.Parts)...)
		ec2.Message = &m
		ec = &ec2
	}
	holdID := taskHoldID(ec)
	for ev, err := range g.inner.Execute(ctx, ec) {
		if err == nil {
			if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok {
				finalState = string(st.Status.State)
				if isRemote(sender) {
					g.hub.emitEvent("task.updated", map[string]any{
						"taskId": string(ec.TaskID),
						"space":  g.space,
						"state":  string(st.Status.State),
					})
				}
			}
			if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok && st.Status.State == a2a.TaskStateCompleted {
				if g.workSpace != nil {
					for _, art := range g.outFiles(ec) {
						if !yield(art, nil) {
							return
						}
					}
				}
				if lockedPrice := g.lockedPrice(ctx, ec.TaskID); lockedPrice > 0 && isRemote(sender) && sender != Anonymous && g.hub.opts.Key != nil {
					rcpt := ledger.Receipt{
						Payload: ledger.ReceiptPayload{
							TaskID:       string(ec.TaskID),
							RequesterHub: sender,
							ProviderHub:  g.hub.opts.HubID,
							Space:        g.space,
							Amount:       int64(lockedPrice),
							CompletedAt:  g.hub.opts.Now().Unix(),
							LedgerURL:    g.hub.ledgerURL(),
							HoldID:       holdID,
						},
					}
					if serr := rcpt.SignProvider(g.hub.opts.Key); serr == nil {
						cp := *st
						if cp.Status.Message == nil {
							cp.Status.Message = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec)
						} else {
							mc := *cp.Status.Message
							cp.Status.Message = &mc
						}
						cp.Status.Message.SetMeta(ledger.MetaReceipt, rcpt)
						ev = &cp
					}
				}
			} else if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok && holdID != "" && isRemote(sender) && sender != Anonymous &&
				(st.Status.State == a2a.TaskStateFailed || st.Status.State == a2a.TaskStateRejected || st.Status.State == a2a.TaskStateCanceled) {
				if lc, lerr := g.hub.ledgerClient(); lerr == nil {
					rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
					_, _ = lc.ReleaseHold(rctx, holdID, string(st.Status.State))
					rcancel()
				}
			}
		}
		if !yield(ev, err) {
			return
		}
	}
}

func (g *gate) lockedPrice(ctx context.Context, taskID a2a.TaskID) int {
	if dir, _, credits, ok, err := g.hub.opts.DB.LedgerEntry(ctx, string(taskID)); err == nil && ok && dir == store.LedgerIn {
		return max(credits, 0)
	}
	return max(g.price, 0)
}

// onlySafeParts drops links to local files a stranger might point the agent at (file:///etc/...).
func onlySafeParts(parts []*a2a.Part) []*a2a.Part {
	out := make([]*a2a.Part, 0, len(parts))
	for _, p := range parts {
		if u, ok := p.Content.(a2a.URL); ok {
			s := strings.ToLower(string(u))
			if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

// outFiles returns the files in the conversation's out/ folder not returned before, as artifacts.
func (g *gate) outFiles(ec *a2asrv.ExecutorContext) []*a2a.TaskArtifactUpdateEvent {
	arts := g.hub.collectOutFiles(g.space, g.workSpace, ec.ContextID)
	out := make([]*a2a.TaskArtifactUpdateEvent, 0, len(arts))
	for _, art := range arts {
		ev := a2a.NewArtifactEvent(ec, art.Parts...)
		ev.Artifact.Name = art.Name
		ev.LastChunk = true
		out = append(out, ev)
	}
	return out
}

// Cancel implements a2asrv.AgentExecutor.
func (g *gate) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	g.hub.gate.mu.Lock()
	ch, waiting := g.hub.gate.waiting[ec.TaskID]
	g.hub.gate.mu.Unlock()
	if waiting {
		select {
		case ch <- decision{approve: false, reason: "요청자가 취소했습니다"}:
		default:
		}
		_ = g.hub.opts.DB.PutApproval(ctx, store.Approval{TaskID: string(ec.TaskID), Agent: g.space, Status: store.ApprovalRejected, Reason: "요청자가 취소함"})
		return func(yield func(a2a.Event, error) bool) {
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
		}
	}
	// Also handle a pending approval recovered after hub restart (no in-memory waiter channel).
	if ap, err := g.hub.opts.DB.GetApproval(ctx, string(ec.TaskID)); err == nil && ap.Status == store.ApprovalPending {
		g.hub.releaseTaskHold(ctx, ec.TaskID, "요청자가 취소했습니다")
		_ = g.hub.opts.DB.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: "요청자가 취소함"})
		return func(yield func(a2a.Event, error) bool) {
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
		}
	}
	return func(yield func(a2a.Event, error) bool) {
		for ev, err := range g.inner.Cancel(ctx, ec) {
			if err == nil {
				if st, ok := ev.(*a2a.TaskStatusUpdateEvent); ok && st.Status.State == a2a.TaskStateCanceled {
					g.hub.releaseTaskHold(ctx, ec.TaskID, string(st.Status.State))
				}
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// Decide approves or rejects a request waiting at a gate (including requests recovered across a hub restart).
func (h *Hub) Decide(ctx context.Context, taskID a2a.TaskID, approve bool, reason string) error {
	ap, err := h.opts.DB.GetApproval(ctx, string(taskID))
	if err != nil {
		return fmt.Errorf("승인을 기다리는 요청이 아닙니다: %s", taskID)
	}
	if ap.Status != store.ApprovalPending {
		return fmt.Errorf("승인을 기다리는 요청이 아닙니다 (상태: %s)", ap.Status)
	}
	h.gate.mu.Lock()
	ch, live := h.gate.waiting[taskID]
	h.gate.mu.Unlock()
	if live {
		status := store.ApprovalApproved
		if !approve {
			status = store.ApprovalRejected
		}
		if err := h.opts.DB.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: status, Reason: reason}); err != nil {
			return err
		}
		select {
		case ch <- decision{approve: approve, reason: reason}:
		default:
		}
		h.emitEvent("approval.decided", map[string]any{
			"taskId":   string(taskID),
			"agent":    ap.Agent,
			"approved": approve,
		})
		return nil
	}
	// Recovered pending approval (hub restarted while waiting for approval): handle directly.
	if !approve {
		if reason == "" {
			reason = "제공자가 요청을 거절했습니다"
		}
		h.releaseTaskHold(ctx, taskID, reason)
		if err := h.opts.DB.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: reason}); err != nil {
			return err
		}
		h.emitEvent("approval.decided", map[string]any{
			"taskId":   string(taskID),
			"agent":    ap.Agent,
			"approved": false,
		})
		return h.opts.DB.SetTaskStatus(ctx, ap.Agent, taskID, a2a.TaskStateRejected, reason)
	}
	s, ok := h.space(ap.Agent)
	if !ok || s.pubExec == nil || s.cfg.Publish == nil {
		return fmt.Errorf("스페이스 %s가 공개 스페이스가 아닙니다", ap.Agent)
	}
	lim := s.cfg.Publish.Approval.Limits.WithDefaults()
	if h.opts.Now().After(ap.CreatedAt.Add(time.Duration(lim.PendingHours) * time.Hour)) {
		h.releaseTaskHold(ctx, taskID, "승인 시간 초과")
		_ = h.opts.DB.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalRejected, Reason: "승인 시간 초과"})
		_ = h.opts.DB.SetTaskStatus(ctx, ap.Agent, taskID, a2a.TaskStateRejected, fmt.Sprintf("제공자가 %d시간 안에 승인하지 않았습니다", lim.PendingHours))
		return errors.New("승인 대기 시간이 지났습니다")
	}
	at, err := h.opts.DB.Get(ctx, taskID)
	if err != nil {
		return err
	}
	if err := h.opts.DB.PutApproval(ctx, store.Approval{TaskID: ap.TaskID, Agent: ap.Agent, Sender: ap.Sender, Status: store.ApprovalApproved}); err != nil {
		return err
	}
	h.emitEvent("approval.decided", map[string]any{
		"taskId":   string(taskID),
		"agent":    ap.Agent,
		"approved": true,
	})
	price := max(s.cfg.Publish.Price, 0)
	if dir, _, credits, ok, lerr := h.opts.DB.LedgerEntry(ctx, string(taskID)); lerr == nil && ok && dir == store.LedgerIn && credits > 0 {
		price = credits
	}
	_ = h.opts.DB.Record(ctx, string(taskID), store.LedgerIn, ap.Sender, ap.Agent, price)
	if s.mailbox != nil {
		return s.mailbox.Restore(at.Task)
	}
	h.runRecoveredApproval(s, at.Task, ap.Sender)
	return nil
}

func messageHoldID(m *a2a.Message) string {
	if m == nil || m.Metadata == nil {
		return ""
	}
	s, _ := m.Metadata[executor.MetaHoldID].(string)
	return strings.TrimSpace(s)
}

func taskHoldID(ec *a2asrv.ExecutorContext) string {
	if h := messageHoldID(ec.Message); h != "" {
		return h
	}
	if ec.StoredTask != nil {
		for _, m := range ec.StoredTask.History {
			if h := messageHoldID(m); h != "" {
				return h
			}
		}
	}
	return ""
}

func messageSize(m *a2a.Message) int64 {
	var n int64
	for _, p := range m.Parts {
		switch c := p.Content.(type) {
		case a2a.Text:
			n += int64(len(c))
		case a2a.Raw:
			n += int64(len(c))
		case a2a.URL:
			n += int64(len(c))
		case a2a.Data:
			n += 1024
		}
	}
	return n
}

// stricter returns the stricter of two approval actions (deny > manual > auto).
func stricter(a, b string) string {
	rank := map[string]int{config.ApproveAuto: 0, config.ApproveManual: 1, config.ApproveDeny: 2}
	if b == "" {
		b = config.ApproveDeny
	}
	if rank[b] > rank[a] {
		return b
	}
	return a
}
