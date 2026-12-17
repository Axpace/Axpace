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

// InlineAttachment is a file supplied directly in memory (e.g. from a remote-bridge MCP connector).
type InlineAttachment struct {
	Name      string
	MediaType string
	Data      []byte
}

// WorkItem describes a task waiting for, or being processed by, a mailbox/remote-bridge/human space.
type WorkItem struct {
	TaskID     string    `json:"taskId"`
	Space      string    `json:"space"`
	Runner     string    `json:"runner,omitempty"`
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
	kind        actionKind
	text        string
	files       []string
	attachments []InlineAttachment
	resp        chan mailResult
}

func (a mailAction) reply(item WorkItem, err error) {
	if a.resp != nil {
		a.resp <- mailResult{item: item, err: err}
	}
}

type mailEntry struct {
	item      WorkItem
	ch        chan mailAction
	done      chan struct{}
	recovered bool
	task      *a2a.Task
	endTurn   func()
}

// Mailbox queues incoming A2A requests for a local agent running in its own session.
// Instead of spawning an external adapter process, the agent pulls work via `axpace work`
// or the Axpace MCP tools, processes it in its working directory, and submits the result.
type Mailbox struct {
	agent     string
	runner    string
	cwd       string
	workSpace *WorkSpace
	filesDir  string
	turn      func(context.Context, *a2asrv.ExecutorContext) func()
	persist   func(ctx context.Context, taskID a2a.TaskID, state a2a.TaskState, text string, artifacts []*a2a.Artifact) error
	outFiles  func(contextID string) []*a2a.Artifact
	log       *slog.Logger

	mu       sync.Mutex
	items    map[a2a.TaskID]*mailEntry
	waiters  map[chan struct{}]struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
}

var _ a2asrv.AgentExecutor = (*Mailbox)(nil)

// NewMailbox creates a mailbox executor for a space.
func NewMailbox(space config.Space, d Deps) *Mailbox {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Mailbox{
		agent:     space.Name,
		runner:    space.Runner,
		cwd:       space.Cwd,
		workSpace: d.WorkSpace,
		filesDir:  d.FilesDir,
		turn:      d.Turn,
		persist:   d.Persist,
		outFiles:  d.OutFiles,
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
				Space:      m.agent,
				Runner:     m.runner,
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
					parts, err := buildResultParts(act.text, act.files, act.attachments, remote)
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
	var end func()
	if e != nil && e.recovered {
		delete(m.items, ec.TaskID)
		end = e.endTurn
		e.endTurn = nil
		e = nil
	}
	m.mu.Unlock()
	if end != nil {
		end()
	}
	if e != nil {
		_, _ = m.sendAction(ctx, e, mailAction{kind: actionCancel})
	}
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// Restore puts an unfinished task loaded from SQLite (after a hub restart or late approval) back
// into the mailbox so the agent can watch, claim and finish it without losing state.
func (m *Mailbox) Restore(task *a2a.Task) error {
	if task == nil || task.ID == "" {
		return errors.New("복구할 작업이 비어 있습니다")
	}
	var firstMsg, lastUser *a2a.Message
	if len(task.History) > 0 {
		firstMsg = task.History[0]
		for i := len(task.History) - 1; i >= 0; i-- {
			if task.History[i].Role == a2a.MessageRoleUser {
				lastUser = task.History[i]
				break
			}
		}
	}
	if lastUser == nil {
		lastUser = firstMsg
	}
	from := metaString(firstMsg, MetaFrom)
	remote := isRemoteSender(from)
	workDir := m.cwd
	outDir := ""
	if remote && m.workSpace != nil {
		dir, err := m.workSpace.Dir(task.ContextID)
		if err != nil {
			return err
		}
		workDir = dir
		outDir = filepath.Join(dir, OutDir)
	}
	created := time.Now()
	if task.Status.Timestamp != nil {
		created = *task.Status.Timestamp
	}
	ec := &a2asrv.ExecutorContext{TaskID: task.ID, ContextID: task.ContextID, Message: lastUser}
	files := m.extractIncomingFiles(ec, remote, workDir)
	entry := &mailEntry{
		item: WorkItem{
			TaskID:     string(task.ID),
			Space:      m.agent,
			Runner:     m.runner,
			ContextID:  task.ContextID,
			From:       from,
			ParentTask: metaString(firstMsg, MetaParentTask),
			Hops:       Hops(firstMsg),
			Remote:     remote,
			Status:     WorkPending,
			Text:       TextOf(lastUser),
			Files:      files,
			WorkDir:    workDir,
			OutDir:     outDir,
			FollowUp:   len(task.History) > 1,
			CreatedAt:  created,
		},
		recovered: true,
		task:      task,
	}
	m.mu.Lock()
	if _, exists := m.items[task.ID]; !exists {
		m.items[task.ID] = entry
		m.notifyLocked()
	}
	m.mu.Unlock()
	return nil
}

// Shutdown wakes all waiting tasks and watchers when the hub stops or the agent is removed.
func (m *Mailbox) Shutdown(context.Context) error {
	m.stopOnce.Do(func() {
		var ends []func()
		m.mu.Lock()
		for _, e := range m.items {
			if e.recovered && e.endTurn != nil {
				ends = append(ends, e.endTurn)
				e.endTurn = nil
			}
		}
		close(m.stopCh)
		m.notifyLocked()
		m.mu.Unlock()
		for _, fn := range ends {
			fn()
		}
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

// Get returns the active WorkItem for taskID, or ErrWorkNotFound.
func (m *Mailbox) Get(taskID a2a.TaskID) (WorkItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[taskID]
	if !ok {
		return WorkItem{}, ErrWorkNotFound
	}
	return e.item, nil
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
	if e.recovered {
		return m.claimRecovered(ctx, e)
	}
	res, err := m.sendAction(ctx, e, mailAction{kind: actionClaim})
	return res.item, err
}

// act applies a terminal or input-required action to a waiting task, using recovered for tasks
// restored after a hub restart (which have no live executor goroutine).
func (m *Mailbox) act(ctx context.Context, taskID a2a.TaskID, action mailAction, recovered func(*mailEntry) error) error {
	e := m.entry(taskID)
	if e == nil {
		return ErrWorkNotFound
	}
	if e.recovered {
		return recovered(e)
	}
	_, err := m.sendAction(ctx, e, action)
	return err
}

// Complete finishes a task with text and optional file paths.
func (m *Mailbox) Complete(ctx context.Context, taskID a2a.TaskID, text string, files []string) error {
	return m.act(ctx, taskID, mailAction{kind: actionDone, text: text, files: files}, func(e *mailEntry) error {
		return m.completeRecovered(ctx, e, text, files, nil)
	})
}

// CompleteInline finishes a task with text and inline binary attachments (used by remote-bridge MCP connectors).
func (m *Mailbox) CompleteInline(ctx context.Context, taskID a2a.TaskID, text string, attachments []InlineAttachment) error {
	return m.act(ctx, taskID, mailAction{kind: actionDone, text: text, attachments: attachments}, func(e *mailEntry) error {
		return m.completeRecovered(ctx, e, text, nil, attachments)
	})
}

// Ask transitions a task to input-required with a question for the caller.
func (m *Mailbox) Ask(ctx context.Context, taskID a2a.TaskID, question string) error {
	return m.act(ctx, taskID, mailAction{kind: actionAsk, text: question}, func(e *mailEntry) error {
		return m.askRecovered(ctx, e, question)
	})
}

// Fail terminates a task in failed state with a reason.
func (m *Mailbox) Fail(ctx context.Context, taskID a2a.TaskID, reason string) error {
	return m.act(ctx, taskID, mailAction{kind: actionFail, text: reason}, func(e *mailEntry) error {
		return m.failRecovered(ctx, e, reason)
	})
}

func (m *Mailbox) claimRecovered(ctx context.Context, e *mailEntry) (WorkItem, error) {
	m.mu.Lock()
	if m.items[e.task.ID] != e {
		m.mu.Unlock()
		return WorkItem{}, ErrWorkNotFound
	}
	if e.item.Status == WorkClaimed {
		cur := e.item
		m.mu.Unlock()
		return cur, errors.New("이미 처리 중인 작업입니다")
	}
	e.item.Status = WorkClaimed
	cur := e.item
	m.mu.Unlock()

	if m.persist != nil {
		if err := m.persist(ctx, e.task.ID, a2a.TaskStateWorking, "", nil); err != nil {
			m.mu.Lock()
			if m.items[e.task.ID] == e {
				e.item.Status = WorkPending
			}
			m.mu.Unlock()
			return WorkItem{}, err
		}
	}
	if m.turn != nil {
		var firstMsg *a2a.Message
		if len(e.task.History) > 0 {
			firstMsg = e.task.History[0]
		}
		end := m.turn(ctx, &a2asrv.ExecutorContext{TaskID: e.task.ID, ContextID: e.task.ContextID, Message: firstMsg})
		m.mu.Lock()
		if m.items[e.task.ID] == e {
			e.endTurn = end
		} else if end != nil {
			m.mu.Unlock()
			end()
			return cur, nil
		}
		m.mu.Unlock()
	}
	return cur, nil
}

func (m *Mailbox) completeRecovered(ctx context.Context, e *mailEntry, text string, files []string, attachments []InlineAttachment) error {
	parts, err := buildResultParts(text, files, attachments, e.item.Remote)
	if err != nil {
		return err
	}
	var arts []*a2a.Artifact
	if len(parts) > 0 {
		arts = append(arts, &a2a.Artifact{ID: a2a.NewArtifactID(), Name: "reply", Parts: parts})
	}
	if e.item.Remote && m.outFiles != nil {
		arts = append(arts, m.outFiles(e.task.ContextID)...)
	}
	if m.persist != nil {
		if err := m.persist(ctx, e.task.ID, a2a.TaskStateCompleted, text, arts); err != nil {
			return err
		}
	}
	m.finishRecovered(e)
	return nil
}

func (m *Mailbox) askRecovered(ctx context.Context, e *mailEntry, question string) error {
	if strings.TrimSpace(question) == "" {
		return errors.New("질문 내용이 비어 있습니다")
	}
	if m.persist != nil {
		if err := m.persist(ctx, e.task.ID, a2a.TaskStateInputRequired, question, nil); err != nil {
			return err
		}
	}
	m.finishRecovered(e)
	return nil
}

func (m *Mailbox) failRecovered(ctx context.Context, e *mailEntry, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "에이전트가 작업을 실패로 보고했습니다"
	}
	if m.persist != nil {
		if err := m.persist(ctx, e.task.ID, a2a.TaskStateFailed, reason, nil); err != nil {
			return err
		}
	}
	m.finishRecovered(e)
	return nil
}

func (m *Mailbox) finishRecovered(e *mailEntry) {
	m.mu.Lock()
	var end func()
	if m.items[e.task.ID] == e {
		delete(m.items, e.task.ID)
		end = e.endTurn
		e.endTurn = nil
	}
	m.mu.Unlock()
	if end != nil {
		end()
	}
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

func rawFileName(i int, part *a2a.Part) string {
	name := filepath.Base(filepath.Clean("/" + part.Filename))
	if name == "/" || name == "." || name == "" {
		name = fmt.Sprintf("file-%d", i+1)
		if exts, _ := mime.ExtensionsByType(part.MediaType); len(exts) > 0 {
			name += exts[0]
		}
	}
	return name
}

func saveRawFile(dir string, i int, part *a2a.Part, raw []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := rawFileName(i, part)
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

// SaveRawFileInRoot writes an attachment under <workDir>/<subDir>/ using os.OpenRoot and O_EXCL
// so a symlink planted inside workDir cannot redirect host file writes outside the sandbox.
func SaveRawFileInRoot(workDir, subDir string, i int, part *a2a.Part, raw []byte) (string, error) {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if fi, err := root.Lstat(subDir); err == nil {
		if !fi.IsDir() {
			return "", fmt.Errorf("%s/%s가 디렉터리가 아닙니다", workDir, subDir)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if merr := root.Mkdir(subDir, 0o700); merr != nil {
			return "", merr
		}
	} else {
		return "", err
	}
	subRoot, err := root.OpenRoot(subDir)
	if err != nil {
		return "", err
	}
	defer subRoot.Close()

	base := rawFileName(i, part)
	candidate := base
	for n := 2; ; n++ {
		f, ferr := subRoot.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(ferr, os.ErrExist) {
			ext := filepath.Ext(base)
			candidate = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(base, ext), n, ext)
			continue
		}
		if ferr != nil {
			return "", ferr
		}
		_, werr := f.Write(raw)
		cerr := f.Close()
		if werr != nil {
			return "", werr
		}
		if cerr != nil {
			return "", cerr
		}
		return filepath.Join(workDir, subDir, candidate), nil
	}
}

func buildResultParts(text string, files []string, attachments []InlineAttachment, remote bool) ([]*a2a.Part, error) {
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
	for i, att := range attachments {
		total += int64(len(att.Data))
		if total > MaxResultBytes {
			return nil, fmt.Errorf("결과 파일이 너무 큽니다 (%d MB 이하)", MaxResultBytes>>20)
		}
		name := filepath.Base(filepath.Clean("/" + att.Name))
		if name == "/" || name == "." || name == "" {
			name = fmt.Sprintf("attachment-%d", i+1)
		}
		media := att.MediaType
		if media == "" {
			media = mime.TypeByExtension(filepath.Ext(name))
		}
		if media == "" {
			media = "application/octet-stream"
		}
		p := a2a.NewRawPart(att.Data)
		p.Filename = name
		p.MediaType = media
		parts = append(parts, p)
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
