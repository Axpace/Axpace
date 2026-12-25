package ledger_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
)

func TestReceiptDualSignAndTamperDetection(t *testing.T) {
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)

	r := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID:       "task-1",
			RequesterHub: identity.HubIDOf(reqPriv),
			ProviderHub:  identity.HubIDOf(provPriv),
			Space:        "artist",
			Amount:       25,
			CompletedAt:  time.Now().Unix(),
		},
	}
	if err := r.SignProvider(nil); err == nil {
		t.Fatal("expected nil priv key error")
	}
	if err := r.SignProvider(otherPriv); err == nil {
		t.Fatal("expected error signing provider with wrong key")
	}
	if err := r.SignProvider(provPriv); err != nil {
		t.Fatal(err)
	}
	if err := r.VerifyBoth(); err == nil {
		t.Fatal("expected VerifyBoth to fail without requester signature")
	}
	if err := r.SignRequester(reqPriv); err != nil {
		t.Fatal(err)
	}
	if err := r.VerifyBoth(); err != nil {
		t.Fatalf("VerifyBoth failed: %v", err)
	}
	// Tampering with amount breaks signature verification.
	r.Payload.Amount = 999
	if err := r.VerifyBoth(); err == nil {
		t.Fatal("expected tampered receipt to fail verification")
	}
}

func TestLedgerSettleIdempotentInsufficientAndGrant(t *testing.T) {
	ctx := context.Background()
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqID := identity.HubIDOf(reqPriv)
	provID := identity.HubIDOf(provPriv)

	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.InitialGrant = 50
	ls.AdminToken = "adm-secret"
	srv.Config.Handler = ls.Handler()

	reqC := &ledger.Client{URL: srv.URL, Key: reqPriv, HTTP: srv.Client()}
	provC := &ledger.Client{URL: srv.URL, Key: provPriv, HTTP: srv.Client()}

	acc, err := reqC.Balance(ctx)
	if err != nil || acc.Balance != 50 {
		t.Fatalf("initial balance = %+v, %v", acc, err)
	}

	makeReceipt := func(id string, amt int64) ledger.Receipt {
		r := ledger.Receipt{
			Payload: ledger.ReceiptPayload{
				TaskID: id, RequesterHub: reqID, ProviderHub: provID,
				Space: "artist", Amount: amt, CompletedAt: time.Now().Unix(),
				LedgerURL: srv.URL,
			},
		}
		if err := r.SignProvider(provPriv); err != nil {
			t.Fatal(err)
		}
		if err := r.SignRequester(reqPriv); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Settle 30 credits.
	res, err := reqC.Settle(ctx, makeReceipt("t1", 30))
	if err != nil || res.AlreadySettled || res.Amount != 30 {
		t.Fatalf("Settle t1 = %+v, %v", res, err)
	}
	// Duplicate settle is idempotent (no double charge).
	res2, err := provC.Settle(ctx, makeReceipt("t1", 30))
	if err != nil || !res2.AlreadySettled {
		t.Fatalf("duplicate settle = %+v, %v", res2, err)
	}
	rb, _ := reqC.Balance(ctx)
	pb, _ := provC.Balance(ctx)
	if rb.Balance != 20 || pb.Balance != 80 {
		t.Fatalf("balances after t1: req=%d prov=%d, want 20/80", rb.Balance, pb.Balance)
	}

	// Insufficient balance (20 < 40).
	if _, err := reqC.Settle(ctx, makeReceipt("t2", 40)); err == nil || !strings.Contains(err.Error(), "부족") {
		t.Fatalf("expected insufficient balance error, got %v", err)
	}

	// Admin grant + settle t2.
	if _, err := reqC.Grant(ctx, "wrong", reqID, 100, ""); err == nil {
		t.Fatal("expected wrong admin token to fail")
	}
	gacc, err := reqC.Grant(ctx, "adm-secret", reqID, 100, "topup")
	if err != nil || gacc.Balance != 120 {
		t.Fatalf("Grant = %+v, %v", gacc, err)
	}
	if _, err := reqC.Settle(ctx, makeReceipt("t2", 40)); err != nil {
		t.Fatalf("Settle t2 after grant: %v", err)
	}
	hist, err := provC.History(ctx, 10)
	if err != nil || len(hist) < 2 {
		t.Fatalf("History = %+v, %v", hist, err)
	}

	// Reject amount == 0 receipts.
	zeroR := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t-zero", RequesterHub: reqID, ProviderHub: provID,
			Space: "artist", Amount: 0, CompletedAt: time.Now().Unix(), LedgerURL: srv.URL,
		},
	}
	if err := zeroR.SignProvider(provPriv); err == nil {
		t.Fatal("expected SignProvider to reject amount=0")
	}

	// Reject cross-ledger replay (wrong or missing LedgerURL).
	otherLedgerR := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t-other-ledger", RequesterHub: reqID, ProviderHub: provID,
			Space: "artist", Amount: 5, CompletedAt: time.Now().Unix(), LedgerURL: "https://other-ledger.example.com",
		},
	}
	_ = otherLedgerR.SignProvider(provPriv)
	_ = otherLedgerR.SignRequester(reqPriv)
	if _, err := reqC.Settle(ctx, otherLedgerR); err == nil || !strings.Contains(err.Error(), "일치하지 않습니다") {
		t.Fatalf("expected cross-ledger rejection, got %v", err)
	}

	// Same task_id + same provider with different payload returns 409 Conflict (no squatting).
	tamperedDup := makeReceipt("t1", 99)
	if _, err := reqC.Settle(ctx, tamperedDup); err == nil || !strings.Contains(err.Error(), "다릅니다") {
		t.Fatalf("expected conflict on differing receipt for same provider/task, got %v", err)
	}

	// Different provider using the same task_id "t1" settles independently (scoped by provider_hub).
	_, prov2Priv, _ := ed25519.GenerateKey(rand.Reader)
	prov2ID := identity.HubIDOf(prov2Priv)
	rOtherProv := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t1", RequesterHub: reqID, ProviderHub: prov2ID,
			Space: "music", Amount: 10, CompletedAt: time.Now().Unix(), LedgerURL: srv.URL,
		},
	}
	_ = rOtherProv.SignProvider(prov2Priv)
	_ = rOtherProv.SignRequester(reqPriv)
	if res3, err := reqC.Settle(ctx, rOtherProv); err != nil || res3.AlreadySettled || res3.Amount != 10 {
		t.Fatalf("different provider with same task_id failed: res=%+v err=%v", res3, err)
	}

	// Prevent int64 overflow on Grant and Settle.
	if _, err := reqC.Grant(ctx, "adm-secret", reqID, math.MaxInt64, "overflow"); err == nil || !strings.Contains(err.Error(), "초과") {
		t.Fatalf("expected grant overflow error, got %v", err)
	}
	if _, err := reqC.Grant(ctx, "adm-secret", prov2ID, math.MaxInt64-100, "near-max"); err != nil {
		t.Fatalf("near-max grant failed: %v", err)
	}
	if _, err := reqC.Grant(ctx, "adm-secret", reqID, 500, "fund"); err != nil {
		t.Fatalf("fund grant failed: %v", err)
	}
	overflowSettle := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t-ovf", RequesterHub: reqID, ProviderHub: prov2ID,
			Space: "music", Amount: 200, CompletedAt: time.Now().Unix(), LedgerURL: srv.URL,
		},
	}
	_ = overflowSettle.SignProvider(prov2Priv)
	_ = overflowSettle.SignRequester(reqPriv)
	if _, err := reqC.Settle(ctx, overflowSettle); err == nil || !strings.Contains(err.Error(), "초과") {
		t.Fatalf("expected settle overflow error, got %v", err)
	}
}

func TestFreeAndPaidCreditsMixedHoldRefundPartialSettleAndMigration(t *testing.T) {
	ctx := context.Background()
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqID := identity.HubIDOf(reqPriv)
	provID := identity.HubIDOf(provPriv)

	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	now := time.Now().Truncate(time.Second)
	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.InitialGrant = 0
	ls.AdminToken = "adm-secret"
	ls.Now = func() time.Time { return now }
	srv.Config.Handler = ls.Handler()

	reqC := &ledger.Client{URL: srv.URL, Key: reqPriv, HTTP: srv.Client(), Now: func() time.Time { return now }}
	provC := &ledger.Client{URL: srv.URL, Key: provPriv, HTTP: srv.Client(), Now: func() time.Time { return now }}

	// 1. Grant 30 free + 50 paid -> verify separate balances.
	if _, err := reqC.GrantWithType(ctx, "adm-secret", reqID, 30, ledger.CreditFree, "starter"); err != nil {
		t.Fatal(err)
	}
	if _, err := reqC.GrantWithType(ctx, "adm-secret", reqID, 50, ledger.CreditPaid, "topup"); err != nil {
		t.Fatal(err)
	}
	if _, err := reqC.GrantWithType(ctx, "adm-secret", reqID, 10, "invalid", "bad"); err == nil {
		t.Fatal("expected invalid creditType to fail")
	}
	acc, err := reqC.Balance(ctx)
	if err != nil || acc.Balance != 80 || acc.FreeBalance != 30 || acc.PaidBalance != 50 {
		t.Fatalf("initial split balance = %+v, err=%v", acc, err)
	}

	// 2. Mixed hold of 45 deducts free first (30 free + 15 paid) and full release restores exact buckets.
	hCancel, err := reqC.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provID,
		Space:       "review",
		Amount:      45,
		TTLSeconds:  600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hCancel.FreeAmount != 30 || hCancel.PaidAmount != 15 {
		t.Fatalf("mixed hold split = free:%d paid:%d, want 30/15", hCancel.FreeAmount, hCancel.PaidAmount)
	}
	if b, _ := reqC.Balance(ctx); b.Balance != 35 || b.FreeBalance != 0 || b.PaidBalance != 35 {
		t.Fatalf("balance during mixed hold = %+v, want 35 (0/35)", b)
	}
	if _, err := reqC.ReleaseHold(ctx, hCancel.HoldID, "canceled"); err != nil {
		t.Fatal(err)
	}
	if b, _ := reqC.Balance(ctx); b.Balance != 80 || b.FreeBalance != 30 || b.PaidBalance != 50 {
		t.Fatalf("balance after mixed hold cancel = %+v, want 80 (30/50)", b)
	}

	// 3. Mixed hold of 45 (30 free + 15 paid) with partial settle of 38:
	//    free-first consumes 30 free + 8 paid, refunds 0 free + 7 paid to requester,
	//    and preserves credit type on provider (+30 free, +8 paid).
	hPartial1, err := reqC.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provID,
		Space:       "review",
		Amount:      45,
		TTLSeconds:  600,
	})
	if err != nil {
		t.Fatal(err)
	}
	rcpt1 := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t-mix-1", RequesterHub: reqID, ProviderHub: provID,
			Space: "review", Amount: 38, CompletedAt: now.Unix(), LedgerURL: srv.URL, HoldID: hPartial1.HoldID,
		},
	}
	_ = rcpt1.SignProvider(provPriv)
	_ = rcpt1.SignRequester(reqPriv)
	res1, err := reqC.Settle(ctx, rcpt1)
	if err != nil || res1.FreeAmount != 30 || res1.PaidAmount != 8 {
		t.Fatalf("partial settle 1 = %+v, err=%v", res1, err)
	}
	if rb, _ := reqC.Balance(ctx); rb.Balance != 42 || rb.FreeBalance != 0 || rb.PaidBalance != 42 {
		t.Fatalf("req balance after partial settle 1 = %+v, want 42 (0/42)", rb)
	}
	if pb, _ := provC.Balance(ctx); pb.Balance != 38 || pb.FreeBalance != 30 || pb.PaidBalance != 8 {
		t.Fatalf("prov balance after partial settle 1 = %+v, want 38 (30/8)", pb)
	}

	// 4. Grant 20 free to requester (now 20 free + 42 paid = 62), hold 40 (20 free + 20 paid),
	//    partial settle 12 -> consumes 12 free + 0 paid, refunds 8 free + 20 paid!
	if _, err := reqC.GrantWithType(ctx, "adm-secret", reqID, 20, ledger.CreditFree, "bonus"); err != nil {
		t.Fatal(err)
	}
	hPartial2, err := reqC.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provID,
		Space:       "review",
		Amount:      40,
		TTLSeconds:  600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hPartial2.FreeAmount != 20 || hPartial2.PaidAmount != 20 {
		t.Fatalf("hPartial2 split = %d/%d, want 20/20", hPartial2.FreeAmount, hPartial2.PaidAmount)
	}
	rcpt2 := ledger.Receipt{
		Payload: ledger.ReceiptPayload{
			TaskID: "t-mix-2", RequesterHub: reqID, ProviderHub: provID,
			Space: "review", Amount: 12, CompletedAt: now.Unix(), LedgerURL: srv.URL, HoldID: hPartial2.HoldID,
		},
	}
	_ = rcpt2.SignProvider(provPriv)
	_ = rcpt2.SignRequester(reqPriv)
	res2, err := reqC.Settle(ctx, rcpt2)
	if err != nil || res2.FreeAmount != 12 || res2.PaidAmount != 0 {
		t.Fatalf("partial settle 2 = %+v, err=%v", res2, err)
	}
	if rb, _ := reqC.Balance(ctx); rb.Balance != 50 || rb.FreeBalance != 8 || rb.PaidBalance != 42 {
		t.Fatalf("req balance after partial settle 2 = %+v, want 50 (8/42)", rb)
	}
	if pb, _ := provC.Balance(ctx); pb.Balance != 50 || pb.FreeBalance != 42 || pb.PaidBalance != 8 {
		t.Fatalf("prov balance after partial settle 2 = %+v, want 50 (42/8)", pb)
	}

	// 5. Expired mixed hold auto-refunds exact free & paid portions.
	hExp, err := reqC.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provID,
		Space:       "review",
		Amount:      18, // 8 free + 10 paid
		TTLSeconds:  60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hExp.FreeAmount != 8 || hExp.PaidAmount != 10 {
		t.Fatalf("hExp split = %d/%d, want 8/10", hExp.FreeAmount, hExp.PaidAmount)
	}
	now = now.Add(65 * time.Second)
	if rb, err := reqC.Balance(ctx); err != nil || rb.Balance != 50 || rb.FreeBalance != 8 || rb.PaidBalance != 42 {
		t.Fatalf("req balance after expired mixed hold = %+v, err=%v", rb, err)
	}

	// 6. History exposes freeAmount / paidAmount breakdown.
	hist, err := reqC.History(ctx, 20)
	if err != nil || len(hist) == 0 {
		t.Fatalf("history = %+v, err=%v", hist, err)
	}
	foundSettle1 := false
	for _, tr := range hist {
		if tr.TaskID == "t-mix-1" && tr.Kind == "settle" {
			foundSettle1 = true
			if tr.FreeAmount != 30 || tr.PaidAmount != 8 {
				t.Fatalf("settle transfer breakdown = %+v, want free=30 paid=8", tr)
			}
		}
	}
	if !foundSettle1 {
		t.Fatalf("t-mix-1 settle transfer not found in history: %+v", hist)
	}

	// 7. Legacy DB migration preserves total balances by moving legacy balance -> free_balance.
	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", "file:"+legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	nowNS := now.UnixNano()
	_, err = rawDB.Exec(`
		CREATE TABLE accounts (hub_id TEXT PRIMARY KEY, balance INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE settled_receipts (task_id TEXT NOT NULL, requester_hub TEXT NOT NULL, provider_hub TEXT NOT NULL, space TEXT NOT NULL, amount INTEGER NOT NULL, completed_at INTEGER NOT NULL, data BLOB NOT NULL, settled_at INTEGER NOT NULL, PRIMARY KEY (provider_hub, task_id));
		CREATE TABLE transfers (id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL DEFAULT '', from_hub TEXT NOT NULL, to_hub TEXT NOT NULL, amount INTEGER NOT NULL, kind TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL);
		CREATE TABLE holds (hold_id TEXT PRIMARY KEY, task_id TEXT NOT NULL DEFAULT '', requester_hub TEXT NOT NULL, provider_hub TEXT NOT NULL, space TEXT NOT NULL, amount INTEGER NOT NULL, status TEXT NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
	`)
	if err == nil {
		_, err = rawDB.Exec(`INSERT INTO accounts (hub_id, balance, updated_at) VALUES (?, 135, ?)`, reqID, nowNS)
	}
	if err == nil {
		_, err = rawDB.Exec(`INSERT INTO holds (hold_id, task_id, requester_hub, provider_hub, space, amount, status, created_at, expires_at, updated_at) VALUES ('hold_legacy', 't-leg', ?, ?, 'review', 15, 'active', ?, ?, ?)`,
			reqID, provID, nowNS, now.Add(time.Hour).UnixNano(), nowNS)
	}
	if err == nil {
		_, err = rawDB.Exec(`INSERT INTO transfers (task_id, from_hub, to_hub, amount, kind, note, at) VALUES ('', 'system', ?, 150, 'grant', '초기 지급', ?)`, reqID, nowNS)
	}
	rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	migrated, err := ledger.Open(legacyPath, srv.URL)
	if err != nil {
		t.Fatalf("Open migrated DB: %v", err)
	}
	defer migrated.Close()
	mAcc, err := migrated.BalanceDirect(ctx, reqID)
	if err != nil || mAcc.Balance != 135 || mAcc.FreeBalance != 135 || mAcc.PaidBalance != 0 {
		t.Fatalf("migrated account = %+v, err=%v, want 135 (135/0)", mAcc, err)
	}
	// Releasing migrated active hold restores 15 into free_balance -> 150 total.
	if _, _, err := migrated.ReleaseHoldDirect(ctx, "hold_legacy", provID, "migrated release", false); err != nil {
		t.Fatalf("release migrated hold: %v", err)
	}
	mAcc2, err := migrated.BalanceDirect(ctx, reqID)
	if err != nil || mAcc2.Balance != 150 || mAcc2.FreeBalance != 150 || mAcc2.PaidBalance != 0 {
		t.Fatalf("migrated account after hold release = %+v, err=%v, want 150 (150/0)", mAcc2, err)
	}
}
