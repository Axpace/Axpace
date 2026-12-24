package hub_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/executor"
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

	// Verify automatic dual-signed receipt settlement updated balances asynchronously: 100 -> 85 and 100 -> 115!
	reqLC := &ledger.Client{URL: ledgerSrv.URL, Key: reqPriv}
	provLC := &ledger.Client{URL: ledgerSrv.URL, Key: provPriv}
	settleDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(settleDeadline) {
		rb, _ := reqLC.Balance(ctx)
		pb, _ := provLC.Balance(ctx)
		if rb.Balance == 85 && pb.Balance == 115 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	reqBal, err := reqLC.Balance(ctx)
	if err != nil || reqBal.Balance != 85 {
		t.Fatalf("requester balance = %+v, want 85 (err=%v)", reqBal, err)
	}
	provBal, err := provLC.Balance(ctx)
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
	// Updating rating for the same target agent replaces the single vote rather than inflating count.
	dc := &directory.Client{URL: dirSrv.URL, Key: reqPriv}
	if err := dc.SubmitRating(ctx, directory.RatingSubmission{
		TaskID: "another-task-from-same-rater", TargetHub: provID, Agent: "artist", Rating: "bad",
	}); err != nil {
		t.Fatalf("SubmitRating update failed: %v", err)
	}
	if err := dc.SubmitRating(ctx, directory.RatingSubmission{
		TaskID: "fake", TargetHub: provID, Agent: "nonexistent-agent", Rating: "good",
	}); err == nil {
		t.Fatal("expected rating for unregistered agent to be rejected")
	}
	_ = dc.SubmitRating(ctx, directory.RatingSubmission{
		TaskID: "restore-good", TargetHub: provID, Agent: "artist", Rating: "good",
	})

	found2, err := reqHub.Find(ctx, "아트", "", "")
	if err != nil || len(found2.Candidates) != 1 || found2.Candidates[0].GlobalGood != 1 || found2.Candidates[0].GlobalBad != 0 || found2.Candidates[0].Good != 1 {
		t.Fatalf("Find after rate = %+v, err=%v", found2.Candidates, err)
	}
}

func TestCreditsBaitAndSwitchPriceBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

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

	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provID := identity.HubIDOf(provPriv)
	provPub := httptest.NewUnstartedServer(nil)
	provPub.Start()
	defer provPub.Close()

	provHub, err := hub.New(hub.Options{
		Socket:    tempSock(t),
		HubID:     provID,
		Key:       provPriv,
		DB:        newDB(t),
		Public:    config.Public{URL: provPub.URL, Name: "bait"},
		Directory: config.Directory{URL: dirSrv.URL},
		Spaces: []config.Space{{
			Name:        "artist",
			Runner:      config.RunnerEcho,
			Description: "가격 변조 테스트",
			Publish: &config.Publish{
				Skill:    "테스트",
				Price:    0,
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
		t.Fatal(err)
	}

	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqHub, err := hub.New(hub.Options{
		Socket:    tempSock(t),
		HubID:     identity.HubIDOf(reqPriv),
		Key:       reqPriv,
		DB:        newDB(t),
		FilesDir:  filepath.Join(t.TempDir(), "files"),
		Directory: config.Directory{URL: dirSrv.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	reqLn, err := hub.Listen(tempSock(t))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = reqHub.Serve(ctx, reqLn) }()
	defer reqHub.Close(context.Background())

	found, err := reqHub.Find(ctx, "가격", "", "")
	if err != nil || len(found.Candidates) != 1 || found.Candidates[0].Price != 0 {
		t.Fatalf("Find = %+v, err=%v", found, err)
	}
	prop, err := reqHub.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: found.Candidates[0].Agent}},
		Text:       "hello",
	})
	if err != nil || prop.Candidates[0].Price != 0 || prop.MaxSpend != 0 {
		t.Fatalf("Propose = %+v, err=%v", prop, err)
	}

	// Provider silently jacks price from 0 to 500 before user confirms Choose!
	provHub.SetSpaces([]config.Space{{
		Name:        "artist",
		Runner:      config.RunnerEcho,
		Description: "가격 변조 테스트",
		Publish: &config.Publish{
			Skill:    "테스트",
			Price:    500,
			Approval: config.Approval{Default: config.ApproveAuto},
		},
	}})

	if _, _, err := reqHub.Choose(ctx, prop.ID, "1"); err == nil || !strings.Contains(err.Error(), "높아") {
		t.Fatalf("expected bait-and-switch price raise to be blocked, got err=%v", err)
	}
}

func TestCLIEscrowEnforcementRejectCancelSendFailAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Central ledger with initial grant 40.
	ledgerSrv := httptest.NewUnstartedServer(nil)
	ledgerSrv.Start()
	defer ledgerSrv.Close()
	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), ledgerSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.InitialGrant = 40
	ledgerSrv.Config.Handler = ls.Handler()

	// 1. Provider hub with priced manual-approval mailbox space (price=25) and free echo space (price=0).
	provDir := t.TempDir()
	provDBPath := filepath.Join(provDir, "prov.db")
	_, provPriv, _ := ed25519.GenerateKey(rand.Reader)
	provID := identity.HubIDOf(provPriv)

	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	provAddr := tmpLn.Addr().String()
	tmpLn.Close()

	provSpaces := []config.Space{
		{
			Name:        "designer",
			Runner:      config.RunnerMailbox,
			Cwd:         provDir,
			Description: "유료 디자인 스페이스",
			Publish: &config.Publish{
				Skill:    "디자인",
				Price:    25,
				Approval: config.Approval{Default: config.ApproveManual},
			},
		},
		{
			Name:        "free-echo",
			Runner:      config.RunnerEcho,
			Description: "무료 에코 스페이스",
			Publish: &config.Publish{
				Skill:    "무료 에코",
				Price:    0,
				Approval: config.Approval{Default: config.ApproveAuto},
			},
		},
	}

	startHub := func(dbPath, dir string, key ed25519.PrivateKey, pubAddr, ledgerURL string, spaces ...config.Space) (*hub.Hub, string, string, func()) {
		t.Helper()
		db, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		sock := tempSock(t)
		ln, err := hub.Listen(sock)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		var pubLn net.Listener
		var pub config.Public
		var pubURL string
		if pubAddr != "" {
			if pubLn, err = net.Listen("tcp", pubAddr); err != nil {
				ln.Close()
				db.Close()
				t.Fatal(err)
			}
			pubURL = "http://" + pubLn.Addr().String()
			pub.URL = pubURL
		}
		h, err := hub.New(hub.Options{
			Socket:       sock,
			HubID:        identity.HubIDOf(key),
			Key:          key,
			Public:       pub,
			Ledger:       config.Ledger{URL: ledgerURL},
			Spaces:       spaces,
			DB:           db,
			WorkDir:      filepath.Join(dir, "work"),
			FilesDir:     filepath.Join(dir, "files"),
			PollMin:      15 * time.Millisecond,
			PollMax:      60 * time.Millisecond,
			RefreshEvery: -1,
		})
		if err != nil {
			ln.Close()
			if pubLn != nil {
				pubLn.Close()
			}
			db.Close()
			t.Fatal(err)
		}
		hctx, hcancel := context.WithCancel(context.Background())
		done := make(chan struct{}, 2)
		waits := 1
		go func() { _ = h.Serve(hctx, ln); done <- struct{}{} }()
		if pubLn != nil {
			waits++
			go func() { _ = h.ServePublic(hctx, pubLn); done <- struct{}{} }()
		}
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			hcancel()
			for range waits {
				<-done
			}
			sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer scancel()
			_ = h.Close(sctx)
			db.Close()
		}
		t.Cleanup(stop)
		return h, sock, pubURL, stop
	}

	provHub1, provSock1, provURL, stopProv1 := startHub(provDBPath, provDir, provPriv, provAddr, ledgerSrv.URL, provSpaces...)

	// 2. Direct call without holdId MUST be rejected before execution.
	_, attackerPriv, _ := ed25519.GenerateKey(rand.Reader)
	tokNoHold, _ := identity.SignToken(attackerPriv, provURL+"/a/designer", "", time.Now())
	noHoldReq, _ := http.NewRequest(http.MethodPost, provURL+"/a/designer/message:send", strings.NewReader(`{
		"message": {"messageId": "m-nohold", "role": "ROLE_USER", "parts": [{"text": "no hold"}], "metadata": {"axpace/credits/maxSpend": 25}}
	}`))
	noHoldReq.Header.Set("Authorization", "Bearer "+tokNoHold)
	noHoldReq.Header.Set("Content-Type", "application/json")
	noHoldReq.Header.Set("A2A-Version", "1.0")
	noHoldResp, err := http.DefaultClient.Do(noHoldReq)
	if err != nil {
		t.Fatal(err)
	}
	var noHoldBody map[string]any
	_ = json.NewDecoder(noHoldResp.Body).Decode(&noHoldBody)
	noHoldResp.Body.Close()
	if raw, _ := json.Marshal(noHoldBody); !strings.Contains(string(raw), "REJECTED") && !strings.Contains(string(raw), "rejected") && !strings.Contains(string(raw), "홀드") {
		t.Fatalf("expected missing holdId to be rejected, got status=%d body=%s", noHoldResp.StatusCode, string(raw))
	}

	// 3. Attacker passing victim's holdId MUST be rejected WITHOUT releasing or acking victim's hold.
	_, victimPriv, _ := ed25519.GenerateKey(rand.Reader)
	victimLC := &ledger.Client{URL: ledgerSrv.URL, Key: victimPriv}
	victimHold, err := victimLC.CreateHold(ctx, ledger.CreateHoldRequest{
		ProviderHub: provID,
		Space:       "designer",
		Amount:      25,
	})
	if err != nil {
		t.Fatal(err)
	}
	tokSpoof, _ := identity.SignToken(attackerPriv, provURL+"/a/designer", "", time.Now())
	spoofReq, _ := http.NewRequest(http.MethodPost, provURL+"/a/designer/message:send", strings.NewReader(`{
		"message": {"messageId": "m-spoof", "role": "ROLE_USER", "parts": [{"text": "spoof"}], "metadata": {"axpace/credits/maxSpend": 25, "axpace/credits/holdId": "`+victimHold.HoldID+`"}}
	}`))
	spoofReq.Header.Set("Authorization", "Bearer "+tokSpoof)
	spoofReq.Header.Set("Content-Type", "application/json")
	spoofReq.Header.Set("A2A-Version", "1.0")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatal(err)
	}
	spoofResp.Body.Close()
	gotVictimHold, err := victimLC.GetHold(ctx, victimHold.HoldID)
	if err != nil || gotVictimHold.Status != ledger.HoldStatusActive || gotVictimHold.AcknowledgedAt != nil {
		t.Fatalf("victim hold should remain active & unacked after spoof attempt: %+v (err=%v)", gotVictimHold, err)
	}
	_, _ = victimLC.ReleaseHold(ctx, victimHold.HoldID, "cleanup")

	// 4. Requester hub with balance 40 (only enough for 1x 25-credit request).
	reqDir := t.TempDir()
	reqDBPath := filepath.Join(reqDir, "req.db")
	_, reqPriv, _ := ed25519.GenerateKey(rand.Reader)
	reqLC := &ledger.Client{URL: ledgerSrv.URL, Key: reqPriv}
	provLC := &ledger.Client{URL: ledgerSrv.URL, Key: provPriv}

	reqHub1, reqSock1, _, stopReq1 := startHub(reqDBPath, reqDir, reqPriv, "", ledgerSrv.URL)
	if _, err := reqHub1.AddPeer(ctx, provURL, "kim"); err != nil {
		t.Fatal(err)
	}

	// Free request (price=0) works unchanged and does not touch balance.
	freeProp, err := reqHub1.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/free-echo"}},
		Text:       "hello free",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, freeTask, err := reqHub1.Choose(ctx, freeProp.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	doneFree := waitTask(t, reqSock1, string(freeTask.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneFree.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("free task state = %s", doneFree.Status.State)
	}
	if b, _ := reqLC.Balance(ctx); b.Balance != 40 {
		t.Fatalf("balance after free task = %d, want 40", b.Balance)
	}

	// 5. Manual reject returns full hold (40 -> 15 -> 40).
	pReject, err := reqHub1.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "will be rejected",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, rejectTask, err := reqHub1.Choose(ctx, pReject.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	// Balance should immediately reflect active hold (40 - 25 = 15).
	if b, _ := reqLC.Balance(ctx); b.Balance != 15 {
		t.Fatalf("balance during hold = %d, want 15", b.Balance)
	}
	// While only 15 remains, a second 25-credit request must be blocked BEFORE reaching provider!
	pLow, err := reqHub1.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "insufficient balance request",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reqHub1.Choose(ctx, pLow.ID, "1"); err == nil || !strings.Contains(err.Error(), "부족") {
		t.Fatalf("expected insufficient balance error in Choose, got %v", err)
	}
	// Wait for first pending approval and verify only 1 pending approval exists (second never arrived).
	var pending []hub.PendingRequest
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Admin(ctx, provSock1, "/axpace/api/approvals", &pending) == nil && len(pending) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("expected exactly 1 pending approval on provider, got %d", len(pending))
	}
	if err := provHub1.Decide(ctx, a2a.TaskID(pending[0].TaskID), false, "no capacity"); err != nil {
		t.Fatal(err)
	}
	doneRej := waitTask(t, reqSock1, string(rejectTask.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneRej.Status.State != a2a.TaskStateRejected {
		t.Fatalf("rejected task state = %s, want rejected", doneRej.Status.State)
	}
	if b, _ := reqLC.Balance(ctx); b.Balance != 40 {
		t.Fatalf("balance after provider reject = %d, want 40", b.Balance)
	}

	// 6. Requester cancel while waiting for approval returns full hold (40 -> 15 -> 40).
	pCancel, err := reqHub1.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "will be canceled",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, cancelTask, err := reqHub1.Choose(ctx, pCancel.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	waitTask(t, reqSock1, string(cancelTask.ID), func(tk *a2a.Task) bool { return tk.Status.State == a2a.TaskStateWorking })
	cancelClient, err := hub.NewClient(ctx, reqSock1, "kim/designer", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cancelClient.CancelTask(ctx, &a2a.CancelTaskRequest{ID: cancelTask.ID}); err != nil {
		cancelClient.Destroy()
		t.Fatalf("cancel task: %v", err)
	}
	cancelClient.Destroy()
	refundDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(refundDeadline) {
		if b, _ := reqLC.Balance(ctx); b.Balance == 40 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b, _ := reqLC.Balance(ctx); b.Balance != 40 {
		t.Fatalf("balance after cancel = %d, want 40", b.Balance)
	}

	// 7. Restart BOTH hubs while paid request is pending approval -> approve -> complete -> settled ONCE via HoldID!
	pRec, err := reqHub1.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "survive restart and settle once",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, recTask, err := reqHub1.Choose(ctx, pRec.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	waitTask(t, reqSock1, string(recTask.ID), func(tk *a2a.Task) bool { return tk.Status.State == a2a.TaskStateWorking })
	var pendingRec []hub.PendingRequest
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Admin(ctx, provSock1, "/axpace/api/approvals", &pendingRec) == nil && len(pendingRec) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pendingRec) != 1 {
		t.Fatalf("expected 1 pending approval before restart, got %d", len(pendingRec))
	}
	remoteRecTaskID := pendingRec[0].TaskID

	// Restart both hubs!
	stopReq1()
	stopProv1()

	provHub2, provSock2, _, stopProv2 := startHub(provDBPath, provDir, provPriv, provAddr, ledgerSrv.URL, provSpaces...)
	if rep, err := provHub2.Recover(ctx); err != nil || rep.ApprovalsPending != 1 {
		t.Fatalf("prov recover = %+v, err=%v", rep, err)
	}
	reqHub2, reqSock2, _, stopReq2 := startHub(reqDBPath, reqDir, reqPriv, "", ledgerSrv.URL)
	if rep, err := reqHub2.Recover(ctx); err != nil || rep.PeersToResume != 1 {
		t.Fatalf("req recover = %+v, err=%v", rep, err)
	}
	bgCtx, bgCancel := context.WithCancel(ctx)
	defer bgCancel()
	go reqHub2.Background(bgCtx)

	if err := provHub2.Decide(ctx, a2a.TaskID(remoteRecTaskID), true, ""); err != nil {
		t.Fatalf("Decide after restart: %v", err)
	}
	q := url.Values{"space": {"designer"}, "status": {executor.WorkPending}, "wait": {"5"}}
	var items []executor.WorkItem
	if err := hub.Admin(ctx, provSock2, "/axpace/api/work?"+q.Encode(), &items); err != nil || len(items) != 1 {
		t.Fatalf("recovered mailbox work = %+v, err=%v", items, err)
	}
	if err := hub.AdminDo(ctx, provSock2, http.MethodPost, "/axpace/api/work/"+items[0].TaskID+"/done",
		hub.WorkDoneRequest{Text: "복구된 유료 작업 완료"}, nil); err != nil {
		t.Fatalf("work done: %v", err)
	}
	doneRec := waitTask(t, reqSock2, string(recTask.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneRec.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("recovered paid task state = %s", doneRec.Status.State)
	}
	settleDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(settleDeadline) {
		rb, _ := reqLC.Balance(ctx)
		pb, _ := provLC.Balance(ctx)
		if rb.Balance == 15 && pb.Balance == 65 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rb, _ := reqLC.Balance(ctx); rb.Balance != 15 {
		t.Fatalf("requester balance after recovered settle = %d, want 15 (no double deduction)", rb.Balance)
	}
	if pb, _ := provLC.Balance(ctx); pb.Balance != 65 {
		t.Fatalf("provider balance after recovered settle = %d, want 65", pb.Balance)
	}

	// 8. Recovered mailbox failure via `work fail` releases hold and restores requester balance.
	if _, err := ls.GrantDirect(ctx, identity.HubIDOf(reqPriv), 25, "test topup 1"); err != nil {
		t.Fatal(err)
	}
	pFail, err := reqHub2.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "fail after recovery",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, failExecTask, err := reqHub2.Choose(ctx, pFail.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	waitTask(t, reqSock2, string(failExecTask.ID), func(tk *a2a.Task) bool { return tk.Status.State == a2a.TaskStateWorking })
	var pendingFail []hub.PendingRequest
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Admin(ctx, provSock2, "/axpace/api/approvals", &pendingFail) == nil && len(pendingFail) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pendingFail) != 1 {
		t.Fatalf("expected 1 pending approval for fail test, got %d", len(pendingFail))
	}
	if err := provHub2.Decide(ctx, a2a.TaskID(pendingFail[0].TaskID), true, ""); err != nil {
		t.Fatal(err)
	}
	// Restart provider hub while task is sitting in mailbox -> recover -> fail via work/fail!
	stopProv2()
	provHub3, provSock3, _, stopProv3 := startHub(provDBPath, provDir, provPriv, provAddr, ledgerSrv.URL, provSpaces...)
	if rep, err := provHub3.Recover(ctx); err != nil || rep.MailboxRestored != 1 {
		t.Fatalf("prov3 recover = %+v, err=%v", rep, err)
	}
	var failItems []executor.WorkItem
	if err := hub.Admin(ctx, provSock3, "/axpace/api/work?"+q.Encode(), &failItems); err != nil || len(failItems) != 1 {
		t.Fatalf("recovered fail mailbox work = %+v, err=%v", failItems, err)
	}
	if err := hub.AdminDo(ctx, provSock3, http.MethodPost, "/axpace/api/work/"+failItems[0].TaskID+"/fail",
		map[string]string{"error": "execution failed"}, nil); err != nil {
		t.Fatalf("work fail: %v", err)
	}
	doneFailExec := waitTask(t, reqSock2, string(failExecTask.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneFailExec.Status.State != a2a.TaskStateFailed {
		t.Fatalf("failed work task state = %s, want failed", doneFailExec.Status.State)
	}
	refundDeadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(refundDeadline) {
		if b, _ := reqLC.Balance(ctx); b.Balance == 40 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b, _ := reqLC.Balance(ctx); b.Balance != 40 {
		t.Fatalf("balance after recovered work fail = %d, want 40", b.Balance)
	}

	// 9. Send failure (provider offline) automatically releases unacked hold (full refund).
	stopProv3()

	pSendFail, err := reqHub2.Propose(ctx, hub.ProposeRequest{
		Candidates: []store.Candidate{{Agent: "kim/designer"}},
		Text:       "provider is offline",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, failTask, err := reqHub2.Choose(ctx, pSendFail.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	doneFail := waitTask(t, reqSock2, string(failTask.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneFail.Status.State != a2a.TaskStateFailed {
		t.Fatalf("offline send task state = %s, want failed", doneFail.Status.State)
	}
	refundDeadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(refundDeadline) {
		if b, _ := reqLC.Balance(ctx); b.Balance == 40 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b, _ := reqLC.Balance(ctx); b.Balance != 40 {
		t.Fatalf("balance after send failure = %d, want 40 (full refund)", b.Balance)
	}
	stopReq2()
}
