package ledger

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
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
	"github.com/axpace/axpace/internal/metrics"
)

// HTTP paths served by the central ledger server.
const (
	BalancePath = "/v1/balance"
	HistoryPath = "/v1/history"
	SettlePath  = "/v1/settle"
	GrantPath   = "/v1/grant"
	HoldPath    = "/v1/holds"
	HealthPath  = "/healthz"
)

const (
	HoldStatusActive   = "active"
	HoldStatusCaptured = "captured"
	HoldStatusReleased = "released"
)

const (
	CreditFree = "free"
	CreditPaid = "paid"
)

const (
	defaultHoldTTL = 24 * time.Hour
	maxHoldTTL     = 7 * 24 * time.Hour
)

const ledgerSchema = `
CREATE TABLE IF NOT EXISTS accounts (
	hub_id       TEXT PRIMARY KEY,
	balance      INTEGER NOT NULL,
	free_balance INTEGER NOT NULL DEFAULT 0,
	paid_balance INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settled_receipts (
	task_id       TEXT NOT NULL,
	requester_hub TEXT NOT NULL,
	provider_hub  TEXT NOT NULL,
	space         TEXT NOT NULL,
	amount        INTEGER NOT NULL,
	free_amount   INTEGER NOT NULL DEFAULT 0,
	paid_amount   INTEGER NOT NULL DEFAULT 0,
	completed_at  INTEGER NOT NULL,
	data          BLOB NOT NULL,
	settled_at    INTEGER NOT NULL,
	PRIMARY KEY (provider_hub, task_id)
);
CREATE TABLE IF NOT EXISTS transfers (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id     TEXT NOT NULL DEFAULT '',
	from_hub    TEXT NOT NULL,
	to_hub      TEXT NOT NULL,
	amount      INTEGER NOT NULL,
	free_amount INTEGER NOT NULL DEFAULT 0,
	paid_amount INTEGER NOT NULL DEFAULT 0,
	kind        TEXT NOT NULL,
	note        TEXT NOT NULL DEFAULT '',
	at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS transfers_from ON transfers(from_hub, at DESC);
CREATE INDEX IF NOT EXISTS transfers_to ON transfers(to_hub, at DESC);
CREATE TABLE IF NOT EXISTS holds (
	hold_id           TEXT PRIMARY KEY,
	task_id           TEXT NOT NULL DEFAULT '',
	requester_hub     TEXT NOT NULL,
	requester_account TEXT NOT NULL DEFAULT '',
	provider_hub      TEXT NOT NULL,
	space             TEXT NOT NULL,
	amount            INTEGER NOT NULL,
	free_amount       INTEGER NOT NULL DEFAULT 0,
	paid_amount       INTEGER NOT NULL DEFAULT 0,
	status            TEXT NOT NULL,
	acknowledged_at   INTEGER NOT NULL DEFAULT 0,
	created_at        INTEGER NOT NULL,
	expires_at        INTEGER NOT NULL,
	updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS holds_status ON holds(status, expires_at);
CREATE INDEX IF NOT EXISTS holds_requester ON holds(requester_hub, created_at DESC);
`

// Account is one hub's (or shared account's) balance on the central ledger.
type Account struct {
	HubID       string    `json:"hubId"`
	AccountID   string    `json:"accountId,omitempty"`
	Balance     int64     `json:"balance"`
	FreeBalance int64     `json:"freeBalance"`
	PaidBalance int64     `json:"paidBalance"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Transfer is one recorded credit movement on the central ledger.
type Transfer struct {
	ID         int64     `json:"id"`
	TaskID     string    `json:"taskId,omitempty"`
	FromHub    string    `json:"fromHub"`
	ToHub      string    `json:"toHub"`
	Amount     int64     `json:"amount"`
	FreeAmount int64     `json:"freeAmount"`
	PaidAmount int64     `json:"paidAmount"`
	Kind       string    `json:"kind"` // grant, hold, settle, refund, merge
	Note       string    `json:"note,omitempty"`
	At         time.Time `json:"at"`
}

// SettleResult is returned by POST /v1/settle.
type SettleResult struct {
	TaskID         string    `json:"taskId"`
	Amount         int64     `json:"amount"`
	FreeAmount     int64     `json:"freeAmount"`
	PaidAmount     int64     `json:"paidAmount"`
	AlreadySettled bool      `json:"alreadySettled,omitempty"`
	SettledAt      time.Time `json:"settledAt"`
}

// GrantRequest is the body of POST /v1/grant.
type GrantRequest struct {
	HubID      string `json:"hubId"`
	Amount     int64  `json:"amount"`
	CreditType string `json:"creditType,omitempty"` // "free" (default) or "paid"
	Note       string `json:"note,omitempty"`
}

// Hold represents an escrowed credit reservation created prior to task execution.
type Hold struct {
	HoldID           string     `json:"holdId"`
	TaskID           string     `json:"taskId,omitempty"`
	RequesterHub     string     `json:"requesterHub"`
	requesterAccount string
	ProviderHub      string     `json:"providerHub"`
	Space            string     `json:"space"`
	Amount           int64      `json:"amount"`
	FreeAmount       int64      `json:"freeAmount"`
	PaidAmount       int64      `json:"paidAmount"`
	Status           string     `json:"status"`
	AcknowledgedAt   *time.Time `json:"acknowledgedAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	ExpiresAt        time.Time  `json:"expiresAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

// CreateHoldRequest is the body of POST /v1/holds.
type CreateHoldRequest struct {
	TaskID      string `json:"taskId,omitempty"`
	ProviderHub string `json:"providerHub"`
	Space       string `json:"space"`
	Amount      int64  `json:"amount"`
	TTLSeconds  int64  `json:"ttlSeconds,omitempty"`
}

// AckHoldRequest is the body of POST /v1/holds/{id}/ack.
type AckHoldRequest struct {
	TaskID       string `json:"taskId,omitempty"`
	RequesterHub string `json:"requesterHub,omitempty"`
	Space        string `json:"space,omitempty"`
	MinAmount    int64  `json:"minAmount,omitempty"`
}

// ReleaseHoldRequest is the optional body of POST /v1/holds/{id}/release.
type ReleaseHoldRequest struct {
	Reason string `json:"reason,omitempty"`
}

// Server is the SQLite-backed central credit ledger (`axpace credits serve`).
type Server struct {
	URL          string
	InitialGrant int64
	AdminToken   string
	MetricsToken string
	Metrics      *metrics.Registry
	Now          func() time.Time
	Log          *slog.Logger

	// AccountResolver optionally maps a hub ID to its canonical ledger account ID
	// (for example, a platform user's shared wallet across all paired hubs).
	AccountResolver func(ctx context.Context, hubID string) (string, error)
	// AccountHubs optionally returns all hub IDs sharing the same canonical account
	// so history queries include transactions across all paired hubs.
	AccountHubs func(ctx context.Context, hubID string) ([]string, error)

	mOps            *metrics.CounterVec
	mCreditsSettled *metrics.Counter
	mCreditsHeld    *metrics.Counter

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
	if err := migrateLedger(db); err != nil {
		db.Close()
		return nil, err
	}
	s := &Server{
		URL:     strings.TrimRight(strings.TrimSpace(selfURL), "/"),
		Now:     time.Now,
		Log:     slog.Default(),
		db:      db,
		seen:    map[string]time.Time{},
		Metrics: metrics.NewRegistry(),
	}
	s.initMetrics()
	return s, nil
}

func (s *Server) initMetrics() {
	if s.Metrics == nil {
		s.Metrics = metrics.NewRegistry()
	}
	s.mOps = s.Metrics.NewCounterVec("axpace_ledger_operations_total", "Total central credit ledger operations.", "op", "result")
	s.mCreditsSettled = s.Metrics.NewCounter("axpace_ledger_credits_settled_total", "Total credits settled through the ledger.")
	s.mCreditsHeld = s.Metrics.NewCounter("axpace_ledger_credits_held_total", "Total credits locked in escrow holds.")
	s.Metrics.NewFuncGauge("axpace_ledger_active_holds", "Number of currently active escrow holds.", func() float64 {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM holds WHERE status = ?`, HoldStatusActive).Scan(&count); err != nil {
			return 0
		}
		return float64(count)
	})
	metrics.RegisterRuntime(s.Metrics, "ledger", s.now())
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
	mux.HandleFunc("POST "+HoldPath, s.handleCreateHold)
	mux.HandleFunc("GET "+HoldPath+"/{id}", s.handleGetHold)
	mux.HandleFunc("POST "+HoldPath+"/{id}/ack", s.handleAckHold)
	mux.HandleFunc("POST "+HoldPath+"/{id}/release", s.handleReleaseHold)
	mux.HandleFunc("POST "+HoldPath+"/{id}/capture", s.handleCaptureHold)
	if s.Metrics != nil {
		mux.Handle("GET /metrics", metrics.ProtectHandler(s.Metrics.Handler(), s.MetricsToken))
	}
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

func (s *Server) resolveAccount(ctx context.Context, hubID string) (string, error) {
	if s.AccountResolver == nil {
		return hubID, nil
	}
	accID, err := s.AccountResolver(ctx, hubID)
	if err != nil {
		return "", err
	}
	accID = strings.TrimSpace(accID)
	if accID == "" {
		return hubID, nil
	}
	return accID, nil
}

func (s *Server) accountHubIDs(ctx context.Context, hubID string) ([]string, error) {
	accID, err := s.resolveAccount(ctx, hubID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{hubID: true, accID: true}
	out := []string{hubID}
	if accID != hubID {
		out = append(out, accID)
	}
	if s.AccountHubs != nil {
		extra, err := s.AccountHubs(ctx, hubID)
		if err != nil {
			return nil, err
		}
		for _, id := range extra {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func normalizeCreditType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", CreditFree:
		return CreditFree, nil
	case CreditPaid:
		return CreditPaid, nil
	default:
		return "", fmt.Errorf("유효하지 않은 크레딧 종류입니다: %q (free 또는 paid)", raw)
	}
}

// splitDebit deducts free credits first, then paid credits.
func splitDebit(freeBal, paidBal, amount int64) (freeUse, paidUse int64, ok bool) {
	if amount <= 0 || freeBal < 0 || paidBal < 0 {
		return 0, 0, false
	}
	freeUse = min(freeBal, amount)
	paidUse = amount - freeUse
	if paidUse > paidBal {
		return 0, 0, false
	}
	return freeUse, paidUse, true
}

func (s *Server) ensureAccountTx(ctx context.Context, tx *sql.Tx, accountID string) (freeBal, paidBal, updated int64, err error) {
	if s.InitialGrant < 0 {
		return 0, 0, 0, errors.New("초기 지급 크레딧은 0 이상이어야 합니다")
	}
	err = tx.QueryRowContext(ctx, `SELECT free_balance, paid_balance, updated_at FROM accounts WHERE hub_id = ?`, accountID).Scan(&freeBal, &paidBal, &updated)
	if err == nil {
		return freeBal, paidBal, updated, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, err
	}
	now := s.now().UnixNano()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO accounts (hub_id, balance, free_balance, paid_balance, updated_at) VALUES (?, ?, ?, 0, ?)`,
		accountID, s.InitialGrant, s.InitialGrant, now,
	); err != nil {
		return 0, 0, 0, err
	}
	if s.InitialGrant > 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO transfers (from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES ('system', ?, ?, ?, 0, 'grant', '초기 지급', ?)`,
			accountID, s.InitialGrant, s.InitialGrant, now,
		); err != nil {
			return 0, 0, 0, err
		}
	}
	return s.InitialGrant, 0, now, nil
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
	acc, err := s.BalanceDirect(r.Context(), hubID)
	if err != nil {
		if s.mOps != nil {
			s.mOps.With("balance", "error").Inc()
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.mOps != nil {
		s.mOps.With("balance", "ok").Inc()
	}
	writeJSON(w, http.StatusOK, acc)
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
	out, err := s.HistoryDirect(r.Context(), hubID, limit)
	if err != nil {
		if s.mOps != nil {
			s.mOps.With("history", "error").Inc()
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.mOps != nil {
		s.mOps.With("history", "ok").Inc()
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
	res, status, err := s.settleReceiptTx(r.Context(), rcpt)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) settleReceiptTx(ctx context.Context, rcpt Receipt) (SettleResult, int, error) {
	reqAcc, err := s.resolveAccount(ctx, rcpt.Payload.RequesterHub)
	if err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	provAcc, err := s.resolveAccount(ctx, rcpt.Payload.ProviderHub)
	if err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	if reqAcc == provAcc {
		return SettleResult{}, http.StatusBadRequest, errors.New("동일 계정에 연결된 허브 간에는 크레딧을 정산할 수 없습니다")
	}

	raw, _ := json.Marshal(&rcpt)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	defer tx.Rollback()

	var (
		existingReq, existingSpace                                       string
		existingAmt, existingFree, existingPaid, existingCompletedAt, existingAt int64
	)
	err = tx.QueryRowContext(ctx,
		`SELECT requester_hub, space, amount, free_amount, paid_amount, completed_at, settled_at FROM settled_receipts WHERE provider_hub = ? AND task_id = ?`,
		rcpt.Payload.ProviderHub, rcpt.Payload.TaskID,
	).Scan(&existingReq, &existingSpace, &existingAmt, &existingFree, &existingPaid, &existingCompletedAt, &existingAt)
	if err == nil {
		if existingReq != rcpt.Payload.RequesterHub ||
			existingSpace != rcpt.Payload.Space ||
			existingAmt != rcpt.Payload.Amount ||
			existingCompletedAt != rcpt.Payload.CompletedAt {
			return SettleResult{}, http.StatusConflict, errors.New("동일 작업 ID의 정산 영수증 내용이 기존 기록과 다릅니다")
		}
		return SettleResult{
			TaskID:         rcpt.Payload.TaskID,
			Amount:         existingAmt,
			FreeAmount:     existingFree,
			PaidAmount:     existingPaid,
			AlreadySettled: true,
			SettledAt:      time.Unix(0, existingAt),
		}, http.StatusOK, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return SettleResult{}, http.StatusInternalServerError, err
	}

	reqFree, reqPaid, _, err := s.ensureAccountTx(ctx, tx, reqAcc)
	if err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	provFree, provPaid, _, err := s.ensureAccountTx(ctx, tx, provAcc)
	if err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	provBal := provFree + provPaid
	if rcpt.Payload.Amount > math.MaxInt64-provBal {
		return SettleResult{}, http.StatusBadRequest, errors.New("제공자 잔액 한도를 초과합니다")
	}

	now := s.now().UnixNano()
	var usedFree, usedPaid int64
	if rcpt.Payload.HoldID != "" {
		if _, err := s.releaseExpiredHoldByIDTx(ctx, tx, rcpt.Payload.HoldID, now); err != nil {
			return SettleResult{}, http.StatusInternalServerError, err
		}
		var hReq, hReqAcc, hProv, hSpace, hStatus string
		var hAmt, hFree, hPaid int64
		herr := tx.QueryRowContext(ctx,
			`SELECT requester_hub, requester_account, provider_hub, space, amount, free_amount, paid_amount, status FROM holds WHERE hold_id = ?`,
			rcpt.Payload.HoldID,
		).Scan(&hReq, &hReqAcc, &hProv, &hSpace, &hAmt, &hFree, &hPaid, &hStatus)
		if errors.Is(herr, sql.ErrNoRows) {
			return SettleResult{}, http.StatusNotFound, errors.New("에스크로 홀드를 찾을 수 없습니다")
		}
		if herr != nil {
			return SettleResult{}, http.StatusInternalServerError, herr
		}
		if hStatus != HoldStatusActive {
			return SettleResult{}, http.StatusConflict, fmt.Errorf("이미 처리된 에스크로 홀드입니다 (%s)", hStatus)
		}
		if hReq != rcpt.Payload.RequesterHub || hProv != rcpt.Payload.ProviderHub || hSpace != rcpt.Payload.Space {
			return SettleResult{}, http.StatusForbidden, errors.New("에스크로 홀드의 당사자/스페이스가 영수증과 다릅니다")
		}
		if rcpt.Payload.Amount > hAmt {
			return SettleResult{}, http.StatusBadRequest, fmt.Errorf("정산 금액(%d)이 홀드 금액(%d)을 초과합니다", rcpt.Payload.Amount, hAmt)
		}
		if hFree+hPaid != hAmt {
			hFree, hPaid = hAmt, 0
		}
		if hReqAcc == "" {
			hReqAcc = reqAcc
		}
		// Consume free credits first, refunding unused credits to their original bucket.
		usedFree = min(hFree, rcpt.Payload.Amount)
		usedPaid = rcpt.Payload.Amount - usedFree
		refundFree := hFree - usedFree
		refundPaid := hPaid - usedPaid
		refundTotal := refundFree + refundPaid

		if _, err := tx.ExecContext(ctx, `UPDATE holds SET status = ?, task_id = ?, updated_at = ? WHERE hold_id = ?`,
			HoldStatusCaptured, rcpt.Payload.TaskID, now, rcpt.Payload.HoldID); err != nil {
			return SettleResult{}, http.StatusInternalServerError, err
		}
		if refundTotal > 0 {
			if _, _, _, err := s.ensureAccountTx(ctx, tx, hReqAcc); err != nil {
				return SettleResult{}, http.StatusInternalServerError, err
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE accounts SET balance = balance + ?, free_balance = free_balance + ?, paid_balance = paid_balance + ?, updated_at = ? WHERE hub_id = ?`,
				refundTotal, refundFree, refundPaid, now, hReqAcc,
			); err != nil {
				return SettleResult{}, http.StatusInternalServerError, err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO transfers (task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, 'escrow', ?, ?, ?, ?, 'refund', ?, ?)`,
				rcpt.Payload.TaskID, rcpt.Payload.RequesterHub, refundTotal, refundFree, refundPaid, rcpt.Payload.HoldID, now,
			); err != nil {
				return SettleResult{}, http.StatusInternalServerError, err
			}
		}
	} else {
		if _, err := s.releaseExpiredForHubTx(ctx, tx, reqAcc, now); err != nil {
			return SettleResult{}, http.StatusInternalServerError, err
		}
		if reqFree, reqPaid, _, err = s.ensureAccountTx(ctx, tx, reqAcc); err != nil {
			return SettleResult{}, http.StatusInternalServerError, err
		}
		var ok bool
		usedFree, usedPaid, ok = splitDebit(reqFree, reqPaid, rcpt.Payload.Amount)
		if !ok {
			if s.mOps != nil {
				s.mOps.With("settle", "insufficient_balance").Inc()
			}
			return SettleResult{}, http.StatusPaymentRequired, fmt.Errorf("크레딧 잔액이 부족합니다 (보유: %d, 필요: %d)", reqFree+reqPaid, rcpt.Payload.Amount)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE accounts SET balance = balance - ?, free_balance = free_balance - ?, paid_balance = paid_balance - ?, updated_at = ? WHERE hub_id = ? AND free_balance >= ? AND paid_balance >= ?`,
			rcpt.Payload.Amount, usedFree, usedPaid, now, reqAcc, usedFree, usedPaid,
		)
		if err != nil {
			return SettleResult{}, http.StatusInternalServerError, err
		}
		if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
			return SettleResult{}, http.StatusPaymentRequired, errors.New("크레딧 차감에 실패했습니다")
		}
	}

	// Preserve credit type on provider settlement (free -> free, paid -> paid).
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = balance + ?, free_balance = free_balance + ?, paid_balance = paid_balance + ?, updated_at = ? WHERE hub_id = ?`,
		rcpt.Payload.Amount, usedFree, usedPaid, now, provAcc,
	); err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transfers (task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, ?, ?, ?, ?, ?, 'settle', ?, ?)`,
		rcpt.Payload.TaskID, rcpt.Payload.RequesterHub, rcpt.Payload.ProviderHub, rcpt.Payload.Amount, usedFree, usedPaid, rcpt.Payload.Space, now,
	); err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO settled_receipts (task_id, requester_hub, provider_hub, space, amount, free_amount, paid_amount, completed_at, data, settled_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rcpt.Payload.TaskID, rcpt.Payload.RequesterHub, rcpt.Payload.ProviderHub, rcpt.Payload.Space, rcpt.Payload.Amount, usedFree, usedPaid, rcpt.Payload.CompletedAt, raw, now,
	); err != nil {
		return SettleResult{}, http.StatusInternalServerError, err
	}
	if err := tx.Commit(); err != nil {
		if s.mOps != nil {
			s.mOps.With("settle", "error").Inc()
		}
		return SettleResult{}, http.StatusInternalServerError, err
	}
	if s.mOps != nil {
		s.mOps.With("settle", "ok").Inc()
	}
	if s.mCreditsSettled != nil {
		s.mCreditsSettled.Add(float64(rcpt.Payload.Amount))
	}
	s.log().Info("크레딧 정산 완료", "task", rcpt.Payload.TaskID, "from", rcpt.Payload.RequesterHub, "to", rcpt.Payload.ProviderHub, "amount", rcpt.Payload.Amount, "free", usedFree, "paid", usedPaid)
	return SettleResult{
		TaskID:     rcpt.Payload.TaskID,
		Amount:     rcpt.Payload.Amount,
		FreeAmount: usedFree,
		PaidAmount: usedPaid,
		SettledAt:  time.Unix(0, now),
	}, http.StatusOK, nil
}

// BalanceDirect returns or initializes the account balance for hubID (resolving shared accounts).
func (s *Server) BalanceDirect(ctx context.Context, hubID string) (Account, error) {
	accID, err := s.resolveAccount(ctx, hubID)
	if err != nil {
		return Account{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	if _, err := s.releaseExpiredForHubTx(ctx, tx, accID, s.now().UnixNano()); err != nil {
		return Account{}, err
	}
	freeBal, paidBal, updated, err := s.ensureAccountTx(ctx, tx, accID)
	if err != nil {
		return Account{}, err
	}
	if err := tx.Commit(); err != nil {
		return Account{}, err
	}
	acc := Account{
		HubID:       hubID,
		Balance:     freeBal + paidBal,
		FreeBalance: freeBal,
		PaidBalance: paidBal,
		UpdatedAt:   time.Unix(0, updated),
	}
	if accID != hubID {
		acc.AccountID = accID
	}
	return acc, nil
}

// HistoryDirect returns recent credit transfers involving hubID (and any hubs sharing its account).
func (s *Server) HistoryDirect(ctx context.Context, hubID string, limit int) ([]Transfer, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	hubs, err := s.accountHubIDs(ctx, hubID)
	if err != nil {
		return nil, err
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(hubs)), ",")
	query := fmt.Sprintf(
		`SELECT id, task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at FROM transfers WHERE from_hub IN (%s) OR to_hub IN (%s) ORDER BY at DESC, id DESC LIMIT ?`,
		placeholders, placeholders,
	)
	args := make([]any, 0, len(hubs)*2+1)
	for _, id := range hubs {
		args = append(args, id)
	}
	for _, id := range hubs {
		args = append(args, id)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transfer{}
	for rows.Next() {
		var t Transfer
		var at int64
		if err := rows.Scan(&t.ID, &t.TaskID, &t.FromHub, &t.ToHub, &t.Amount, &t.FreeAmount, &t.PaidAmount, &t.Kind, &t.Note, &at); err != nil {
			return nil, err
		}
		t.At = time.Unix(0, at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// GrantDirect credits hubID with free credits (intended for trusted server-side admin/platform flows).
func (s *Server) GrantDirect(ctx context.Context, hubID string, amount int64, note string) (Account, error) {
	return s.GrantWithTypeDirect(ctx, hubID, amount, CreditFree, note)
}

// GrantWithTypeDirect credits hubID with either free or paid credits (default: free).
func (s *Server) GrantWithTypeDirect(ctx context.Context, hubID string, amount int64, creditType, note string) (Account, error) {
	return s.grantInternal(ctx, "admin", hubID, amount, creditType, note)
}

// GrantSystemFreeDirect credits hubID with system-issued free credits (e.g. once-per-account initial grant).
func (s *Server) GrantSystemFreeDirect(ctx context.Context, hubID string, amount int64, note string) (Account, error) {
	return s.grantInternal(ctx, "system", hubID, amount, CreditFree, note)
}

func (s *Server) grantInternal(ctx context.Context, fromHub, hubID string, amount int64, creditType, note string) (Account, error) {
	if !identity.ValidHubID(hubID) || amount <= 0 {
		return Account{}, errors.New("유효한 hubId(hub:...)와 양수 amount가 필요합니다")
	}
	ct, err := normalizeCreditType(creditType)
	if err != nil {
		return Account{}, err
	}
	accID, err := s.resolveAccount(ctx, hubID)
	if err != nil {
		return Account{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	freeBal, paidBal, _, err := s.ensureAccountTx(ctx, tx, accID)
	if err != nil {
		return Account{}, err
	}
	totalBal := freeBal + paidBal
	if amount > math.MaxInt64-totalBal {
		return Account{}, errors.New("잔액 한도를 초과합니다")
	}
	var addFree, addPaid int64
	if ct == CreditPaid {
		addPaid = amount
	} else {
		addFree = amount
	}
	newFree := freeBal + addFree
	newPaid := paidBal + addPaid
	newBal := newFree + newPaid
	now := s.now().UnixNano()
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = ?, free_balance = ?, paid_balance = ?, updated_at = ? WHERE hub_id = ?`,
		newBal, newFree, newPaid, now, accID,
	); err != nil {
		return Account{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transfers (from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, ?, ?, ?, ?, 'grant', ?, ?)`,
		fromHub, hubID, amount, addFree, addPaid, note, now,
	); err != nil {
		return Account{}, err
	}
	if err := tx.Commit(); err != nil {
		return Account{}, err
	}
	if s.mOps != nil {
		s.mOps.With("grant", "ok").Inc()
	}
	acc := Account{
		HubID:       hubID,
		Balance:     newBal,
		FreeBalance: newFree,
		PaidBalance: newPaid,
		UpdatedAt:   time.Unix(0, now),
	}
	if accID != hubID {
		acc.AccountID = accID
	}
	return acc, nil
}

// MergeAccountDirect moves any existing balance and active hold ownership from fromAccountID
// into toAccountID (used when a previously unpaired hub is linked to a user's shared account).
func (s *Server) MergeAccountDirect(ctx context.Context, fromAccountID, toAccountID, note string) error {
	if fromAccountID == "" || toAccountID == "" || fromAccountID == toAccountID {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := s.now().UnixNano()
	if _, err := s.releaseExpiredForHubTx(ctx, tx, fromAccountID, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE holds SET requester_account = ? WHERE requester_account = ? AND status = ?`,
		toAccountID, fromAccountID, HoldStatusActive,
	); err != nil {
		return err
	}

	var fromFree, fromPaid int64
	err = tx.QueryRowContext(ctx, `SELECT free_balance, paid_balance FROM accounts WHERE hub_id = ?`, fromAccountID).Scan(&fromFree, &fromPaid)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	total := fromFree + fromPaid
	if total <= 0 {
		return tx.Commit()
	}

	toFree, toPaid, _, err := s.ensureAccountTx(ctx, tx, toAccountID)
	if err != nil {
		return err
	}
	if total > math.MaxInt64-(toFree+toPaid) {
		return errors.New("잔액 한도를 초과합니다")
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = 0, free_balance = 0, paid_balance = 0, updated_at = ? WHERE hub_id = ?`,
		now, fromAccountID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = balance + ?, free_balance = free_balance + ?, paid_balance = paid_balance + ?, updated_at = ? WHERE hub_id = ?`,
		total, fromFree, fromPaid, now, toAccountID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transfers (from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, ?, ?, ?, ?, 'merge', ?, ?)`,
		fromAccountID, toAccountID, total, fromFree, fromPaid, note, now,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateHoldDirect reserves escrowed credits from requesterHub for providerHub/space.
func (s *Server) CreateHoldDirect(ctx context.Context, requesterHub string, req CreateHoldRequest) (Hold, int, error) {
	if !identity.ValidHubID(requesterHub) || !identity.ValidHubID(req.ProviderHub) || strings.TrimSpace(req.Space) == "" || req.Amount <= 0 {
		return Hold{}, http.StatusBadRequest, errors.New("유효한 requesterHub, providerHub, space, 양수 amount가 필요합니다")
	}
	if requesterHub == req.ProviderHub {
		return Hold{}, http.StatusBadRequest, errors.New("요청자와 제공자 허브가 같을 수 없습니다")
	}
	reqAcc, err := s.resolveAccount(ctx, requesterHub)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	provAcc, err := s.resolveAccount(ctx, req.ProviderHub)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if reqAcc == provAcc {
		return Hold{}, http.StatusBadRequest, errors.New("동일 계정에 연결된 허브 간에는 크레딧을 정산할 수 없습니다")
	}
	ttl := defaultHoldTTL
	if req.TTLSeconds > 0 {
		ttl = min(time.Duration(req.TTLSeconds)*time.Second, maxHoldTTL)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	defer tx.Rollback()

	nowT := s.now()
	now := nowT.UnixNano()
	if _, err := s.releaseExpiredForHubTx(ctx, tx, reqAcc, now); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	freeBal, paidBal, _, err := s.ensureAccountTx(ctx, tx, reqAcc)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	freeAmt, paidAmt, ok := splitDebit(freeBal, paidBal, req.Amount)
	if !ok {
		if s.mOps != nil {
			s.mOps.With("hold", "insufficient_balance").Inc()
		}
		return Hold{}, http.StatusPaymentRequired, fmt.Errorf("크레딧 잔액이 부족합니다 (보유: %d, 필요: %d)", freeBal+paidBal, req.Amount)
	}

	exp := nowT.Add(ttl).UnixNano()
	holdID := newHoldID()

	res, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = balance - ?, free_balance = free_balance - ?, paid_balance = paid_balance - ?, updated_at = ? WHERE hub_id = ? AND free_balance >= ? AND paid_balance >= ?`,
		req.Amount, freeAmt, paidAmt, now, reqAcc, freeAmt, paidAmt,
	)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
		return Hold{}, http.StatusPaymentRequired, errors.New("크레딧 홀드 차감에 실패했습니다")
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO holds (hold_id, task_id, requester_hub, requester_account, provider_hub, space, amount, free_amount, paid_amount, status, created_at, expires_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		holdID, req.TaskID, requesterHub, reqAcc, req.ProviderHub, req.Space, req.Amount, freeAmt, paidAmt, HoldStatusActive, now, exp, now,
	); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transfers (task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, ?, 'escrow', ?, ?, ?, 'hold', ?, ?)`,
		req.TaskID, requesterHub, req.Amount, freeAmt, paidAmt, holdID, now,
	); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if err := tx.Commit(); err != nil {
		if s.mOps != nil {
			s.mOps.With("hold", "error").Inc()
		}
		return Hold{}, http.StatusInternalServerError, err
	}
	if s.mOps != nil {
		s.mOps.With("hold", "ok").Inc()
	}
	if s.mCreditsHeld != nil {
		s.mCreditsHeld.Add(float64(req.Amount))
	}
	return Hold{
		HoldID:           holdID,
		TaskID:           req.TaskID,
		RequesterHub:     requesterHub,
		requesterAccount: reqAcc,
		ProviderHub:      req.ProviderHub,
		Space:            req.Space,
		Amount:           req.Amount,
		FreeAmount:       freeAmt,
		PaidAmount:       paidAmt,
		Status:           HoldStatusActive,
		CreatedAt:        time.Unix(0, now),
		ExpiresAt:        time.Unix(0, exp),
		UpdatedAt:        time.Unix(0, now),
	}, http.StatusOK, nil
}

const selectHoldCols = `SELECT hold_id, task_id, requester_hub, requester_account, provider_hub, space, amount, free_amount, paid_amount, status, acknowledged_at, created_at, expires_at, updated_at FROM holds`

// GetHoldDirect reads holdID without HTTP auth (trusted callers only).
// If the hold is active and past ExpiresAt, it is automatically released before returning.
func (s *Server) GetHoldDirect(ctx context.Context, holdID string) (Hold, error) {
	h, err := s.scanHoldRow(s.db.QueryRowContext(ctx, selectHoldCols+` WHERE hold_id = ?`, holdID))
	if err != nil {
		return Hold{}, err
	}
	nowT := s.now()
	if h.Status == HoldStatusActive && !nowT.Before(h.ExpiresAt) {
		tx, berr := s.db.BeginTx(ctx, nil)
		if berr == nil {
			defer tx.Rollback()
			if released, rerr := s.releaseExpiredHoldByIDTx(ctx, tx, holdID, nowT.UnixNano()); rerr == nil && released {
				if cerr := tx.Commit(); cerr == nil {
					if updated, gerr := s.scanHoldRow(s.db.QueryRowContext(ctx, selectHoldCols+` WHERE hold_id = ?`, holdID)); gerr == nil {
						return updated, nil
					}
				}
			}
		}
	}
	return h, nil
}

// AckHoldDirect marks an active escrow hold as acknowledged by its provider hub, binding it to
// a provider task ID and preventing the requester from releasing it before expiry.
func (s *Server) AckHoldDirect(ctx context.Context, holdID, providerHub string, req AckHoldRequest) (Hold, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	defer tx.Rollback()

	nowT := s.now()
	now := nowT.UnixNano()
	if _, err := s.releaseExpiredHoldByIDTx(ctx, tx, holdID, now); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}

	h, err := s.scanHoldRow(tx.QueryRowContext(ctx, selectHoldCols+` WHERE hold_id = ?`, holdID))
	if errors.Is(err, sql.ErrNoRows) {
		return Hold{}, http.StatusNotFound, errors.New("에스크로 홀드를 찾을 수 없습니다")
	}
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if h.ProviderHub != providerHub {
		return Hold{}, http.StatusForbidden, errors.New("제공자 허브만 에스크로 홀드를 수락할 수 있습니다")
	}
	if h.Status != HoldStatusActive {
		return Hold{}, http.StatusConflict, fmt.Errorf("유효하지 않거나 이미 처리된 에스크로 홀드입니다 (%s)", h.Status)
	}
	if req.RequesterHub != "" && h.RequesterHub != req.RequesterHub {
		return Hold{}, http.StatusForbidden, errors.New("에스크로 홀드의 요청자가 일치하지 않습니다")
	}
	if req.Space != "" && h.Space != req.Space {
		return Hold{}, http.StatusForbidden, errors.New("에스크로 홀드의 스페이스가 일치하지 않습니다")
	}
	if req.MinAmount > 0 && h.Amount < req.MinAmount {
		return Hold{}, http.StatusBadRequest, fmt.Errorf("에스크로 홀드 금액(%d)이 요구 가격(%d)보다 낮습니다", h.Amount, req.MinAmount)
	}
	taskID := strings.TrimSpace(req.TaskID)
	if h.AcknowledgedAt != nil {
		if taskID != "" && h.TaskID != "" && h.TaskID != taskID {
			return Hold{}, http.StatusConflict, errors.New("이미 다른 작업에 사용된 에스크로 홀드입니다")
		}
		return h, http.StatusOK, nil
	}

	newTaskID := h.TaskID
	if taskID != "" {
		newTaskID = taskID
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE holds SET acknowledged_at = ?, task_id = ?, updated_at = ? WHERE hold_id = ? AND status = ? AND acknowledged_at = 0`,
		now, newTaskID, now, holdID, HoldStatusActive,
	); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if err := tx.Commit(); err != nil {
		if s.mOps != nil {
			s.mOps.With("ack", "error").Inc()
		}
		return Hold{}, http.StatusInternalServerError, err
	}
	if s.mOps != nil {
		s.mOps.With("ack", "ok").Inc()
	}
	ackT := time.Unix(0, now)
	h.TaskID = newTaskID
	h.AcknowledgedAt = &ackT
	h.UpdatedAt = ackT
	return h, http.StatusOK, nil
}

// ReleaseHoldDirect refunds an active hold back to its requester's original credit buckets.
// Providers (or force) can release anytime; requesters can release before provider acknowledgment
// (e.g. send failure) or after expiry.
func (s *Server) ReleaseHoldDirect(ctx context.Context, holdID, callerHub, reason string, force bool) (Hold, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	defer tx.Rollback()

	h, err := s.scanHoldRow(tx.QueryRowContext(ctx, selectHoldCols+` WHERE hold_id = ?`, holdID))
	if errors.Is(err, sql.ErrNoRows) {
		return Hold{}, http.StatusNotFound, errors.New("에스크로 홀드를 찾을 수 없습니다")
	}
	if err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}

	if !force && callerHub != h.ProviderHub && callerHub != h.RequesterHub {
		return Hold{}, http.StatusForbidden, errors.New("에스크로 홀드 당사자만 해제할 수 있습니다")
	}
	if h.Status == HoldStatusReleased {
		return h, http.StatusOK, nil
	}
	if h.Status != HoldStatusActive {
		return Hold{}, http.StatusConflict, fmt.Errorf("이미 정산된 홀드는 해제할 수 없습니다 (%s)", h.Status)
	}
	nowT := s.now()
	if !force && callerHub == h.RequesterHub && h.AcknowledgedAt != nil && nowT.Before(h.ExpiresAt) {
		return Hold{}, http.StatusForbidden, errors.New("제공자가 수락한 홀드는 만료 전에 요청자가 해제할 수 없습니다")
	}

	refundAcc := h.requesterAccount
	if refundAcc == "" {
		refundAcc, err = s.resolveAccount(ctx, h.RequesterHub)
		if err != nil {
			return Hold{}, http.StatusInternalServerError, err
		}
	}
	refundFree, refundPaid := h.FreeAmount, h.PaidAmount
	if refundFree+refundPaid != h.Amount {
		refundFree, refundPaid = h.Amount, 0
	}

	now := nowT.UnixNano()
	if _, err := tx.ExecContext(ctx, `UPDATE holds SET status = ?, updated_at = ? WHERE hold_id = ?`, HoldStatusReleased, now, holdID); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if _, _, _, err := s.ensureAccountTx(ctx, tx, refundAcc); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = balance + ?, free_balance = free_balance + ?, paid_balance = paid_balance + ?, updated_at = ? WHERE hub_id = ?`,
		h.Amount, refundFree, refundPaid, now, refundAcc,
	); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	note := holdID
	if reason != "" {
		note = holdID + ": " + reason
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transfers (task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, 'escrow', ?, ?, ?, ?, 'refund', ?, ?)`,
		h.TaskID, h.RequesterHub, h.Amount, refundFree, refundPaid, note, now,
	); err != nil {
		return Hold{}, http.StatusInternalServerError, err
	}
	if err := tx.Commit(); err != nil {
		if s.mOps != nil {
			s.mOps.With("release", "error").Inc()
		}
		return Hold{}, http.StatusInternalServerError, err
	}
	if s.mOps != nil {
		s.mOps.With("release", "ok").Inc()
	}
	h.Status = HoldStatusReleased
	h.UpdatedAt = time.Unix(0, now)
	return h, http.StatusOK, nil
}

// ReleaseExpiredHolds sweeps all active holds whose ExpiresAt <= now and refunds them to requesters.
func (s *Server) ReleaseExpiredHolds(ctx context.Context) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now().UnixNano()
	n, err := s.releaseExpiredQueryTx(ctx, tx, now,
		`SELECT hold_id, task_id, requester_hub, requester_account, amount, free_amount, paid_amount FROM holds WHERE status = ? AND expires_at <= ?`,
		HoldStatusActive, now,
	)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n > 0 && s.mOps != nil {
		s.mOps.With("expire", "ok").Add(float64(n))
	}
	return n, nil
}

// ExpireLoop periodically releases expired escrow holds until ctx is canceled.
func (s *Server) ExpireLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := s.ReleaseExpiredHolds(ctx); err != nil {
				s.log().Warn("만료 에스크로 홀드 자동 반환 실패", "err", err)
			} else if n > 0 {
				s.log().Info("만료 에스크로 홀드 자동 반환 완료", "count", n)
			}
		}
	}
}

func (s *Server) releaseExpiredForHubTx(ctx context.Context, tx *sql.Tx, accountID string, now int64) (int, error) {
	return s.releaseExpiredQueryTx(ctx, tx, now,
		`SELECT hold_id, task_id, requester_hub, requester_account, amount, free_amount, paid_amount FROM holds WHERE (requester_account = ? OR (requester_account = '' AND requester_hub = ?)) AND status = ? AND expires_at <= ?`,
		accountID, accountID, HoldStatusActive, now,
	)
}

func (s *Server) releaseExpiredHoldByIDTx(ctx context.Context, tx *sql.Tx, holdID string, now int64) (bool, error) {
	n, err := s.releaseExpiredQueryTx(ctx, tx, now,
		`SELECT hold_id, task_id, requester_hub, requester_account, amount, free_amount, paid_amount FROM holds WHERE hold_id = ? AND status = ? AND expires_at <= ?`,
		holdID, HoldStatusActive, now,
	)
	return n > 0, err
}

func (s *Server) releaseExpiredQueryTx(ctx context.Context, tx *sql.Tx, now int64, query string, args ...any) (int, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	type expiredHold struct {
		holdID       string
		taskID       string
		requesterHub string
		requesterAcc string
		amount       int64
		freeAmount   int64
		paidAmount   int64
	}
	var list []expiredHold
	for rows.Next() {
		var eh expiredHold
		if err := rows.Scan(&eh.holdID, &eh.taskID, &eh.requesterHub, &eh.requesterAcc, &eh.amount, &eh.freeAmount, &eh.paidAmount); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, eh)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, eh := range list {
		res, err := tx.ExecContext(ctx, `UPDATE holds SET status = ?, updated_at = ? WHERE hold_id = ? AND status = ?`,
			HoldStatusReleased, now, eh.holdID, HoldStatusActive)
		if err != nil {
			return 0, err
		}
		if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
			continue
		}
		refundAcc := eh.requesterAcc
		if refundAcc == "" {
			refundAcc, err = s.resolveAccount(ctx, eh.requesterHub)
			if err != nil {
				return 0, err
			}
		}
		refundFree, refundPaid := eh.freeAmount, eh.paidAmount
		if refundFree+refundPaid != eh.amount {
			refundFree, refundPaid = eh.amount, 0
		}
		if _, _, _, err := s.ensureAccountTx(ctx, tx, refundAcc); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE accounts SET balance = balance + ?, free_balance = free_balance + ?, paid_balance = paid_balance + ?, updated_at = ? WHERE hub_id = ?`,
			eh.amount, refundFree, refundPaid, now, refundAcc,
		); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO transfers (task_id, from_hub, to_hub, amount, free_amount, paid_amount, kind, note, at) VALUES (?, 'escrow', ?, ?, ?, ?, 'refund', ?, ?)`,
			eh.taskID, eh.requesterHub, eh.amount, refundFree, refundPaid, eh.holdID+": expired", now,
		); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

func (s *Server) scanHoldRow(row interface{ Scan(dest ...any) error }) (Hold, error) {
	var h Hold
	var ackAt, cAt, eAt, uAt int64
	if err := row.Scan(&h.HoldID, &h.TaskID, &h.RequesterHub, &h.requesterAccount, &h.ProviderHub, &h.Space, &h.Amount, &h.FreeAmount, &h.PaidAmount, &h.Status, &ackAt, &cAt, &eAt, &uAt); err != nil {
		return Hold{}, err
	}
	if ackAt != 0 {
		t := time.Unix(0, ackAt)
		h.AcknowledgedAt = &t
	}
	h.CreatedAt = time.Unix(0, cAt)
	h.ExpiresAt = time.Unix(0, eAt)
	h.UpdatedAt = time.Unix(0, uAt)
	return h, nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func migrateLedger(db *sql.DB) error {
	// 1. accounts: separate free_balance and paid_balance, migrating legacy balance -> free_balance.
	accCols, err := tableColumns(db, "accounts")
	if err != nil {
		return err
	}
	migratedAccounts := false
	if !accCols["free_balance"] {
		if _, err := db.Exec(`ALTER TABLE accounts ADD COLUMN free_balance INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		migratedAccounts = true
	}
	if !accCols["paid_balance"] {
		if _, err := db.Exec(`ALTER TABLE accounts ADD COLUMN paid_balance INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if migratedAccounts {
		if _, err := db.Exec(`UPDATE accounts SET free_balance = balance, paid_balance = 0`); err != nil {
			return err
		}
	}

	// 2. holds: acknowledged_at, requester_account, free_amount, paid_amount.
	holdCols, err := tableColumns(db, "holds")
	if err != nil {
		return err
	}
	if !holdCols["acknowledged_at"] {
		if _, err := db.Exec(`ALTER TABLE holds ADD COLUMN acknowledged_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !holdCols["requester_account"] {
		if _, err := db.Exec(`ALTER TABLE holds ADD COLUMN requester_account TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !holdCols["free_amount"] {
		if _, err := db.Exec(`ALTER TABLE holds ADD COLUMN free_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !holdCols["paid_amount"] {
		if _, err := db.Exec(`ALTER TABLE holds ADD COLUMN paid_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE holds SET requester_account = requester_hub WHERE requester_account = ''`); err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE holds SET free_amount = amount, paid_amount = 0 WHERE free_amount = 0 AND paid_amount = 0 AND amount > 0`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS holds_req_account ON holds(requester_account, status, expires_at)`); err != nil {
		return err
	}

	// 3. transfers: free_amount, paid_amount.
	txCols, err := tableColumns(db, "transfers")
	if err != nil {
		return err
	}
	if !txCols["free_amount"] {
		if _, err := db.Exec(`ALTER TABLE transfers ADD COLUMN free_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !txCols["paid_amount"] {
		if _, err := db.Exec(`ALTER TABLE transfers ADD COLUMN paid_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE transfers SET free_amount = amount, paid_amount = 0 WHERE free_amount = 0 AND paid_amount = 0 AND amount > 0`); err != nil {
		return err
	}

	// 4. settled_receipts: free_amount, paid_amount.
	srCols, err := tableColumns(db, "settled_receipts")
	if err != nil {
		return err
	}
	if !srCols["free_amount"] {
		if _, err := db.Exec(`ALTER TABLE settled_receipts ADD COLUMN free_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !srCols["paid_amount"] {
		if _, err := db.Exec(`ALTER TABLE settled_receipts ADD COLUMN paid_amount INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE settled_receipts SET free_amount = amount, paid_amount = 0 WHERE free_amount = 0 AND paid_amount = 0 AND amount > 0`); err != nil {
		return err
	}
	return nil
}

// SettleDirect settles a verified dual-signed receipt directly inside the embedded ledger.
func (s *Server) SettleDirect(ctx context.Context, rcpt Receipt) (SettleResult, int, error) {
	if rcpt.Payload.Amount <= 0 {
		return SettleResult{}, http.StatusBadRequest, errors.New("정산 금액은 0보다 커야 합니다")
	}
	if err := rcpt.VerifyBoth(); err != nil {
		return SettleResult{}, http.StatusBadRequest, err
	}
	return s.settleReceiptTx(ctx, rcpt)
}

func (s *Server) handleCreateHold(w http.ResponseWriter, r *http.Request) {
	caller, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	var req CreateHoldRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, status, err := s.CreateHoldDirect(r.Context(), caller, req)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleGetHold(w http.ResponseWriter, r *http.Request) {
	caller, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	h, err := s.GetHoldDirect(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("에스크로 홀드를 찾을 수 없습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if caller != h.RequesterHub && caller != h.ProviderHub {
		writeErr(w, http.StatusForbidden, errors.New("홀드 당사자만 조회할 수 있습니다"))
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleAckHold(w http.ResponseWriter, r *http.Request) {
	caller, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	var req AckHoldRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, status, err := s.AckHoldDirect(r.Context(), r.PathValue("id"), caller, req)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleReleaseHold(w http.ResponseWriter, r *http.Request) {
	var req ReleaseHoldRequest
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req)

	// Allow admin token force-release OR party hub release.
	if s.AdminToken != "" {
		if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok &&
			subtle.ConstantTimeCompare([]byte(tok), []byte(s.AdminToken)) == 1 {
			h, status, err := s.ReleaseHoldDirect(r.Context(), r.PathValue("id"), "", req.Reason, true)
			if err != nil {
				writeErr(w, status, err)
				return
			}
			writeJSON(w, http.StatusOK, h)
			return
		}
	}

	caller, err := s.authenticateHub(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errLedgerTooManyTokens) {
			status = http.StatusServiceUnavailable
		}
		writeErr(w, status, err)
		return
	}
	h, status, err := s.ReleaseHoldDirect(r.Context(), r.PathValue("id"), caller, req.Reason, false)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleCaptureHold(w http.ResponseWriter, r *http.Request) {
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
	holdID := r.PathValue("id")
	if rcpt.Payload.HoldID == "" {
		rcpt.Payload.HoldID = holdID
	} else if rcpt.Payload.HoldID != holdID {
		writeErr(w, http.StatusBadRequest, errors.New("경로의 holdId와 영수증 holdId가 다릅니다"))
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
	res, status, err := s.settleReceiptTx(r.Context(), rcpt)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func newHoldID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "hold_" + hex.EncodeToString(b)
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
	ct, err := normalizeCreditType(req.CreditType)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	acc, err := s.GrantWithTypeDirect(r.Context(), req.HubID, req.Amount, ct, req.Note)
	if err != nil {
		if s.mOps != nil {
			s.mOps.With("grant", "error").Inc()
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, acc)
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
	return c.GrantWithType(ctx, adminToken, hubID, amount, CreditFree, note)
}

func (c *Client) GrantWithType(ctx context.Context, adminToken, hubID string, amount int64, creditType, note string) (Account, error) {
	var acc Account
	err := c.do(ctx, http.MethodPost, GrantPath, "Bearer "+adminToken, GrantRequest{
		HubID:      hubID,
		Amount:     amount,
		CreditType: creditType,
		Note:       note,
	}, &acc)
	return acc, err
}

func (c *Client) CreateHold(ctx context.Context, req CreateHoldRequest) (Hold, error) {
	var h Hold
	err := c.doHub(ctx, http.MethodPost, HoldPath, req, &h)
	return h, err
}

func (c *Client) GetHold(ctx context.Context, holdID string) (Hold, error) {
	var h Hold
	err := c.doHub(ctx, http.MethodGet, HoldPath+"/"+holdID, nil, &h)
	return h, err
}

func (c *Client) AckHold(ctx context.Context, holdID string, req AckHoldRequest) (Hold, error) {
	var h Hold
	err := c.doHub(ctx, http.MethodPost, HoldPath+"/"+holdID+"/ack", req, &h)
	return h, err
}

func (c *Client) ReleaseHold(ctx context.Context, holdID, reason string) (Hold, error) {
	var h Hold
	err := c.doHub(ctx, http.MethodPost, HoldPath+"/"+holdID+"/release", ReleaseHoldRequest{Reason: reason}, &h)
	return h, err
}

func (c *Client) CaptureHold(ctx context.Context, holdID string, rcpt Receipt) (SettleResult, error) {
	var res SettleResult
	err := c.doHub(ctx, http.MethodPost, HoldPath+"/"+holdID+"/capture", rcpt, &res)
	return res, err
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
