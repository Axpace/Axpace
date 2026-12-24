package ledger_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
)

func TestLedgerEscrowLifecycle(t *testing.T) {
	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.InitialGrant = 50
	ls.AdminToken = "admin-secret"

	now := time.Now().Truncate(time.Second)
	ls.Now = func() time.Time { return now }

	srv := httptest.NewServer(ls.Handler())
	defer srv.Close()
	ls.URL = srv.URL

	_, reqKey, _ := ed25519.GenerateKey(rand.Reader)
	_, provKey, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	reqHub := identity.HubIDOf(reqKey)
	provHub := identity.HubIDOf(provKey)

	reqCli := &ledger.Client{URL: srv.URL, Key: reqKey, Now: func() time.Time { return now }}
	provCli := &ledger.Client{URL: srv.URL, Key: provKey, Now: func() time.Time { return now }}
	otherCli := &ledger.Client{URL: srv.URL, Key: otherKey, Now: func() time.Time { return now }}

	ctx := context.Background()

	// 1. Insufficient balance hold fails
	if _, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      60,
	}); err == nil {
		t.Fatal("expected hold over balance to fail")
	}

	// 2. Default TTL is 24h and unacknowledged hold can be released by requester (e.g. send failure)
	hUnacked, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotTTL := hUnacked.ExpiresAt.Sub(hUnacked.CreatedAt); gotTTL != 24*time.Hour {
		t.Fatalf("default hold TTL = %v, want 24h", gotTTL)
	}
	if hUnacked.AcknowledgedAt != nil {
		t.Fatalf("new hold should not be acknowledged yet: %+v", hUnacked)
	}
	if rel, err := reqCli.ReleaseHold(ctx, hUnacked.HoldID, "send failed"); err != nil || rel.Status != ledger.HoldStatusReleased {
		t.Fatalf("requester unacked release = %+v, err=%v", rel, err)
	}
	if bal, err := reqCli.Balance(ctx); err != nil || bal.Balance != 50 {
		t.Fatalf("balance after unacked release = %d (err=%v), want 50", bal.Balance, err)
	}

	// 3. Max TTL is capped at 7d; create valid hold of 30 out of 50
	h1, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      30,
		TTLSeconds:  30 * 24 * 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if h1.Status != ledger.HoldStatusActive || h1.Amount != 30 {
		t.Fatalf("unexpected hold: %+v", h1)
	}
	if gotTTL := h1.ExpiresAt.Sub(h1.CreatedAt); gotTTL != 7*24*time.Hour {
		t.Fatalf("max hold TTL = %v, want 7d", gotTTL)
	}

	bal, err := reqCli.Balance(ctx)
	if err != nil || bal.Balance != 20 {
		t.Fatalf("requester balance after hold = %d (err=%v), want 20", bal.Balance, err)
	}

	// Provider can inspect hold and acknowledge it
	got, err := provCli.GetHold(ctx, h1.HoldID)
	if err != nil || got.HoldID != h1.HoldID {
		t.Fatalf("provider GetHold = %+v, err=%v", got, err)
	}
	acked, err := provCli.AckHold(ctx, h1.HoldID, ledger.AckHoldRequest{
		TaskID:       "task-escrow-1",
		RequesterHub: reqHub,
		Space:        "review",
		MinAmount:    25,
	})
	if err != nil || acked.AcknowledgedAt == nil || acked.TaskID != "task-escrow-1" {
		t.Fatalf("AckHold = %+v, err=%v", acked, err)
	}
	// Replay with a different task ID must fail, while same task ID is idempotent.
	if _, err := provCli.AckHold(ctx, h1.HoldID, ledger.AckHoldRequest{
		TaskID:       "task-replay",
		RequesterHub: reqHub,
		Space:        "review",
	}); err == nil {
		t.Fatal("expected AckHold replay with different taskId to fail")
	}
	if _, err := provCli.AckHold(ctx, h1.HoldID, ledger.AckHoldRequest{
		TaskID:       "task-escrow-1",
		RequesterHub: reqHub,
		Space:        "review",
	}); err != nil {
		t.Fatalf("idempotent AckHold failed: %v", err)
	}

	// 4. Settle receipt referencing HoldID with amount 25 (partial capture refunds 5 to requester)
	rcpt := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID:       "task-escrow-1",
			RequesterHub: reqHub,
			ProviderHub:  provHub,
			Space:        "review",
			Amount:       25,
			CompletedAt:  now.Unix(),
			LedgerURL:    srv.URL,
			HoldID:       h1.HoldID,
		},
	}
	if err := rcpt.SignProvider(provKey); err != nil {
		t.Fatal(err)
	}
	if err := rcpt.SignRequester(reqKey); err != nil {
		t.Fatal(err)
	}
	res, err := reqCli.Settle(ctx, rcpt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Amount != 25 || res.AlreadySettled {
		t.Fatalf("unexpected settle result: %+v", res)
	}

	reqBalAfter, _ := reqCli.Balance(ctx)
	provBalAfter, _ := provCli.Balance(ctx)
	if reqBalAfter.Balance != 25 {
		t.Fatalf("requester balance after partial capture = %d, want 25", reqBalAfter.Balance)
	}
	if provBalAfter.Balance != 75 {
		t.Fatalf("provider balance after settle = %d, want 75", provBalAfter.Balance)
	}

	// 5. Create second hold, verify ack validation & requester lock after ack
	h2, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      10,
		TTLSeconds:  600,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Non-provider cannot ack; wrong requester/minAmount fails without locking hold.
	if _, err := otherCli.AckHold(ctx, h2.HoldID, ledger.AckHoldRequest{TaskID: "t2"}); err == nil {
		t.Fatal("non-provider should not ack hold")
	}
	if _, err := provCli.AckHold(ctx, h2.HoldID, ledger.AckHoldRequest{TaskID: "t2", RequesterHub: identity.HubIDOf(otherKey)}); err == nil {
		t.Fatal("mismatched requester should fail ack")
	}
	if _, err := provCli.AckHold(ctx, h2.HoldID, ledger.AckHoldRequest{TaskID: "t2", MinAmount: 20}); err == nil {
		t.Fatal("underfunded minAmount should fail ack")
	}
	if _, err := provCli.AckHold(ctx, h2.HoldID, ledger.AckHoldRequest{TaskID: "t2", RequesterHub: reqHub, Space: "review", MinAmount: 10}); err != nil {
		t.Fatalf("valid AckHold failed: %v", err)
	}
	// Requester cannot release an acknowledged hold before expiry
	if _, err := reqCli.ReleaseHold(ctx, h2.HoldID, "changed mind"); err == nil {
		t.Fatal("requester should not release acknowledged hold before expiry")
	}
	rel, err := provCli.ReleaseHold(ctx, h2.HoldID, "rejected")
	if err != nil || rel.Status != ledger.HoldStatusReleased {
		t.Fatalf("provider release = %+v, err=%v", rel, err)
	}
	reqBalFinal, _ := reqCli.Balance(ctx)
	if reqBalFinal.Balance != 25 {
		t.Fatalf("requester balance after release = %d, want 25", reqBalFinal.Balance)
	}

	// 6. Expired holds are automatically refunded on balance check and via sweep
	hExp1, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      10,
		TTLSeconds:  60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provCli.AckHold(ctx, hExp1.HoldID, ledger.AckHoldRequest{TaskID: "t-exp-1"}); err != nil {
		t.Fatal(err)
	}
	hExp2, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      5,
		TTLSeconds:  120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := reqCli.Balance(ctx); b.Balance != 10 {
		t.Fatalf("balance with two active holds = %d, want 10", b.Balance)
	}

	// Advance past hExp1 (60s) only: Balance lazily releases hExp1 (10 -> 20).
	now = now.Add(65 * time.Second)
	if b, err := reqCli.Balance(ctx); err != nil || b.Balance != 20 {
		t.Fatalf("balance after hExp1 expired = %d (err=%v), want 20", b.Balance, err)
	}
	if gotExp1, err := provCli.GetHold(ctx, hExp1.HoldID); err != nil || gotExp1.Status != ledger.HoldStatusReleased {
		t.Fatalf("expired hold status = %+v, err=%v", gotExp1, err)
	}

	// Advance past hExp2 (120s): background sweep ReleaseExpiredHolds releases hExp2 (20 -> 25).
	now = now.Add(65 * time.Second)
	nReleased, err := ls.ReleaseExpiredHolds(ctx)
	if err != nil || nReleased != 1 {
		t.Fatalf("ReleaseExpiredHolds = %d, err=%v, want 1", nReleased, err)
	}
	if b, err := reqCli.Balance(ctx); err != nil || b.Balance != 25 {
		t.Fatalf("balance after sweep = %d (err=%v), want 25", b.Balance, err)
	}
	if gotExp2, err := reqCli.GetHold(ctx, hExp2.HoldID); err != nil || gotExp2.Status != ledger.HoldStatusReleased {
		t.Fatalf("hExp2 after sweep = %+v, err=%v", gotExp2, err)
	}
}

func TestLedgerMigrateHoldsAcknowledgedAt(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-ledger.db")
	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE accounts (hub_id TEXT PRIMARY KEY, balance INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE holds (
			hold_id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL DEFAULT '',
			requester_hub TEXT NOT NULL,
			provider_hub TEXT NOT NULL,
			space TEXT NOT NULL,
			amount INTEGER NOT NULL,
			status TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
	`)
	rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	ls, err := ledger.Open(dbPath, "http://127.0.0.1:7792")
	if err != nil {
		t.Fatalf("Open legacy DB failed: %v", err)
	}
	defer ls.Close()

	_, reqKey, _ := ed25519.GenerateKey(rand.Reader)
	_, provKey, _ := ed25519.GenerateKey(rand.Reader)
	ls.InitialGrant = 50
	h, status, err := ls.CreateHoldDirect(context.Background(), identity.HubIDOf(reqKey), ledger.CreateHoldRequest{
		ProviderHub: identity.HubIDOf(provKey),
		Space:       "review",
		Amount:      10,
	})
	if err != nil || status != 200 || h.AcknowledgedAt != nil {
		t.Fatalf("CreateHoldDirect after migration = %+v (%d), err=%v", h, status, err)
	}
}
