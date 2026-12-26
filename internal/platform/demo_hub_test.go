package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/axpace/axpace/internal/platform"
)

func TestDemoHubRegistersAndServesEndToEnd(t *testing.T) {
	ts := httptest.NewUnstartedServer(nil)
	ps, err := platform.Open(platform.Config{
		URL:          "http://" + ts.Listener.Addr().String(),
		WebURL:       "https://axpace.app",
		DataDir:      t.TempDir(),
		InitialGrant: 100,
		AllowHTTP:    true,
		AllowDevAuth: true,
		DemoHub:      true,
	})
	if err != nil {
		ts.Close()
		t.Fatal(err)
	}
	defer ps.Close()

	ts.Config.Handler = ps.Handler()
	ts.Start()
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := ps.StartDemoHub(ctx); err != nil {
		t.Fatal(err)
	}
	demoHubID := ps.DemoHubID()
	if demoHubID == "" {
		t.Fatal("expected non-empty DemoHubID")
	}

	// Wait until relay connects and directory lists both demo Spaces.
	var (
		foundFree   bool
		foundEscrow bool
		healthOK    bool
	)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		foundFree, foundEscrow, healthOK = false, false, false

		hResp, err := http.Get(ts.URL + "/healthz")
		if err == nil {
			var h struct {
				ConnectedHubs int `json:"connectedHubs"`
				Hubs          int `json:"hubs"`
				Agents        int `json:"agents"`
			}
			_ = json.NewDecoder(hResp.Body).Decode(&h)
			hResp.Body.Close()
			healthOK = h.ConnectedHubs == 1 && h.Hubs == 1 && h.Agents == 2
		}

		sResp, err := http.Get(ts.URL + "/v1/search?limit=10")
		if err == nil {
			var hits []struct {
				HubID string `json:"hubId"`
				Agent string `json:"agent"`
			}
			_ = json.NewDecoder(sResp.Body).Decode(&hits)
			sResp.Body.Close()
			for _, hit := range hits {
				if hit.HubID != demoHubID {
					continue
				}
				switch hit.Agent {
				case "sandbox-echo":
					foundFree = true
				case "escrow-demo":
					foundEscrow = true
				}
			}
		}

		if foundFree && foundEscrow && healthOK {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !healthOK || !foundFree || !foundEscrow {
		t.Fatalf("demo hub not ready: healthOK=%v foundFree=%v foundEscrow=%v", healthOK, foundFree, foundEscrow)
	}

	// Sign in via dev-login and verify initial grant (100 free, 0 paid).
	tok := devLogin(t, ts.URL, "demo-buyer@axpace.app", "Demo Buyer")
	bal := getBuyerBalance(t, ts.URL, tok)
	if bal.FreeBalance != 100 || bal.PaidBalance != 0 || bal.Balance != 100 {
		t.Fatalf("initial balance = %+v, want free=100 paid=0", bal)
	}

	// 1. Place free order on sandbox-echo with /image axpace -> PNG artifact, no charge.
	freeOrder := createOrderAndWait(t, ts.URL, tok, demoHubID, "sandbox-echo", "/image axpace")
	if freeOrder.State != "completed" {
		t.Fatalf("sandbox-echo state = %q, err = %q", freeOrder.State, freeOrder.ErrorText)
	}
	if freeOrder.Price != 0 {
		t.Fatalf("sandbox-echo price = %d, want 0", freeOrder.Price)
	}
	hasPNG := false
	for _, art := range freeOrder.Artifacts {
		if art.MediaType == "image/png" && art.DataBase64 != "" {
			hasPNG = true
			break
		}
	}
	if !hasPNG {
		t.Fatalf("expected image/png artifact from sandbox-echo, got %+v", freeOrder.Artifacts)
	}
	bal = getBuyerBalance(t, ts.URL, tok)
	if bal.FreeBalance != 100 || bal.PaidBalance != 0 {
		t.Fatalf("balance after free order = %+v, want free=100 paid=0", bal)
	}

	// 2. Place paid order on escrow-demo (10 cr) -> escrow hold, settlement, free -> free transfer.
	paidOrder := createOrderAndWait(t, ts.URL, tok, demoHubID, "escrow-demo", "escrow test")
	if paidOrder.State != "completed" || !paidOrder.Settled {
		t.Fatalf("escrow-demo order not completed/settled: %+v", paidOrder)
	}
	if paidOrder.Price != 10 || paidOrder.HoldID == "" {
		t.Fatalf("unexpected escrow-demo pricing/hold: price=%d holdId=%q", paidOrder.Price, paidOrder.HoldID)
	}
	bal = getBuyerBalance(t, ts.URL, tok)
	if bal.FreeBalance != 90 || bal.PaidBalance != 0 || bal.Balance != 90 {
		t.Fatalf("balance after paid order = %+v, want free=90 paid=0", bal)
	}
	demoAcc, err := ps.Ledger.BalanceDirect(ctx, demoHubID)
	if err != nil {
		t.Fatal(err)
	}
	if demoAcc.FreeBalance != 10 || demoAcc.PaidBalance != 0 || demoAcc.Balance != 10 {
		t.Fatalf("demo hub balance = %+v, want free=10 paid=0", demoAcc)
	}
}

type balancePayload struct {
	Balance     int64 `json:"balance"`
	FreeBalance int64 `json:"freeBalance"`
	PaidBalance int64 `json:"paidBalance"`
}

func getBuyerBalance(t *testing.T, baseURL, tok string) balancePayload {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/credits/balance", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("balance status = %d", resp.StatusCode)
	}
	var out balancePayload
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func createOrderAndWait(t *testing.T, baseURL, tok, targetHubID, agent, prompt string) platform.Order {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"targetHubId": targetHubID,
		"agent":       agent,
		"prompt":      prompt,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/orders", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ord platform.Order
	_ = json.NewDecoder(resp.Body).Decode(&ord)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create order (%s) status = %d", agent, resp.StatusCode)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		gReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/orders/"+ord.ID, nil)
		gReq.Header.Set("Authorization", "Bearer "+tok)
		gResp, err := http.DefaultClient.Do(gReq)
		if err != nil {
			t.Fatal(err)
		}
		var cur platform.Order
		_ = json.NewDecoder(gResp.Body).Decode(&cur)
		gResp.Body.Close()
		if cur.State == "completed" || cur.State == "failed" || cur.State == "rejected" || cur.State == "canceled" {
			if cur.Price == 0 || cur.State != "completed" || cur.Settled {
				return cur
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("order %s (%s) did not reach settled terminal state", ord.ID, agent)
	return platform.Order{}
}
