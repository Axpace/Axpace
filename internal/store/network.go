package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// Tables of the peer network (step 4): the catalog of other people's agents, blocked hubs,
// outgoing requests waiting for the user's choice (proposals), incoming requests waiting for
// approval, links between local and remote tasks, ratings and the credit ledger (amounts are 0 for now).
const networkSchema = `
CREATE TABLE IF NOT EXISTS peers (
	name         TEXT PRIMARY KEY,
	url          TEXT NOT NULL,
	hub_id       TEXT NOT NULL,
	hub_name     TEXT NOT NULL DEFAULT '',
	added_at     INTEGER NOT NULL,
	refreshed_at INTEGER NOT NULL,
	error        TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS peer_agents (
	peer TEXT NOT NULL,
	name TEXT NOT NULL,
	url  TEXT NOT NULL,
	card BLOB NOT NULL,
	PRIMARY KEY (peer, name)
);
CREATE TABLE IF NOT EXISTS blocked (
	hub_id TEXT PRIMARY KEY,
	at     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS proposals (
	id         TEXT PRIMARY KEY,
	status     TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	data       BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS proposals_status ON proposals(status);
CREATE TABLE IF NOT EXISTS approvals (
	task_id    TEXT PRIMARY KEY,
	agent      TEXT NOT NULL,
	sender     TEXT NOT NULL,
	status     TEXT NOT NULL,
	reason     TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS approvals_sender ON approvals(agent, sender, created_at);
CREATE TABLE IF NOT EXISTS remote_links (
	local_task     TEXT PRIMARY KEY,
	local_context  TEXT NOT NULL,
	peer_agent     TEXT NOT NULL,
	remote_task    TEXT NOT NULL,
	remote_context TEXT NOT NULL,
	push_token     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS remote_links_context ON remote_links(peer_agent, local_context);
CREATE TABLE IF NOT EXISTS push_configs (
	agent      TEXT NOT NULL,
	task_id    TEXT NOT NULL,
	config_id  TEXT NOT NULL,
	data       BLOB NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (agent, task_id, config_id)
);
CREATE TABLE IF NOT EXISTS ratings (
	task_id TEXT PRIMARY KEY,
	agent   TEXT NOT NULL,
	rating  TEXT NOT NULL,
	at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS ledger (
	task_id   TEXT PRIMARY KEY,
	direction TEXT NOT NULL,
	peer_hub  TEXT NOT NULL,
	agent     TEXT NOT NULL,
	credits   INTEGER NOT NULL,
	at        INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS receipts (
	task_id    TEXT PRIMARY KEY,
	local_task TEXT NOT NULL,
	amount     INTEGER NOT NULL,
	settled    INTEGER NOT NULL DEFAULT 0,
	data       BLOB NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS receipts_local ON receipts(local_task);
`

// migrate adds what newer versions need to a database made by an older one.
func migrate(db *sql.DB) error {
	cols := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(tasks)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	rows.Close()
	if !cols["owner"] {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN owner TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !cols["created_at"] {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE tasks SET created_at = updated_at`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS tasks_context ON tasks(agent, context_id)`); err != nil {
		return err
	}
	if _, err := db.Exec(networkSchema); err != nil {
		return err
	}
	return migratePushToken(db)
}

func migratePushToken(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(remote_links)`)
	if err != nil {
		return err
	}
	hasPush := false
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "push_token" {
			hasPush = true
		}
	}
	rows.Close()
	if !hasPush {
		if _, err := db.Exec(`ALTER TABLE remote_links ADD COLUMN push_token TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

// --- task ownership ---

// Owner returns who created a task of an agent (e.g. hub:7f3a..., local:me), or ErrTaskNotFound.
func (d *DB) Owner(ctx context.Context, agent string, id a2a.TaskID) (string, error) {
	var o string
	err := d.db.QueryRowContext(ctx, `SELECT owner FROM tasks WHERE id = ? AND agent = ?`, string(id), agent).Scan(&o)
	if errors.Is(err, sql.ErrNoRows) {
		return "", a2a.ErrTaskNotFound
	}
	return o, err
}

// ContextOwners lists who created tasks in a conversation of an agent.
func (d *DB) ContextOwners(ctx context.Context, agent, contextID string) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT owner FROM tasks WHERE agent = ? AND context_id = ?`, agent, contextID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// --- catalog ---

// Peer is another person's hub (or a plain A2A agent) in the catalog.
type Peer struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	HubID       string    `json:"hubId"` // empty for a plain A2A agent without a hub signature
	HubName     string    `json:"hubName,omitempty"`
	AddedAt     time.Time `json:"addedAt"`
	RefreshedAt time.Time `json:"refreshedAt"`
	// Error is why the last refresh failed; such peers are left out of find.
	Error   string      `json:"error,omitempty"`
	Blocked bool        `json:"blocked,omitempty"`
	Agents  []PeerAgent `json:"agents,omitempty"`
}

// PeerAgent is one agent of a peer, with its card as received.
type PeerAgent struct {
	Peer string          `json:"peer"`
	Name string          `json:"name"`
	URL  string          `json:"url"`
	Card json.RawMessage `json:"card"`
}

// Ref is how the user names the agent: peer/agent.
func (a PeerAgent) Ref() string { return a.Peer + "/" + a.Name }

// PutPeer adds or replaces a peer and its agents.
func (d *DB) PutPeer(ctx context.Context, p Peer) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := d.now().UnixNano()
	added := now
	if !p.AddedAt.IsZero() {
		added = p.AddedAt.UnixNano()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO peers (name, url, hub_id, hub_name, added_at, refreshed_at, error) VALUES (?, ?, ?, ?, ?, ?, '')
		ON CONFLICT(name) DO UPDATE SET url = excluded.url, hub_id = excluded.hub_id, hub_name = excluded.hub_name,
		refreshed_at = excluded.refreshed_at, error = ''`, p.Name, p.URL, p.HubID, p.HubName, added, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM peer_agents WHERE peer = ?`, p.Name); err != nil {
		return err
	}
	for _, a := range p.Agents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO peer_agents (peer, name, url, card) VALUES (?, ?, ?, ?)`,
			p.Name, a.Name, a.URL, []byte(a.Card)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetPeerError records why refreshing a peer failed.
func (d *DB) SetPeerError(ctx context.Context, name, msg string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE peers SET error = ?, refreshed_at = ? WHERE name = ?`, msg, d.now().UnixNano(), name)
	return err
}

// ErrNoPeer is returned for an unknown peer or peer agent.
var ErrNoPeer = errors.New("카탈로그에 없는 피어입니다")

// Peers lists the catalog with each peer's agents.
func (d *DB) Peers(ctx context.Context) ([]Peer, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT p.name, p.url, p.hub_id, p.hub_name, p.added_at, p.refreshed_at, p.error,
		EXISTS(SELECT 1 FROM blocked b WHERE b.hub_id = p.hub_id AND p.hub_id != '') FROM peers p ORDER BY p.name`)
	if err != nil {
		return nil, err
	}
	var out []Peer
	for rows.Next() {
		var p Peer
		var added, refreshed int64
		if err := rows.Scan(&p.Name, &p.URL, &p.HubID, &p.HubName, &added, &refreshed, &p.Error, &p.Blocked); err != nil {
			rows.Close()
			return nil, err
		}
		p.AddedAt, p.RefreshedAt = time.Unix(0, added), time.Unix(0, refreshed)
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Agents, err = d.peerAgents(ctx, out[i].Name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Peer returns one peer with its agents.
func (d *DB) Peer(ctx context.Context, name string) (Peer, error) {
	all, err := d.Peers(ctx)
	if err != nil {
		return Peer{}, err
	}
	for _, p := range all {
		if p.Name == name {
			return p, nil
		}
	}
	return Peer{}, ErrNoPeer
}

func (d *DB) peerAgents(ctx context.Context, peer string) ([]PeerAgent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT name, url, card FROM peer_agents WHERE peer = ? ORDER BY name`, peer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerAgent{}
	for rows.Next() {
		a := PeerAgent{Peer: peer}
		var card []byte
		if err := rows.Scan(&a.Name, &a.URL, &card); err != nil {
			return nil, err
		}
		a.Card = card
		out = append(out, a)
	}
	return out, rows.Err()
}

// PeerAgent returns the agent ref ("peer/agent") from the catalog with its peer.
func (d *DB) PeerAgent(ctx context.Context, ref string) (Peer, PeerAgent, error) {
	for i := 0; i < len(ref); i++ {
		if ref[i] != '/' {
			continue
		}
		p, err := d.Peer(ctx, ref[:i])
		if err != nil {
			return Peer{}, PeerAgent{}, err
		}
		for _, a := range p.Agents {
			if a.Name == ref[i+1:] {
				return p, a, nil
			}
		}
		return Peer{}, PeerAgent{}, fmt.Errorf("%s에 %s 에이전트가 없습니다: %w", p.Name, ref[i+1:], ErrNoPeer)
	}
	return Peer{}, PeerAgent{}, ErrNoPeer
}

// PeerByURL finds the peer added from url (for pinning the hub ID to the address, like known_hosts).
func (d *DB) PeerByURL(ctx context.Context, url string) (Peer, error) {
	all, err := d.Peers(ctx)
	if err != nil {
		return Peer{}, err
	}
	for _, p := range all {
		if p.URL == url {
			return p, nil
		}
	}
	return Peer{}, ErrNoPeer
}

// RemovePeer deletes a peer and its agents.
func (d *DB) RemovePeer(ctx context.Context, name string) error {
	res, err := d.db.ExecContext(ctx, `DELETE FROM peers WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoPeer
	}
	_, err = d.db.ExecContext(ctx, `DELETE FROM peer_agents WHERE peer = ?`, name)
	return err
}

// Block stops all traffic with a hub, both ways. Unblock undoes it.
func (d *DB) Block(ctx context.Context, hubID string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO blocked (hub_id, at) VALUES (?, ?) ON CONFLICT DO NOTHING`, hubID, d.now().UnixNano())
	return err
}

// Unblock lifts a block.
func (d *DB) Unblock(ctx context.Context, hubID string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM blocked WHERE hub_id = ?`, hubID)
	return err
}

// Blocked reports whether a hub is blocked.
func (d *DB) Blocked(ctx context.Context, hubID string) (bool, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocked WHERE hub_id = ?`, hubID).Scan(&n)
	return n > 0, err
}

// BlockedHubs lists blocked hub IDs.
func (d *DB) BlockedHubs(ctx context.Context) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT hub_id FROM blocked ORDER BY at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// --- proposals: outgoing requests waiting for the user's choice ---

// Proposal statuses.
const (
	ProposalPending  = "pending"
	ProposalSent     = "sent"
	ProposalCanceled = "canceled"
	ProposalFailed   = "failed"
)

// Candidate is one recipient an agent suggests, in its order of preference.
type Candidate struct {
	Agent  string `json:"agent"` // peer/agent
	Reason string `json:"reason,omitempty"`
	// Price is the quoted credit price when the proposal was created.
	Price int `json:"price,omitempty"`
	// URL and HubID are set for an agent found in the central directory and not yet in the
	// catalog: choosing it adds that hub, if it still has this hub ID.
	URL   string `json:"url,omitempty"`
	HubID string `json:"hubId,omitempty"`
}

// Proposal is an outgoing request to another person's agent, waiting for the user to pick the
// recipient and confirm (design §4.2, §4.3). Nothing leaves the hub before that.
type Proposal struct {
	ID string `json:"id"`
	// From is the agent that proposes (empty: the user).
	From string `json:"from,omitempty"`
	// FromContext is the proposing agent's conversation, to link the sent task to its work.
	FromContext string      `json:"fromContext,omitempty"`
	Candidates  []Candidate `json:"candidates"`
	// MaxSpend is the maximum quoted credit price approved across Candidates.
	MaxSpend int    `json:"maxSpend,omitempty"`
	Text     string `json:"text"`
	// Files are absolute paths of files to attach.
	Files     []string `json:"files,omitempty"`
	ContextID string   `json:"contextId,omitempty"`
	// ReplyTo is set when the proposal answers a question of a task already sent (input-required).
	ReplyTo   string    `json:"replyTo,omitempty"`
	Status    string    `json:"status"`
	Chosen    string    `json:"chosen,omitempty"`
	TaskID    string    `json:"taskId,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ErrNoProposal is returned for an unknown proposal.
var ErrNoProposal = errors.New("없는 확인 요청입니다")

// PutProposal creates or updates a proposal.
func (d *DB) PutProposal(ctx context.Context, p *Proposal) error {
	now := d.now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = d.db.ExecContext(ctx, `INSERT INTO proposals (id, status, created_at, updated_at, data) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, updated_at = excluded.updated_at, data = excluded.data`,
		p.ID, p.Status, p.CreatedAt.UnixNano(), now.UnixNano(), data)
	return err
}

// Proposal returns one proposal.
func (d *DB) Proposal(ctx context.Context, id string) (*Proposal, error) {
	var data []byte
	err := d.db.QueryRowContext(ctx, `SELECT data FROM proposals WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoProposal
	}
	if err != nil {
		return nil, err
	}
	var p Proposal
	return &p, json.Unmarshal(data, &p)
}

// Proposals lists proposals with a status (all if empty), oldest first.
func (d *DB) Proposals(ctx context.Context, status string) ([]*Proposal, error) {
	q, args := `SELECT data FROM proposals`, []any{}
	if status != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	rows, err := d.db.QueryContext(ctx, q+` ORDER BY created_at LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Proposal{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var p Proposal
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

// ClaimProposal moves a pending proposal to sent with the chosen recipient, once: a second claim fails.
func (d *DB) ClaimProposal(ctx context.Context, id, chosen string) (*Proposal, error) {
	p, err := d.Proposal(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status != ProposalPending {
		return nil, fmt.Errorf("이미 처리된 확인 요청입니다 (%s)", p.Status)
	}
	p.Status, p.Chosen = ProposalSent, chosen
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	res, err := d.db.ExecContext(ctx, `UPDATE proposals SET status = ?, updated_at = ?, data = ? WHERE id = ? AND status = ?`,
		ProposalSent, d.now().UnixNano(), data, id, ProposalPending)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("이미 처리된 확인 요청입니다")
	}
	return p, nil
}

// --- approvals: incoming requests from other people ---

// Approval statuses.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalAuto     = "auto"
	ApprovalRejected = "rejected"
)

// Approval is the record of an incoming request to a published agent.
type Approval struct {
	TaskID    string    `json:"taskId"`
	Agent     string    `json:"agent"`
	Sender    string    `json:"sender"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// PutApproval records or updates an incoming request.
func (d *DB) PutApproval(ctx context.Context, a Approval) error {
	now := d.now().UnixNano()
	_, err := d.db.ExecContext(ctx, `INSERT INTO approvals (task_id, agent, sender, status, reason, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET status = excluded.status, reason = excluded.reason, updated_at = excluded.updated_at`,
		a.TaskID, a.Agent, a.Sender, a.Status, a.Reason, now, now)
	return err
}

// GetApproval returns the record of an incoming request.
func (d *DB) GetApproval(ctx context.Context, taskID string) (Approval, error) {
	var a Approval
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT task_id, agent, sender, status, reason, created_at FROM approvals WHERE task_id = ?`, taskID).
		Scan(&a.TaskID, &a.Agent, &a.Sender, &a.Status, &a.Reason, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return a, a2a.ErrTaskNotFound
	}
	a.CreatedAt = time.Unix(0, at)
	return a, err
}

// CountRequests counts the requests a sender made to an agent since a time, rejected ones excluded.
func (d *DB) CountRequests(ctx context.Context, agent, sender string, since time.Time) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE agent = ? AND sender = ? AND created_at >= ? AND status != ?`,
		agent, sender, since.UnixNano(), ApprovalRejected).Scan(&n)
	return n, err
}

// PendingApprovals lists incoming requests waiting for the user.
func (d *DB) PendingApprovals(ctx context.Context) ([]Approval, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT task_id, agent, sender, status, reason, created_at FROM approvals WHERE status = ? ORDER BY created_at`, ApprovalPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		var a Approval
		var at int64
		if err := rows.Scan(&a.TaskID, &a.Agent, &a.Sender, &a.Status, &a.Reason, &at); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(0, at)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ExpirePendingApprovals marks requests that waited for approval when the hub stopped as rejected:
// their tasks were failed by FailUnfinished.
func (d *DB) ExpirePendingApprovals(ctx context.Context, reason string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE approvals SET status = ?, reason = ?, updated_at = ? WHERE status = ?`,
		ApprovalRejected, reason, d.now().UnixNano(), ApprovalPending)
	return err
}

// --- links between a local task and the task on another person's hub ---

// RemoteLink ties a local task to a remote A2A task (peer or remote-a2a space).
type RemoteLink struct {
	LocalTask     string
	LocalContext  string
	PeerAgent     string
	RemoteTask    string
	RemoteContext string
	PushToken     string
}

// PutLink records a link.
func (d *DB) PutLink(ctx context.Context, l RemoteLink) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO remote_links (local_task, local_context, peer_agent, remote_task, remote_context, push_token) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(local_task) DO UPDATE SET remote_task = excluded.remote_task, remote_context = excluded.remote_context,
		push_token = CASE WHEN excluded.push_token != '' THEN excluded.push_token ELSE remote_links.push_token END`,
		l.LocalTask, l.LocalContext, l.PeerAgent, l.RemoteTask, l.RemoteContext, l.PushToken)
	return err
}

// Link returns the link of a local task, if any.
func (d *DB) Link(ctx context.Context, localTask string) (RemoteLink, bool, error) {
	l := RemoteLink{LocalTask: localTask}
	err := d.db.QueryRowContext(ctx, `SELECT local_context, peer_agent, remote_task, remote_context, push_token FROM remote_links WHERE local_task = ?`, localTask).
		Scan(&l.LocalContext, &l.PeerAgent, &l.RemoteTask, &l.RemoteContext, &l.PushToken)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	return l, err == nil, err
}

// RemoteContext returns the other hub's conversation ID that a local conversation with a peer agent maps to.
func (d *DB) RemoteContext(ctx context.Context, peerAgent, localContext string) (string, error) {
	var rc string
	err := d.db.QueryRowContext(ctx, `SELECT remote_context FROM remote_links WHERE peer_agent = ? AND local_context = ? LIMIT 1`,
		peerAgent, localContext).Scan(&rc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return rc, err
}

// --- ratings and ledger ---

// Rate records the user's rating (good or bad) of a finished task.
func (d *DB) Rate(ctx context.Context, taskID, agent, rating string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO ratings (task_id, agent, rating, at) VALUES (?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET rating = excluded.rating, at = excluded.at`, taskID, agent, rating, d.now().UnixNano())
	return err
}

// Ratings counts good and bad ratings per agent.
func (d *DB) Ratings(ctx context.Context) (map[string][2]int, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT agent, rating, COUNT(*) FROM ratings GROUP BY agent, rating`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]int{}
	for rows.Next() {
		var agent, rating string
		var n int
		if err := rows.Scan(&agent, &rating, &n); err != nil {
			return nil, err
		}
		c := out[agent]
		if rating == "good" {
			c[0] += n
		} else {
			c[1] += n
		}
		out[agent] = c
	}
	return out, rows.Err()
}

// Ledger directions.
const (
	LedgerIn  = "in"  // another hub asked one of my agents
	LedgerOut = "out" // I asked another hub's agent
)

// Record adds or updates a ledger entry.
func (d *DB) Record(ctx context.Context, taskID, direction, peerHub, agent string, credits int) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO ledger (task_id, direction, peer_hub, agent, credits, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET credits = excluded.credits`, taskID, direction, peerHub, agent, credits, d.now().UnixNano())
	return err
}

// LedgerEntry reads a previously recorded ledger entry for taskID.
func (d *DB) LedgerEntry(ctx context.Context, taskID string) (direction, peerHub string, credits int, ok bool, err error) {
	err = d.db.QueryRowContext(ctx, `SELECT direction, peer_hub, credits FROM ledger WHERE task_id = ?`, taskID).
		Scan(&direction, &peerHub, &credits)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", 0, false, nil
	}
	return direction, peerHub, credits, err == nil, err
}

// StoredReceipt is a dual-signed settlement receipt stored locally on the hub.
type StoredReceipt struct {
	TaskID    string          `json:"taskId"`
	LocalTask string          `json:"localTask"`
	Amount    int64           `json:"amount"`
	Settled   bool            `json:"settled"`
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// PutReceipt saves a receipt, refusing to overwrite an already-settled receipt or one from another local task.
func (d *DB) PutReceipt(ctx context.Context, r StoredReceipt) error {
	var existingLocal string
	var existingSettled int
	err := d.db.QueryRowContext(ctx, `SELECT local_task, settled FROM receipts WHERE task_id = ?`, r.TaskID).
		Scan(&existingLocal, &existingSettled)
	if err == nil {
		if existingSettled != 0 || (existingLocal != "" && existingLocal != r.LocalTask) {
			return errors.New("이미 저장되었거나 정산된 영수증과 충돌합니다")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	settled := 0
	if r.Settled {
		settled = 1
	}
	_, err = d.db.ExecContext(ctx, `INSERT INTO receipts (task_id, local_task, amount, settled, data, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET settled = MAX(receipts.settled, excluded.settled), data = excluded.data, updated_at = excluded.updated_at`,
		r.TaskID, r.LocalTask, r.Amount, settled, []byte(r.Data), d.now().UnixNano())
	return err
}

// MarkReceiptSettled marks a stored receipt as settled on the central ledger.
func (d *DB) MarkReceiptSettled(ctx context.Context, taskID string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE receipts SET settled = 1, updated_at = ? WHERE task_id = ?`, d.now().UnixNano(), taskID)
	return err
}

// ReceiptByTask looks up a stored receipt by either remote task_id or local_task.
func (d *DB) ReceiptByTask(ctx context.Context, id string) (StoredReceipt, bool, error) {
	var r StoredReceipt
	var settled int
	var at int64
	var data []byte
	err := d.db.QueryRowContext(ctx, `SELECT task_id, local_task, amount, settled, data, updated_at FROM receipts WHERE task_id = ? OR local_task = ? LIMIT 1`, id, id).
		Scan(&r.TaskID, &r.LocalTask, &r.Amount, &settled, &data, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	r.Settled = settled != 0
	r.Data = data
	r.UpdatedAt = time.Unix(0, at)
	return r, err == nil, err
}

// UnsettledReceipts lists receipts not yet settled on the central ledger.
func (d *DB) UnsettledReceipts(ctx context.Context) ([]StoredReceipt, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT task_id, local_task, amount, settled, data, updated_at FROM receipts WHERE settled = 0 ORDER BY updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredReceipt
	for rows.Next() {
		var r StoredReceipt
		var settled int
		var at int64
		var data []byte
		if err := rows.Scan(&r.TaskID, &r.LocalTask, &r.Amount, &settled, &data, &at); err != nil {
			return nil, err
		}
		r.Settled = settled != 0
		r.Data = data
		r.UpdatedAt = time.Unix(0, at)
		out = append(out, r)
	}
	return out, rows.Err()
}
