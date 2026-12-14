package hub_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

func startRecoverableHub(t *testing.T, dbPath, dir string, key ed25519.PrivateKey, pubAddr string, spaces ...config.Space) (h *hub.Hub, sock, publicURL string, stop func()) {
	t.Helper()
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sock = tempSock(t)
	ln, err := hub.Listen(sock)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	var pubLn net.Listener
	var pub config.Public
	if pubAddr != "" {
		if pubLn, err = net.Listen("tcp", pubAddr); err != nil {
			ln.Close()
			db.Close()
			t.Fatal(err)
		}
		publicURL = "http://" + pubLn.Addr().String()
		pub.URL = publicURL
	}
	opts := hub.Options{
		Socket: sock, HubID: identity.HubIDOf(key), Key: key, Public: pub, MaxHops: 3, Spaces: spaces,
		DB: db, WorkDir: filepath.Join(dir, "work"), FilesDir: filepath.Join(dir, "files"),
		PollMin: 20 * time.Millisecond, PollMax: 100 * time.Millisecond, RefreshEvery: -1,
	}
	h, err = hub.New(opts)
	if err != nil {
		ln.Close()
		if pubLn != nil {
			pubLn.Close()
		}
		db.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	waits := 1
	go func() { _ = h.Serve(ctx, ln); done <- struct{}{} }()
	if pubLn != nil {
		waits++
		go func() { _ = h.ServePublic(ctx, pubLn); done <- struct{}{} }()
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		for range waits {
			<-done
		}
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = h.Close(sctx)
		db.Close()
	}
	t.Cleanup(stop)
	return h, sock, publicURL, stop
}

func sendAsync(t *testing.T, sock, to, text string) *a2a.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := hub.NewClient(ctx, sock, to, hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text)),
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		t.Fatalf("sendAsync %s: %v", to, err)
	}
	return res.(*a2a.Task)
}

// Local mailbox tasks (submitted/working) and input-required tasks survive a hub restart.
func TestRecoverLocalMailboxAndInputRequired(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "axpace.db")
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	spaces := []config.Space{
		{Name: "codex", Runner: config.RunnerMailbox, Cwd: dir},
		{Name: "claude", Runner: config.RunnerMailbox, Cwd: dir},
	}

	// Run #1: enqueue one pending task for codex, and move one task for claude to input-required.
	_, sock1, _, stop1 := startRecoverableHub(t, dbPath, dir, key, "", spaces...)
	tCodex := sendAsync(t, sock1, "codex", "재시작 전 일감")
	tClaude := sendAsync(t, sock1, "claude", "질문이 필요한 일감")

	// Wait until both tasks sit in their mailboxes, then make claude ask a question.
	var items []executor.WorkItem
	if err := hub.Admin(ctx, sock1, "/axpace/api/work?space=claude&status=pending&wait=5", &items); err != nil || len(items) != 1 {
		t.Fatalf("claude work = %+v %v", items, err)
	}
	if err := hub.AdminDo(ctx, sock1, http.MethodPost, "/axpace/api/work/"+string(tClaude.ID)+"/ask", map[string]string{"question": "어느 환경인가요?"}, nil); err != nil {
		t.Fatalf("ask: %v", err)
	}
	if err := hub.Admin(ctx, sock1, "/axpace/api/work?space=codex&status=pending&wait=5", &items); err != nil || len(items) != 1 {
		t.Fatalf("codex work = %+v %v", items, err)
	}

	// Simulate hub restart.
	stop1()

	// Run #2: reopen the same DB and call Recover.
	h2, sock2, _, stop2 := startRecoverableHub(t, dbPath, dir, key, "", spaces...)
	defer stop2()
	rep, err := h2.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if rep.MailboxRestored != 1 || rep.InputRequiredKept != 1 || rep.FailedUnrecovered != 0 {
		t.Fatalf("report = %+v", rep)
	}

	// Codex's task is back in its mailbox and can be claimed & completed.
	var got []executor.WorkItem
	if err := hub.Admin(ctx, sock2, "/axpace/api/work?space=codex&status=pending", &got); err != nil || len(got) != 1 || got[0].TaskID != string(tCodex.ID) {
		t.Fatalf("recovered codex work = %+v %v", got, err)
	}
	var claimed executor.WorkItem
	if err := hub.AdminDo(ctx, sock2, http.MethodPost, "/axpace/api/work/"+string(tCodex.ID)+"/claim", nil, &claimed); err != nil || claimed.Status != executor.WorkClaimed {
		t.Fatalf("claim recovered = %+v %v", claimed, err)
	}
	if err := hub.AdminDo(ctx, sock2, http.MethodPost, "/axpace/api/work/"+string(tCodex.ID)+"/done", hub.WorkDoneRequest{Text: "복구 후 완료"}, nil); err != nil {
		t.Fatalf("done recovered: %v", err)
	}
	var ti hub.TaskInfo
	if err := hub.Admin(ctx, sock2, "/axpace/api/tasks/"+string(tCodex.ID), &ti); err != nil {
		t.Fatal(err)
	}
	if ti.Task.Status.State != a2a.TaskStateCompleted || executor.ResultText(ti.Task) != "복구 후 완료" {
		t.Fatalf("codex after done = %s %q", ti.Task.Status.State, executor.ResultText(ti.Task))
	}

	// Claude's input-required task is still waiting for a reply and resumes cleanly on reply.
	doneReply := make(chan error, 1)
	go func() {
		var w []executor.WorkItem
		if err := hub.Admin(ctx, sock2, "/axpace/api/work?space=claude&status=pending&wait=5", &w); err != nil || len(w) == 0 {
			doneReply <- err
			return
		}
		doneReply <- hub.AdminDo(ctx, sock2, http.MethodPost, "/axpace/api/work/"+w[0].TaskID+"/done",
			hub.WorkDoneRequest{Text: "응답 반영: " + w[0].Text}, nil)
	}()

	c, err := hub.NewClient(ctx, sock2, "claude", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
		Message: a2a.NewMessageForTask(a2a.MessageRoleUser, tClaude, a2a.NewTextPart("프로덕션")),
	})
	if err != nil {
		t.Fatalf("reply after restart: %v", err)
	}
	if err := <-doneReply; err != nil {
		t.Fatalf("claude follow-up worker: %v", err)
	}
	final := res.(*a2a.Task)
	if final.Status.State != a2a.TaskStateCompleted || executor.ResultText(final) != "응답 반영: 프로덕션" {
		t.Fatalf("claude final = %s %q", final.Status.State, executor.ResultText(final))
	}
}

// Pending incoming peer approvals and outgoing peer polling both survive hub restarts.
func TestRecoverPendingApprovalAndOutgoingPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dirB := t.TempDir()
	dbB := filepath.Join(dirB, "axpace.db")
	_, keyB, _ := ed25519.GenerateKey(rand.Reader)
	artist := config.Space{
		Name: "artist", Runner: config.RunnerMailbox, Cwd: dirB,
		Publish: &config.Publish{
			Skill: "컨셉 아트", Output: []string{"image/png"},
			Approval: config.Approval{Default: config.ApproveManual},
		},
	}
	// Reserve a fixed loopback port so hub B comes back at the same public URL after restart.
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pubAddr := tmpLn.Addr().String()
	tmpLn.Close()

	_, sockB1, pubURL, stopB1 := startRecoverableHub(t, dbB, dirB, keyB, pubAddr, artist)

	dirA := t.TempDir()
	dbA := filepath.Join(dirA, "axpace.db")
	_, keyA, _ := ed25519.GenerateKey(rand.Reader)
	hA1, sockA1, _, stopA1 := startRecoverableHub(t, dbA, dirA, keyA, "")
	if _, err := hA1.AddPeer(ctx, pubURL, "kim"); err != nil {
		t.Fatal(err)
	}

	// Hub A sends a request to kim/artist; hub B holds it for manual approval.
	p, err := hA1.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: "캐릭터 그려줘"})
	if err != nil {
		t.Fatal(err)
	}
	_, taskA, err := hA1.Choose(ctx, p.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	// Wait until A has persisted the remote_link (taskA transitions to working) and B has the pending approval.
	waitTask(t, sockA1, string(taskA.ID), func(tk *a2a.Task) bool {
		return tk.Status.State == a2a.TaskStateWorking
	})
	var pending []hub.PendingRequest
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Admin(ctx, sockB1, "/axpace/api/approvals", &pending) == nil && len(pending) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending approval on B, got %v", pending)
	}
	remoteTaskID := pending[0].TaskID

	// Restart BOTH hubs while the request is waiting for approval!
	stopA1()
	stopB1()

	hB2, sockB2, _, stopB2 := startRecoverableHub(t, dbB, dirB, keyB, pubAddr, artist)
	defer stopB2()
	repB, err := hB2.Recover(ctx)
	if err != nil || repB.ApprovalsPending != 1 {
		t.Fatalf("B recover = %+v %v", repB, err)
	}

	hA2, sockA2, _, stopA2 := startRecoverableHub(t, dbA, dirA, keyA, "")
	defer stopA2()
	repA, err := hA2.Recover(ctx)
	if err != nil || repA.PeersToResume != 1 {
		t.Fatalf("A recover = %+v %v", repA, err)
	}
	go hA2.Background(ctx)

	// Approve on restarted hub B; artist picks it up from mailbox, writes out/hero.png, and completes.
	if err := hB2.Decide(ctx, a2a.TaskID(remoteTaskID), true, ""); err != nil {
		t.Fatalf("Decide after restart: %v", err)
	}
	q := url.Values{"space": {"artist"}, "status": {executor.WorkPending}, "wait": {"5"}}
	var items []executor.WorkItem
	if err := hub.Admin(ctx, sockB2, "/axpace/api/work?"+q.Encode(), &items); err != nil || len(items) != 1 {
		t.Fatalf("artist recovered mailbox = %+v %v", items, err)
	}
	if !items[0].Remote || items[0].OutDir == "" {
		t.Fatalf("artist item = %+v", items[0])
	}
	if err := os.WriteFile(filepath.Join(items[0].OutDir, "hero.png"), []byte("PNG:recovered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hub.AdminDo(ctx, sockB2, http.MethodPost, "/axpace/api/work/"+items[0].TaskID+"/done",
		hub.WorkDoneRequest{Text: "복구된 승인 작업 완료"}, nil); err != nil {
		t.Fatalf("artist done: %v", err)
	}

	// Hub A's resumed poller automatically picks up completion and saves hero.png locally!
	doneA := waitTask(t, sockA2, string(taskA.ID), func(tk *a2a.Task) bool { return tk.Status.State.Terminal() })
	if doneA.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("A task after restart = %s %s", doneA.Status.State, executor.ResultText(doneA))
	}
	matches, _ := filepath.Glob(filepath.Join(dirA, "files", "*", "hero.png"))
	if len(matches) != 1 {
		t.Fatalf("A downloaded files = %v", matches)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil || string(b) != "PNG:recovered" {
		t.Fatalf("file content = %q %v", b, err)
	}
}
