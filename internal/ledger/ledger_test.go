package ledger_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
}
