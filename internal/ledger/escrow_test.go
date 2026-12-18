package ledger_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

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

	now := time.Now()
	ls.Now = func() time.Time { return now }

	srv := httptest.NewServer(ls.Handler())
	defer srv.Close()
	ls.URL = srv.URL

	_, reqKey, _ := ed25519.GenerateKey(rand.Reader)
	_, provKey, _ := ed25519.GenerateKey(rand.Reader)
	reqHub := identity.HubIDOf(reqKey)
	provHub := identity.HubIDOf(provKey)

	reqCli := &ledger.Client{URL: srv.URL, Key: reqKey, Now: func() time.Time { return now }}
	provCli := &ledger.Client{URL: srv.URL, Key: provKey, Now: func() time.Time { return now }}

	ctx := context.Background()

	// 1. Insufficient balance hold fails
	if _, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      60,
	}); err == nil {
		t.Fatal("expected hold over balance to fail")
	}

	// 2. Create valid hold of 30 out of 50
	h1, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      30,
		TTLSeconds:  600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if h1.Status != ledger.HoldStatusActive || h1.Amount != 30 {
		t.Fatalf("unexpected hold: %+v", h1)
	}

	bal, err := reqCli.Balance(ctx)
	if err != nil || bal.Balance != 20 {
		t.Fatalf("requester balance after hold = %d (err=%v), want 20", bal.Balance, err)
	}

	// Provider can inspect hold
	got, err := provCli.GetHold(ctx, h1.HoldID)
	if err != nil || got.HoldID != h1.HoldID {
		t.Fatalf("provider GetHold = %+v, err=%v", got, err)
	}

	// 3. Settle receipt referencing HoldID with amount 25 (partial capture refunds 5 to requester)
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

	// 4. Create second hold and release by provider
	h2, err := reqCli.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provHub,
		Space:       "review",
		Amount:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Requester cannot release before expiry
	if _, err := reqCli.ReleaseHold(ctx, h2.HoldID, "changed mind"); err == nil {
		t.Fatal("requester should not release hold before expiry")
	}
	rel, err := provCli.ReleaseHold(ctx, h2.HoldID, "rejected")
	if err != nil || rel.Status != ledger.HoldStatusReleased {
		t.Fatalf("provider release = %+v, err=%v", rel, err)
	}
	reqBalFinal, _ := reqCli.Balance(ctx)
	if reqBalFinal.Balance != 25 {
		t.Fatalf("requester balance after release = %d, want 25", reqBalFinal.Balance)
	}
}
