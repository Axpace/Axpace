// Package store keeps the hub's state in one SQLite file (~/.axpace/axpace.db):
// A2A tasks of every agent, peer catalog, approvals, proposals and ledger entries.
package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const schema = `
CREATE TABLE IF NOT EXISTS tasks (
	id         TEXT PRIMARY KEY,
	agent      TEXT NOT NULL,
	context_id TEXT NOT NULL,
	state      TEXT NOT NULL,
	version    INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	data       BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS tasks_agent_updated ON tasks(agent, updated_at DESC);
CREATE INDEX IF NOT EXISTS tasks_state ON tasks(state);
CREATE TABLE IF NOT EXISTS cli_sessions (
	space      TEXT NOT NULL,
	context_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (space, context_id)
);
`

// DB is the hub's database.
type DB struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (and creates if needed) the database at path.
func Open(path string) (*DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	// One writer at a time is plenty for a personal hub and avoids SQLITE_BUSY between our own connections.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &DB{db: db, now: time.Now}, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// Tasks returns the task store of one space.
func (d *DB) Tasks(space string) taskstore.Store { return &tasks{d: d, agent: space} }

// Sessions returns the CLI session store (A2A contextId → native CLI session/thread ID) of one space.
func (d *DB) Sessions(space string) *SessionStore { return &SessionStore{d: d, space: space} }

// SessionStore persists native CLI session IDs (Claude session_id, Codex thread_id) per conversation.
type SessionStore struct {
	d     *DB
	space string
}

// Get returns the CLI session ID stored for contextID, if any.
func (s *SessionStore) Get(ctx context.Context, contextID string) (string, bool, error) {
	if contextID == "" {
		return "", false, nil
	}
	var id string
	err := s.d.db.QueryRowContext(ctx, `SELECT session_id FROM cli_sessions WHERE space = ? AND context_id = ?`,
		s.space, contextID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil && id != "", err
}

// Put records the CLI session ID for contextID.
func (s *SessionStore) Put(ctx context.Context, contextID, sessionID string) error {
	if contextID == "" || sessionID == "" {
		return nil
	}
	_, err := s.d.db.ExecContext(ctx,
		`INSERT INTO cli_sessions (space, context_id, session_id, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(space, context_id) DO UPDATE SET session_id = excluded.session_id, updated_at = excluded.updated_at`,
		s.space, contextID, sessionID, s.d.now().UnixNano())
	return err
}

// AgentTask is a task with the agent that runs it.
type AgentTask struct {
	Agent string
	Task  *a2a.Task
}

// Query selects tasks across agents. Zero values match everything.
type Query struct {
	Agent string
	State a2a.TaskState
	Limit int
}

// Find lists tasks, most recently updated first.
func (d *DB) Find(ctx context.Context, q Query) ([]AgentTask, error) {
	sqlq := `SELECT agent, data FROM tasks WHERE 1=1`
	var args []any
	if q.Agent != "" {
		sqlq += ` AND agent = ?`
		args = append(args, q.Agent)
	}
	if q.State != a2a.TaskStateUnspecified {
		sqlq += ` AND state = ?`
		args = append(args, string(q.State))
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	sqlq += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, q.Limit)
	rows, err := d.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentTask
	for rows.Next() {
		var at AgentTask
		var data []byte
		if err := rows.Scan(&at.Agent, &data); err != nil {
			return nil, err
		}
		if at.Task, err = decode(data); err != nil {
			return nil, err
		}
		out = append(out, at)
	}
	return out, rows.Err()
}

// Get returns a task of any agent.
func (d *DB) Get(ctx context.Context, id a2a.TaskID) (AgentTask, error) {
	var at AgentTask
	var data []byte
	err := d.db.QueryRowContext(ctx, `SELECT agent, data FROM tasks WHERE id = ?`, string(id)).Scan(&at.Agent, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return at, a2a.ErrTaskNotFound
	}
	if err != nil {
		return at, err
	}
	at.Task, err = decode(data)
	return at, err
}

// Unfinished returns all non-terminal tasks (submitted, working, input-required, auth-required),
// ordered oldest first, so the hub can recover them on startup.
func (d *DB) Unfinished(ctx context.Context) ([]AgentTask, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT agent, data FROM tasks WHERE state IN (?, ?, ?, ?) ORDER BY created_at ASC, id ASC`,
		string(a2a.TaskStateSubmitted), string(a2a.TaskStateWorking),
		string(a2a.TaskStateInputRequired), string(a2a.TaskStateAuthRequired))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentTask
	for rows.Next() {
		var at AgentTask
		var data []byte
		if err := rows.Scan(&at.Agent, &data); err != nil {
			return nil, err
		}
		if at.Task, err = decode(data); err != nil {
			return nil, err
		}
		out = append(out, at)
	}
	return out, rows.Err()
}

// SetTaskStatus updates a task's status (and appends optional artifacts) directly in SQLite.
// Used when recovering tasks across a hub restart where no live a2asrv Execute stream exists.
func (d *DB) SetTaskStatus(ctx context.Context, agent string, id a2a.TaskID, state a2a.TaskState, text string, artifacts ...*a2a.Artifact) error {
	return d.SetTaskStatusWithMeta(ctx, agent, id, state, text, nil, artifacts...)
}

// SetTaskStatusWithMeta updates a task's status, optional message metadata, and artifacts directly in SQLite.
func (d *DB) SetTaskStatusWithMeta(ctx context.Context, agent string, id a2a.TaskID, state a2a.TaskState, text string, meta map[string]any, artifacts ...*a2a.Artifact) error {
	ts := d.Tasks(agent)
	for range 3 {
		cur, err := ts.Get(ctx, id)
		if err != nil {
			return err
		}
		t := *cur.Task
		if len(artifacts) > 0 {
			arts := make([]*a2a.Artifact, len(t.Artifacts), len(t.Artifacts)+len(artifacts))
			copy(arts, t.Artifacts)
			arts = append(arts, artifacts...)
			t.Artifacts = arts
		}
		now := d.now()
		var msg *a2a.Message
		if text != "" || len(meta) > 0 {
			var parts []*a2a.Part
			if text != "" {
				parts = append(parts, a2a.NewTextPart(text))
			}
			msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, &t, parts...)
			for k, v := range meta {
				msg.SetMeta(k, v)
			}
		}
		t.Status = a2a.TaskStatus{State: state, Message: msg, Timestamp: &now}
		_, err = ts.Update(ctx, &taskstore.UpdateRequest{Task: &t, PrevTask: cur.Task, PrevVersion: cur.Version})
		if !errors.Is(err, taskstore.ErrConcurrentModification) {
			return err
		}
	}
	return taskstore.ErrConcurrentModification
}

// FailUnfinished marks tasks that were still running when the hub stopped as failed.
// Their agent processes are gone, so nobody would ever finish them. It returns how many it changed.
func (d *DB) FailUnfinished(ctx context.Context, reason string) (int, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT data FROM tasks WHERE state IN (?, ?, ?, ?)`,
		string(a2a.TaskStateSubmitted), string(a2a.TaskStateWorking),
		string(a2a.TaskStateInputRequired), string(a2a.TaskStateAuthRequired))
	if err != nil {
		return 0, err
	}
	var stale []*a2a.Task
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return 0, err
		}
		t, err := decode(data)
		if err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, t := range stale {
		now := d.now()
		msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, t, a2a.NewTextPart(reason))
		t.Status = a2a.TaskStatus{State: a2a.TaskStateFailed, Message: msg, Timestamp: &now}
		data, err := json.Marshal(t)
		if err != nil {
			return 0, err
		}
		if _, err := d.db.ExecContext(ctx, `UPDATE tasks SET state = ?, version = version + 1, updated_at = ?, data = ? WHERE id = ?`,
			string(t.Status.State), now.UnixNano(), data, string(t.ID)); err != nil {
			return 0, err
		}
	}
	return len(stale), nil
}

func decode(data []byte) (*a2a.Task, error) {
	var t a2a.Task
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("저장된 작업을 읽을 수 없습니다: %w", err)
	}
	return &t, nil
}

// --- taskstore.Store ---

type tasks struct {
	d     *DB
	agent string
}

var _ taskstore.Store = (*tasks)(nil)

func (s *tasks) Create(ctx context.Context, task *a2a.Task) (taskstore.TaskVersion, error) {
	if task == nil || task.ID == "" {
		return taskstore.TaskVersionMissing, errors.New("task ID가 비어 있습니다")
	}
	data, err := json.Marshal(task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	now := s.d.now().UnixNano()
	res, err := s.d.db.ExecContext(ctx,
		`INSERT INTO tasks (id, agent, context_id, state, version, updated_at, data, owner, created_at) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		string(task.ID), s.agent, task.ContextID, string(task.Status.State), now, data, ownerOf(task), now)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return taskstore.TaskVersionMissing, taskstore.ErrTaskAlreadyExists
	}
	return 1, nil
}

func (s *tasks) Update(ctx context.Context, req *taskstore.UpdateRequest) (taskstore.TaskVersion, error) {
	task := req.Task
	data, err := json.Marshal(task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	tx, err := s.d.db.BeginTx(ctx, nil)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	defer tx.Rollback()
	var cur int64
	err = tx.QueryRowContext(ctx, `SELECT version FROM tasks WHERE id = ? AND agent = ?`, string(task.ID), s.agent).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) {
		return taskstore.TaskVersionMissing, a2a.ErrTaskNotFound
	}
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	if req.PrevVersion != taskstore.TaskVersionMissing && taskstore.TaskVersion(cur) != req.PrevVersion {
		return taskstore.TaskVersionMissing, taskstore.ErrConcurrentModification
	}
	next := cur + 1
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET context_id = ?, state = ?, version = ?, updated_at = ?, data = ? WHERE id = ?`,
		task.ContextID, string(task.Status.State), next, s.d.now().UnixNano(), data, string(task.ID)); err != nil {
		return taskstore.TaskVersionMissing, err
	}
	if err := tx.Commit(); err != nil {
		return taskstore.TaskVersionMissing, err
	}
	return taskstore.TaskVersion(next), nil
}

func (s *tasks) Get(ctx context.Context, id a2a.TaskID) (*taskstore.StoredTask, error) {
	var version int64
	var data []byte
	err := s.d.db.QueryRowContext(ctx, `SELECT version, data FROM tasks WHERE id = ? AND agent = ?`, string(id), s.agent).Scan(&version, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, a2a.ErrTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	t, err := decode(data)
	if err != nil {
		return nil, err
	}
	return &taskstore.StoredTask{Task: t, Version: taskstore.TaskVersion(version), User: owner}, nil
}

// owner is what the task store reports as the owner of every task. Who may see a task is decided
// by the hub (an outside hub only sees the tasks it created, see Owner), not by the SDK.
const owner = "hub"

// MetaFrom is the message metadata key with the caller (same as executor.MetaFrom).
const MetaFrom = "axpace/from"

// ownerOf is who created a task: the caller recorded on its first message.
func ownerOf(t *a2a.Task) string {
	if len(t.History) == 0 || t.History[0].Metadata == nil {
		return ""
	}
	s, _ := t.History[0].Metadata[MetaFrom].(string)
	return s
}

func (s *tasks) List(ctx context.Context, req *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	pageSize := req.PageSize
	if pageSize == 0 {
		pageSize = 50
	}
	if pageSize < 1 || pageSize > 100 {
		return nil, fmt.Errorf("page size must be between 1 and 100 inclusive, got %d: %w", pageSize, a2a.ErrInvalidRequest)
	}
	offset := 0
	if req.PageToken != "" {
		b, err := base64.URLEncoding.DecodeString(req.PageToken)
		if err != nil {
			return nil, a2a.ErrParseError
		}
		if offset, err = strconv.Atoi(string(b)); err != nil || offset < 0 {
			return nil, a2a.ErrParseError
		}
	}

	where := ` WHERE agent = ?`
	args := []any{s.agent}
	if req.ContextID != "" {
		where += ` AND context_id = ?`
		args = append(args, req.ContextID)
	}
	if req.Status != a2a.TaskStateUnspecified {
		where += ` AND state = ?`
		args = append(args, string(req.Status))
	}
	var total int
	if err := s.d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := s.d.db.QueryContext(ctx, `SELECT data FROM tasks`+where+` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, pageSize, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	historyLength := 100
	if req.HistoryLength != nil {
		historyLength = *req.HistoryLength
	}
	out := []*a2a.Task{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		t, err := decode(data)
		if err != nil {
			return nil, err
		}
		if req.StatusTimestampAfter != nil && t.Status.Timestamp != nil && t.Status.Timestamp.Before(*req.StatusTimestampAfter) {
			continue
		}
		if historyLength <= 0 {
			t.History = []*a2a.Message{}
		} else if len(t.History) > historyLength {
			t.History = t.History[len(t.History)-historyLength:]
		}
		if !req.IncludeArtifacts {
			t.Artifacts = nil
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	next := ""
	if offset+pageSize < total {
		next = base64.URLEncoding.EncodeToString([]byte(strconv.Itoa(offset + pageSize)))
	}
	return &a2a.ListTasksResponse{Tasks: out, TotalSize: total, PageSize: pageSize, NextPageToken: next}, nil
}
