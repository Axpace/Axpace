package hub_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/store"
)

func TestCreditsSettlementAndGlobalReputationE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Central ledger (initial grant 100).
	ledgerSrv := httptest.NewUnstartedServer(nil)
	ledgerSrv.Start()
	defer ledgerSrv.Close()
	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), ledgerSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.InitialGrant = 100
	ledgerSrv.Config.Handler = ls.Handler()

	// 2. Central directory.
	dirSrv := httptest.NewUnstartedServer(nil)
	dirSrv.Start()
	defer dirSrv.Close()
	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), dirSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = true
	dirSrv.Config.Handler = ds.Handler()

	// 3. Provider hub offering an echo space priced at 15 credits.
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provID := identity.HubIDOf(provPriv)
	provPub := httptest.NewUnstartedServer(nil)
	provPub.Start()
	defer provPub.Close()

	provSock := tempSock(t)
	provHub, err := hub.New(hub.Options{
		Socket:    provSock,
		HubID:     provID,
		Key:       provPriv,
		DB:        newDB(t),
		Public:    config.Public{URL: provPub.URL, Name: "kim"},
		Directory: config.Directory{URL: dirSrv.URL},
		Ledger:    config.Ledger{URL: ledgerSrv.URL},
		Spaces: []config.Space{{
			Name:        "artist",
			Runner:      config.RunnerEcho,
			Description: "유료 에코 아티스트",
			Publish: &config.Publish{
				Skill:    "유료 아트",
				Price:    15,
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provPub.Config.Handler = provHub.PublicHandler()
	defer provHub.Close(context.Background())

	if _, err := provHub.RegisterDirectory(ctx); err != nil {
		t.Fatalf("RegisterDirectory: %v", err)
	}

	// 4. Reject direct call whose maxSpend < price (0 < 15).
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	tok, _ := identity.SignToken(reqPriv, provPub.URL+"/a/artist", "", time.Now())
	lowReq, _ := http.NewRequest(http.MethodPost, provPub.URL+"/a/artist/message:send", strings.NewReader(`{
		"message": {"messageId": "m-low", "role": "ROLE_USER", "parts": [{"text": "cheap"}], "metadata": {"axpace/credits/maxSpend": 5}}
	}`))
	lowReq.Header.Set("Authorization", "Bearer "+tok)
	lowReq.Header.Set("Content-Type", "application/json")
	lowReq.Header.Set("A2A-Version", "1.0")
	lowResp, err := provPub.Client().Do(lowReq)
	if err != nil {
		t.Fatal(err)
	}
	var lowBody map[string]any
	_ = json.NewDecoder(lowResp.Body).Decode(&lowBody)
	lowResp.Body.Close()
	if raw, _ := json.Marshal(lowBody); !strings.Contains(string(raw), "REJECTED") && !strings.Contains(string(raw), "rejected") && !strings.Contains(string(raw), "낮습니다") {
		t.Fatalf("expected low maxSpend request to be rejected, got status=%d body=%s", lowResp.StatusCode, string(raw))
	}

	// 5. Requester hub finds via directory, chooses & sends (auto-attaches maxSpend=15).
	reqSock := tempSock(t)
	reqHub, err := hub.New(hub.Options{
		Socket:    reqSock,
		HubID:     identity.HubIDOf(reqPriv),
		Key:       reqPriv,
		DB:        newDB(t),
		FilesDir:  filepath.Join(t.TempDir(), "files"),
		Directory: config.Directory{URL: dirSrv.URL},
		Ledger:    config.Ledger{URL: ledgerSrv.URL},
		PollMin:   15 * time.Millisecond,
		PollMax:   50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqLn, err := hub.Listen(reqSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = reqHub.Serve(ctx, reqLn) }()
	defer reqHub.Close(context.Background())

	found, err := reqHub.Find(ctx, "아트", "", "")
	if err != nil || len(found.Candidates) != 1 || found.Candidates[0].Price != 15 {
		t.Fatalf("Find = %+v, err=%v", found, err)
	}
	prop, err := reqHub.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: found.Candidates[0].Agent}},
		Text:       "멋진 그림",
	})
	if err != nil {
		t.Fatal(err)
	}
	chosen, _, err := reqHub.Choose(ctx, prop.ID, "1")
	if err != nil {
		t.Fatal(err)
	}

	var ti hub.TaskInfo
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, reqSock, "/axpace/api/tasks/"+chosen.TaskID, &ti); err == nil && ti.Task.Status.State == a2a.TaskStateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ti.Task == nil || ti.Task.Status.State != a2a.TaskStateCompleted {
		b, _ := json.Marshal(ti.Task)
		t.Fatalf("task did not complete: %s", string(b))
	}

	// Verify automatic dual-signed receipt settlement updated balances: 100 -> 85 and 100 -> 115!
	reqBal, err := (&ledger.Client{URL: ledgerSrv.URL, Key: reqPriv}).Balance(ctx)
	if err != nil || reqBal.Balance != 85 {
		t.Fatalf("requester balance = %+v, want 85 (err=%v)", reqBal, err)
	}
	provBal, err := (&ledger.Client{URL: ledgerSrv.URL, Key: provPriv}).Balance(ctx)
	if err != nil || provBal.Balance != 115 {
		t.Fatalf("provider balance = %+v, want 115 (err=%v)", provBal, err)
	}

	// 6. Rate the task `good` -> verify synced to directory and reflected in Find!
	var rateRes struct {
		Synced bool `json:"synced"`
	}
	if err := hub.AdminDo(ctx, reqSock, http.MethodPost, "/axpace/api/rate", map[string]string{
		"task": chosen.TaskID, "rating": "good",
	}, &rateRes); err != nil || !rateRes.Synced {
		t.Fatalf("rate failed: res=%+v err=%v", rateRes, err)
	}

	found2, err := reqHub.Find(ctx, "아트", "", "")
	if err != nil || len(found2.Candidates) != 1 || found2.Candidates[0].GlobalGood != 1 || found2.Candidates[0].Good != 1 {
		t.Fatalf("Find after rate = %+v, err=%v", found2.Candidates, err)
	}
}
