package ledger

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/axpace/axpace/internal/identity"
)

// HTTP paths served by the central ledger server.
const (
	BalancePath = "/v1/balance"
	HistoryPath = "/v1/history"
	SettlePath  = "/v1/settle"
	GrantPath   = "/v1/grant"
	HealthPath  = "/healthz"
)

const ledgerSchema = `
CREATE TABLE IF NOT EXISTS accounts (
	hub_id     TEXT PRIMARY KEY,
	balance    INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settled_receipts (
	task_id       TEXT NOT NULL,
	requester_hub TEXT NOT NULL,
	provider_hub  TEXT NOT NULL,
	space         TEXT NOT NULL,
	amount        INTEGER NOT NULL,
	completed_at  INTEGER NOT NULL,
	data          BLOB NOT NULL,
	settled_at    INTEGER NOT NULL,
	PRIMARY KEY (provider_hub, task_id)
);
CREATE TABLE IF NOT EXISTS transfers (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id  TEXT NOT NULL DEFAULT '',
	from_hub TEXT NOT NULL,
	to_hub   TEXT NOT NULL,
	amount   INTEGER NOT NULL,
	kind     TEXT NOT NULL,
	note     TEXT NOT NULL DEFAULT '',
	at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS transfers_from ON transfers(from_hub, at DESC);
CREATE INDEX IF NOT EXISTS transfers_to ON transfers(to_hub, at DESC);
`

// Account is one hub's balance on the central ledger.
type Account struct {
	HubID     string    `json:"hubId"`
	Balance   int64     `json:"balance"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Transfer is one recorded credit movement on the central ledger.
type Transfer struct {
	ID      int64     `json:"id"`
	TaskID  string    `json:"taskId,omitempty"`
	FromHub string    `json:"fromHub"`
	ToHub   string    `json:"toHub"`
	Amount  int64     `json:"amount"`
	Kind    string    `json:"kind"` // grant, settle
	Note    string    `json:"note,omitempty"`
	At      time.Time `json:"at"`
}

// SettleResult is returned by POST /v1/settle.
type SettleResult struct {
	TaskID         string    `json:"taskId"`
	Amount         int64     `json:"amount"`
	AlreadySettled bool      `json:"alreadySettled,omitempty"`
	SettledAt      time.Time `json:"settledAt"`
}

// GrantRequest is the body of POST /v1/grant.
type GrantRequest struct {
	HubID  string `json:"hubId"`
	Amount int64  `json:"amount"`
	Note   string `json:"note,omitempty"`
}

// Server is the SQLite-backed central credit ledger (`axpace credits serve`).
type Server struct {
	URL          string
	InitialGrant int64
	AdminToken   string
	Now          func() time.Time
	Log          *slog.Logger

	db            *sql.DB
	seenMu        sync.Mutex
	seen          map[string]time.Time
	lastSeenSweep time.Time
}

const (
	maxLedgerSeenTokens = 100000
	maxLedgerTokenLen   = 4096
	maxLedgerJTILen     = 128
	ledgerSweepInterval = 60 * time.Second
	maxLedgerClientBody = 5 << 20
)

var errLedgerTooManyTokens = errors.New("원장 서버 토큰 캐시가 가득 찼습니다")

// Open opens or creates the central ledger SQLite database at path.
func Open(path, selfURL string) (*Server, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(ledgerSchema); err != nil {
		db.Close()
		return nil, err
	}
	return &Server{
		URL:  strings.TrimRight(strings.TrimSpace(selfURL), "/"),
		Now:  time.Now,
		Log:  slog.Default(),
		db:   db,
		seen: map[string]time.Time{},
	}, nil
}

// Close closes the ledger database.
func (s *Server) Close() error { return s.db.Close() }

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Handler returns the HTTP handler for the central ledger server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.PingContext(r.Context()); err != nil {
			writeErr(w, http.StatusServiceUnavailable, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "axpace-ledger"})
	})
	mux.HandleFunc("GET "+BalancePath, s.handleBalance)
	mux.HandleFunc("GET "+HistoryPath, s.handleHistory)
	mux.HandleFunc("POST "+SettlePath, s.handleSettle)
	mux.HandleFunc("POST "+GrantPath, s.handleGrant)
	return mux
}

func (s *Server) authenticateHub(r *http.Request) (string, error) {
	want := strings.TrimRight(strings.TrimSpace(s.URL), "/")
	if want == "" {
		return "", errors.New("원장 서버 URL이 설정되지 않았습니다")
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || strings.TrimSpace(tok) == "" {
		return "", errors.New("허브 서명 토큰이 필요합니다")
	}
	if len(tok) > maxLedgerTokenLen {
		return "", errors.New("허브 서명 토큰이 너무 깁니다")
	}
	now := s.now()
	c, err := identity.VerifyToken(tok, func(aud string) bool { return strings.TrimRight(strings.TrimSpace(aud), "/") == want }, now)
	if err != nil {
		return "", err
	}
	if len(c.Jti) > maxLedgerJTILen {
		return "", errors.New("토큰 JTI가 너무 깁니다")
	}
	if !identity.ValidHubID(c.Iss) {
		return "", errors.New("유효하지 않은 허브 ID입니다")
	}
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if s.seen == nil {
		s.seen = map[string]time.Time{}
	}
	if len(s.seen) >= maxLedgerSeenTokens || (len(s.seen) > 1000 && now.Sub(s.lastSeenSweep) >= ledgerSweepInterval) {
		for k, exp := range s.seen {
			if now.After(exp) {
				delete(s.seen, k)
			}
		}
		s.lastSeenSweep = now
	}
	if len(s.seen) >= maxLedgerSeenTokens {
		return "", errLedgerTooManyTokens
	}
	key := c.Iss + "/" + c.Jti
	if _, dup := s.seen[key]; dup {
		return "", errors.New("이미 쓴 토큰입니다")
	}
	s.seen[key] = time.Unix(c.Exp, 0).Add(2 * time.Minute)
	return c.Iss, nil
}

func (s *Server) ensureAccountTx(ctx context.Context, tx *sql.Tx, hubID string) (int64, int64, error) {
	if s.InitialGrant < 0 {
		return 0, 0, errors.New("초기 지급 크레딧은 0 이상이어야 합니다")
	}
	var bal, updated int64
	err := tx.QueryRowContext(ctx, `SELECT balance, updated_at FROM accounts WHERE hub_id = ?`, hubID).Scan(&bal, &updated)
	if err == nil {
		return bal, updated, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, err
	}
	now := s.now().UnixNano()
	if _, err := tx.ExecContext(ctx, `INSERT INTO accounts (hub_id, balance, updated_at) VALUES (?, ?, ?)`, hubID, s.InitialGrant, now); err != nil {
		return 0, 0, err
	}
	if s.InitialGrant > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO transfers (from_hub, to_hub, amount, kind, note, at) VALUES ('system', ?, ?, 'grant', '초기 지급', ?)`,
			hubID, s.InitialGrant, now); err != nil {
			return 0, 0, err
		}
	}
	return s.InitialGrant, now, nil
}

func (s *Server) handleBalance(w http.ResponseWriter, r *http.Request) {
	hubID, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer tx.Rollback()
	bal, updated, err := s.ensureAccountTx(r.Context(), tx, hubID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, Account{HubID: hubID, Balance: bal, UpdatedAt: time.Unix(0, updated)})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	hubID, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	limit := 50
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		limit = min(l, 200)
	}
	rows, err := s.db.QueryContext(r.Context(),
		`SELECT id, task_id, from_hub, to_hub, amount, kind, note, at FROM transfers WHERE from_hub = ? OR to_hub = ? ORDER BY at DESC, id DESC LIMIT ?`,
		hubID, hubID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	out := []Transfer{}
	for rows.Next() {
		var t Transfer
		var at int64
		if err := rows.Scan(&t.ID, &t.TaskID, &t.FromHub, &t.ToHub, &t.Amount, &t.Kind, &t.Note, &at); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		t.At = time.Unix(0, at)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSettle(w http.ResponseWriter, r *http.Request) {
	caller, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	var rcpt Receipt
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&rcpt); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if caller != rcpt.Payload.RequesterHub && caller != rcpt.Payload.ProviderHub {
		writeErr(w, http.StatusForbidden, errors.New("영수증 당사자 허브만 정산을 요청할 수 있습니다"))
		return
	}
	wantURL := strings.TrimRight(strings.TrimSpace(s.URL), "/")
	if wantURL != "" && strings.TrimRight(strings.TrimSpace(rcpt.Payload.LedgerURL), "/") != wantURL {
		writeErr(w, http.StatusBadRequest, errors.New("영수증의 원장 주소(ledgerUrl)가 이 서버와 일치하지 않습니다"))
		return
	}
	if rcpt.Payload.Amount <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("정산 금액은 0보다 커야 합니다"))
		return
	}
	if err := rcpt.VerifyBoth(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, _ := json.Marshal(&rcpt)

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer tx.Rollback()

	var (
		existingReq, existingSpace                   string
		existingAmt, existingCompletedAt, existingAt int64
	)
	err = tx.QueryRowContext(r.Context(),
		`SELECT requester_hub, space, amount, completed_at, settled_at FROM settled_receipts WHERE provider_hub = ? AND task_id = ?`,
		rcpt.Payload.ProviderHub, rcpt.Payload.TaskID,
	).Scan(&existingReq, &existingSpace, &existingAmt, &existingCompletedAt, &existingAt)
	if err == nil {
		if existingReq != rcpt.Payload.RequesterHub ||
			existingSpace != rcpt.Payload.Space ||
			existingAmt != rcpt.Payload.Amount ||
			existingCompletedAt != rcpt.Payload.CompletedAt {
			writeErr(w, http.StatusConflict, errors.New("동일 작업 ID의 정산 영수증 내용이 기존 기록과 다릅니다"))
			return
		}
		writeJSON(w, http.StatusOK, SettleResult{
			TaskID:         rcpt.Payload.TaskID,
			Amount:         existingAmt,
			AlreadySettled: true,
			SettledAt:      time.Unix(0, existingAt),
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	reqBal, _, err := s.ensureAccountTx(r.Context(), tx, rcpt.Payload.RequesterHub)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	provBal, _, err := s.ensureAccountTx(r.Context(), tx, rcpt.Payload.ProviderHub)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if reqBal < rcpt.Payload.Amount {
		writeErr(w, http.StatusPaymentRequired, fmt.Errorf("크레딧 잔액이 부족합니다 (보유: %d, 필요: %d)", reqBal, rcpt.Payload.Amount))
		return
	}
	if rcpt.Payload.Amount > math.MaxInt64-provBal {
		writeErr(w, http.StatusBadRequest, errors.New("제공자 잔액 한도를 초과합니다"))
		return
	}
	now := s.now().UnixNano()
	res, err := tx.ExecContext(r.Context(), `UPDATE accounts SET balance = balance - ?, updated_at = ? WHERE hub_id = ? AND balance >= ?`,
		rcpt.Payload.Amount, now, rcpt.Payload.RequesterHub, rcpt.Payload.Amount)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
		writeErr(w, http.StatusPaymentRequired, errors.New("크레딧 차감에 실패했습니다"))
		return
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE accounts SET balance = balance + ?, updated_at = ? WHERE hub_id = ?`,
		rcpt.Payload.Amount, now, rcpt.Payload.ProviderHub); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO transfers (task_id, from_hub, to_hub, amount, kind, note, at) VALUES (?, ?, ?, ?, 'settle', ?, ?)`,
		rcpt.Payload.TaskID, rcpt.Payload.RequesterHub, rcpt.Payload.ProviderHub, rcpt.Payload.Amount, rcpt.Payload.Space, now); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO settled_receipts (task_id, requester_hub, provider_hub, space, amount, completed_at, data, settled_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rcpt.Payload.TaskID, rcpt.Payload.RequesterHub, rcpt.Payload.ProviderHub, rcpt.Payload.Space, rcpt.Payload.Amount, rcpt.Payload.CompletedAt, raw, now); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.log().Info("크레딧 정산 완료", "task", rcpt.Payload.TaskID, "from", rcpt.Payload.RequesterHub, "to", rcpt.Payload.ProviderHub, "amount", rcpt.Payload.Amount)
	writeJSON(w, http.StatusOK, SettleResult{TaskID: rcpt.Payload.TaskID, Amount: rcpt.Payload.Amount, SettledAt: time.Unix(0, now)})
}

func (s *Server) handleGrant(w http.ResponseWriter, r *http.Request) {
	if s.AdminToken == "" {
		writeErr(w, http.StatusForbidden, errors.New("이 원장 서버는 --admin-token이 설정되지 않아 직접 지급을 지원하지 않습니다"))
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(tok), []byte(s.AdminToken)) != 1 {
		writeErr(w, http.StatusUnauthorized, errors.New("관리자 토큰이 올바르지 않습니다"))
		return
	}
	var req GrantRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !identity.ValidHubID(req.HubID) || req.Amount <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("유효한 hubId(hub:...)와 양수 amount가 필요합니다"))
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer tx.Rollback()
	bal, _, err := s.ensureAccountTx(r.Context(), tx, req.HubID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if req.Amount > math.MaxInt64-bal {
		writeErr(w, http.StatusBadRequest, errors.New("잔액 한도를 초과합니다"))
		return
	}
	now := s.now().UnixNano()
	newBal := bal + req.Amount
	if _, err := tx.ExecContext(r.Context(), `UPDATE accounts SET balance = ?, updated_at = ? WHERE hub_id = ?`, newBal, now, req.HubID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO transfers (from_hub, to_hub, amount, kind, note, at) VALUES ('admin', ?, ?, 'grant', ?, ?)`,
		req.HubID, req.Amount, req.Note, now); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, Account{HubID: req.HubID, Balance: newBal, UpdatedAt: time.Unix(0, now)})
}

// --- Client ---

// Client talks to a central ledger server on behalf of a hub.
type Client struct {
	URL  string
	Key  ed25519.PrivateKey
	HTTP *http.Client
	Now  func() time.Time
}

func (c *Client) Balance(ctx context.Context) (Account, error) {
	var acc Account
	err := c.doHub(ctx, http.MethodGet, BalancePath, nil, &acc)
	return acc, err
}

func (c *Client) History(ctx context.Context, limit int) ([]Transfer, error) {
	p := HistoryPath
	if limit > 0 {
		p += "?limit=" + strconv.Itoa(limit)
	}
	var out []Transfer
	err := c.doHub(ctx, http.MethodGet, p, nil, &out)
	return out, err
}

func (c *Client) Settle(ctx context.Context, rcpt Receipt) (SettleResult, error) {
	var res SettleResult
	err := c.doHub(ctx, http.MethodPost, SettlePath, rcpt, &res)
	return res, err
}

func (c *Client) Grant(ctx context.Context, adminToken, hubID string, amount int64, note string) (Account, error) {
	var acc Account
	err := c.do(ctx, http.MethodPost, GrantPath, "Bearer "+adminToken, GrantRequest{HubID: hubID, Amount: amount, Note: note}, &acc)
	return acc, err
}

func (c *Client) doHub(ctx context.Context, method, path string, body, out any) error {
	if c.Key == nil {
		return errors.New("허브 키가 없습니다")
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	base := strings.TrimRight(c.URL, "/")
	tok, err := identity.SignToken(c.Key, base, "", now())
	if err != nil {
		return err
	}
	return c.do(ctx, method, path, "Bearer "+tok, body, out)
}

func (c *Client) do(ctx context.Context, method, path, authHeader string, body, out any) error {
	base := strings.TrimRight(c.URL, "/")
	var req *http.Request
	var err error
	if body != nil {
		b, merr := json.Marshal(body)
		if merr != nil {
			return merr
		}
		req, err = http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(string(b)))
	} else {
		req, err = http.NewRequestWithContext(ctx, method, base+path, nil)
	}
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, maxLedgerClientBody)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("원장: %s", e.Error)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxLedgerClientBody)).Decode(out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
