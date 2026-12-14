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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/config"
)

// Work item statuses inside a Mailbox.
const (
	WorkPending = "pending"
	WorkClaimed = "claimed"
)

// MaxResultBytes caps the total size of files attached when completing a remote task.
const MaxResultBytes = 20 << 20

// ErrWorkNotFound is returned when a task is not currently waiting in the mailbox.
var ErrWorkNotFound = errors.New("메일함에 해당 작업이 없습니다")

// WorkItem describes a task waiting for, or being processed by, a local agent session.
type WorkItem struct {
	TaskID     string    `json:"taskId"`
	Agent      string    `json:"agent"`
	ContextID  string    `json:"contextId"`
	From       string    `json:"from,omitempty"`
	ParentTask string    `json:"parentTask,omitempty"`
	Hops       int       `json:"hops,omitempty"`
	Remote     bool      `json:"remote,omitempty"`
	Status     string    `json:"status"`
	Text       string    `json:"text"`
	Files      []string  `json:"files,omitempty"`
	WorkDir    string    `json:"workDir,omitempty"`
	OutDir     string    `json:"outDir,omitempty"`
	FollowUp   bool      `json:"followUp,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

type actionKind int

const (
	actionClaim actionKind = iota + 1
	actionDone
	actionAsk
	actionFail
	actionCancel
)

type mailResult struct {
	item WorkItem
	err  error
}

type mailAction struct {
	kind  actionKind
	text  string
	files []string
	resp  chan mailResult
}

func (a mailAction) reply(item WorkItem, err error) {
	if a.resp != nil {
		a.resp <- mailResult{item: item, err: err}
	}
}

type mailEntry struct {
	item WorkItem
	ch   chan mailAction
	done chan struct{}
}

// Mailbox queues incoming A2A requests for a local agent running in its own session.
// Instead of spawning an external adapter process, the agent pulls work via `axpace work`
// or the Axpace MCP tools, processes it in its working directory, and submits the result.
type Mailbox struct {
	agent     string
	cwd       string
	workSpace *WorkSpace
	filesDir  string
	turn      func(context.Context, *a2asrv.ExecutorContext) func()
	log       *slog.Logger

	mu       sync.Mutex
	items    map[a2a.TaskID]*mailEntry
	waiters  map[chan struct{}]struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
}

var _ a2asrv.AgentExecutor = (*Mailbox)(nil)

// NewMailbox creates a mailbox executor for a local agent.
func NewMailbox(agent config.Agent, d Deps) *Mailbox {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Mailbox{
		agent:     agent.Name,
		cwd:       agent.Cwd,
		workSpace: d.WorkSpace,
		filesDir:  d.FilesDir,
		turn:      d.Turn,
		log:       log,
		items:     map[a2a.TaskID]*mailEntry{},
		waiters:   map[chan struct{}]struct{}{},
		stopCh:    make(chan struct{}),
	}
}

// Execute implements a2asrv.AgentExecutor.
func (m *Mailbox) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}

		from := metaString(ec.Message, MetaFrom)
		remote := isRemoteSender(from)
		workDir := m.cwd
		outDir := ""
		if remote && m.workSpace != nil {
			dir, err := m.workSpace.Dir(ec.ContextID)
			if err != nil {
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("작업 폴더를 만들지 못했습니다: "+err.Error()))
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
				return
			}
			workDir = dir
			outDir = filepath.Join(dir, OutDir)
		}

		files := m.extractIncomingFiles(ec, remote, workDir)
		entry := &mailEntry{
			item: WorkItem{
				TaskID:     string(ec.TaskID),
				Agent:      m.agent,
				ContextID:  ec.ContextID,
				From:       from,
				ParentTask: metaString(ec.Message, MetaParentTask),
				Hops:       Hops(ec.Message),
				Remote:     remote,
				Status:     WorkPending,
				Text:       TextOf(ec.Message),
				Files:      files,
				WorkDir:    workDir,
				OutDir:     outDir,
				FollowUp:   ec.StoredTask != nil,
				CreatedAt:  time.Now(),
			},
			ch:   make(chan mailAction),
			done: make(chan struct{}),
		}

		m.mu.Lock()
		select {
		case <-m.stopCh:
			m.mu.Unlock()
			return
		default:
		}
		m.items[ec.TaskID] = entry
		m.notifyLocked()
		m.mu.Unlock()

		var endTurn func()
		defer func() {
			if endTurn != nil {
				endTurn()
			}
			m.mu.Lock()
			if m.items[ec.TaskID] == entry {
				delete(m.items, ec.TaskID)
			}
			m.mu.Unlock()
			close(entry.done)
		}()

		claimed := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopCh:
				return
			case act := <-entry.ch:
				switch act.kind {
				case actionClaim:
					if claimed {
						m.mu.Lock()
						cur := entry.item
						m.mu.Unlock()
						act.reply(cur, errors.New("이미 처리 중인 작업입니다"))
						continue
					}
					claimed = true
					m.mu.Lock()
					entry.item.Status = WorkClaimed
					cur := entry.item
					m.mu.Unlock()
					if m.turn != nil {
						endTurn = m.turn(ctx, ec)
					}
					if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
						act.reply(cur, errors.New("작업 스트림이 닫혔습니다"))
						return
					}
					act.reply(cur, nil)

				case actionDone:
					parts, err := buildResultParts(act.text, act.files, remote)
					if err != nil {
						act.reply(WorkItem{}, err)
						continue
					}
					if !claimed {
						claimed = true
						if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
							act.reply(WorkItem{}, errors.New("작업 스트림이 닫혔습니다"))
							return
						}
					}
					if len(parts) > 0 {
						art := a2a.NewArtifactEvent(ec, parts...)
						art.Artifact.Name = "reply"
						art.LastChunk = true
						if !yield(art, nil) {
							act.reply(WorkItem{}, errors.New("작업 스트림이 닫혔습니다"))
							return
						}
					}
					var msg *a2a.Message
					if act.text != "" {
						msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(act.text))
					}
					yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, msg), nil)
					act.reply(WorkItem{}, nil)
					return

				case actionAsk:
					if strings.TrimSpace(act.text) == "" {
						act.reply(WorkItem{}, errors.New("질문 내용이 비어 있습니다"))
						continue
					}
					if !claimed {
						claimed = true
						if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
							act.reply(WorkItem{}, errors.New("작업 스트림이 닫혔습니다"))
							return
						}
					}
					msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(act.text))
					yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateInputRequired, msg), nil)
					act.reply(WorkItem{}, nil)
					return

				case actionFail:
					reason := strings.TrimSpace(act.text)
					if reason == "" {
						reason = "에이전트가 작업을 실패로 보고했습니다"
					}
					msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(reason))
					yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
					act.reply(WorkItem{}, nil)
					return

				case actionCancel:
					act.reply(WorkItem{}, nil)
					return
				}
			}
		}
	}
}

// Cancel implements a2asrv.AgentExecutor.
func (m *Mailbox) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	m.mu.Lock()
	e := m.items[ec.TaskID]
	m.mu.Unlock()
	if e != nil {
		_, _ = m.sendAction(ctx, e, mailAction{kind: actionCancel})
	}
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// Shutdown wakes all waiting tasks and watchers when the hub stops or the agent is removed.
func (m *Mailbox) Shutdown(context.Context) error {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		close(m.stopCh)
		m.notifyLocked()
		m.mu.Unlock()
	})
	return nil
}

// Has reports whether taskID is currently active in this mailbox.
func (m *Mailbox) Has(taskID a2a.TaskID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.items[taskID]
	return ok
}

// List returns active work items matching status (empty or "all" returns both pending and claimed),
// ordered oldest first.
func (m *Mailbox) List(status string) []WorkItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(status)
}

func (m *Mailbox) listLocked(status string) []WorkItem {
	var out []WorkItem
	for _, e := range m.items {
		if status != "" && status != "all" && e.item.Status != status {
			continue
		}
		out = append(out, e.item)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].TaskID < out[j].TaskID
	})
	return out
}

// Wait returns pending work items as soon as at least one is available, waiting up to timeout.
func (m *Mailbox) Wait(ctx context.Context, timeout time.Duration) []WorkItem {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if items := m.listLocked(WorkPending); len(items) > 0 || timeout <= 0 {
		m.mu.Unlock()
		return items
	}
	m.waiters[ch] = struct{}{}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.waiters, ch)
		m.mu.Unlock()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-ch:
			m.mu.Lock()
			items := m.listLocked(WorkPending)
			m.mu.Unlock()
			if len(items) > 0 {
				return items
			}
		case <-m.stopCh:
			return nil
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// Claim marks a pending task as claimed (working) and starts turn tracking.
func (m *Mailbox) Claim(ctx context.Context, taskID a2a.TaskID) (WorkItem, error) {
	e := m.entry(taskID)
	if e == nil {
		return WorkItem{}, ErrWorkNotFound
	}
	res, err := m.sendAction(ctx, e, mailAction{kind: actionClaim})
	return res.item, err
}

// Complete finishes a task with text and optional file paths.
func (m *Mailbox) Complete(ctx context.Context, taskID a2a.TaskID, text string, files []string) error {
	e := m.entry(taskID)
	if e == nil {
		return ErrWorkNotFound
	}
	_, err := m.sendAction(ctx, e, mailAction{kind: actionDone, text: text, files: files})
	return err
}

// Ask transitions a task to input-required with a question for the caller.
func (m *Mailbox) Ask(ctx context.Context, taskID a2a.TaskID, question string) error {
	e := m.entry(taskID)
	if e == nil {
		return ErrWorkNotFound
	}
	_, err := m.sendAction(ctx, e, mailAction{kind: actionAsk, text: question})
	return err
}

// Fail terminates a task in failed state with a reason.
func (m *Mailbox) Fail(ctx context.Context, taskID a2a.TaskID, reason string) error {
	e := m.entry(taskID)
	if e == nil {
		return ErrWorkNotFound
	}
	_, err := m.sendAction(ctx, e, mailAction{kind: actionFail, text: reason})
	return err
}

func (m *Mailbox) entry(taskID a2a.TaskID) *mailEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.items[taskID]
}

func (m *Mailbox) sendAction(ctx context.Context, e *mailEntry, act mailAction) (mailResult, error) {
	act.resp = make(chan mailResult, 1)
	select {
	case e.ch <- act:
	case <-e.done:
		return mailResult{}, ErrWorkNotFound
	case <-m.stopCh:
		return mailResult{}, errors.New("허브가 종료 중입니다")
	case <-ctx.Done():
		return mailResult{}, ctx.Err()
	}
	select {
	case res := <-act.resp:
		return res, res.err
	case <-e.done:
		return mailResult{}, nil
	case <-ctx.Done():
		return mailResult{}, ctx.Err()
	}
}

func (m *Mailbox) notifyLocked() {
	for ch := range m.waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Mailbox) extractIncomingFiles(ec *a2asrv.ExecutorContext, remote bool, workDir string) []string {
	if ec.Message == nil {
		return nil
	}
	var out []string
	var inDir string
	if remote && workDir != "" {
		inDir = filepath.Join(workDir, "in")
	} else if m.filesDir != "" {
		inDir = filepath.Join(m.filesDir, "in", SafeName(string(ec.TaskID)))
	}
	for i, p := range ec.Message.Parts {
		switch c := p.Content.(type) {
		case a2a.Raw:
			if inDir == "" {
				continue
			}
			path, err := saveRawFile(inDir, i, p, c)
			if err != nil {
				m.log.Warn("첨부 파일 저장 실패", "task", ec.TaskID, "err", err)
				continue
			}
			out = append(out, path)
		case a2a.URL:
			if remote {
				continue
			}
			if pu, err := url.Parse(string(c)); err == nil && pu.Scheme == "file" {
				out = append(out, pu.Path)
			}
		}
	}
	return out
}

func saveRawFile(dir string, i int, part *a2a.Part, raw []byte) (string, error) {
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

func buildResultParts(text string, files []string, remote bool) ([]*a2a.Part, error) {
	var parts []*a2a.Part
	if text != "" {
		parts = append(parts, a2a.NewTextPart(text))
	}
	var total int64
	for _, f := range files {
		if !filepath.IsAbs(f) {
			return nil, fmt.Errorf("파일 경로는 절대 경로여야 합니다: %s", f)
		}
		fi, err := os.Stat(f)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("파일을 읽을 수 없습니다: %s", f)
		}
		media := mime.TypeByExtension(filepath.Ext(f))
		if media == "" {
			media = "application/octet-stream"
		}
		if remote {
			total += fi.Size()
			if total > MaxResultBytes {
				return nil, fmt.Errorf("결과 파일이 너무 큽니다 (%d MB 이하)", MaxResultBytes>>20)
			}
			b, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			p := a2a.NewRawPart(b)
			p.Filename = filepath.Base(f)
			p.MediaType = media
			parts = append(parts, p)
		} else {
			u := (&url.URL{Scheme: "file", Path: filepath.Clean(f)}).String()
			p := a2a.NewFileURLPart(a2a.URL(u), media)
			p.Filename = filepath.Base(f)
			parts = append(parts, p)
		}
	}
	return parts, nil
}

func metaString(m *a2a.Message, key string) string {
	if m == nil || m.Metadata == nil {
		return ""
	}
	s, _ := m.Metadata[key].(string)
	return s
}

func isRemoteSender(sender string) bool {
	return sender == "anonymous" || strings.HasPrefix(sender, "hub:")
}
