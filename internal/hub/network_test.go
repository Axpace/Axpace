package hub_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

// netHub is one person's hub in a network test: its socket and, if it publishes, its public URL.
type netHub struct {
	h      *hub.Hub
	sock   string
	public string
	db     *store.DB
	key    ed25519.PrivateKey
	dir    string
}

func startNetHub(t *testing.T, public bool, spaces ...config.Space) *netHub {
	t.Helper()
	return startNetHubWith(t, nil, public, spaces...)
}

// startNetHubWith is startNetHub with extra options (directory, hub name).
func startNetHubWith(t *testing.T, more func(*hub.Options), public bool, spaces ...config.Space) *netHub {
	t.Helper()
	dir := t.TempDir()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	n := &netHub{sock: tempSock(t), db: newDB(t), key: key, dir: dir}
	var pubLn net.Listener
	pub := config.Public{}
	if public {
		var err error
		if pubLn, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		n.public = "http://" + pubLn.Addr().String()
		pub.URL = n.public
	}
	ln, err := hub.Listen(n.sock)
	if err != nil {
		t.Fatal(err)
	}
	opts := hub.Options{
		Socket: n.sock, HubID: identity.HubIDOf(key), Key: key, Public: pub, MaxHops: 3, Spaces: spaces, DB: n.db,
		WorkDir: filepath.Join(dir, "work"), FilesDir: filepath.Join(dir, "files"),
		PollMin: 20 * time.Millisecond, PollMax: 100 * time.Millisecond, RefreshEvery: -1,
	}
	if more != nil {
		more(&opts)
	}
	n.h, err = hub.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { _ = n.h.Serve(ctx, ln); done <- struct{}{} }()
	waits := 1
	if pubLn != nil {
		waits++
		go func() { _ = n.h.ServePublic(ctx, pubLn); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		for range waits {
			<-done
		}
	})
	return n
}

func published(name string, approval config.Approval) config.Space {
	return config.Space{Name: name, Runner: config.RunnerEcho, Description: "컨셉 아트를 그립니다",
		Publish: &config.Publish{Skill: "2D 캐릭터 컨셉 아트", Tags: []string{"art", "character"}, Output: []string{"image/png"}, Approval: approval}}
}

func waitTask(t *testing.T, sock, id string, done func(*a2a.Task) bool) *a2a.Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var ti hub.TaskInfo
		if err := hub.Admin(context.Background(), sock, "/axpace/api/tasks/"+id, &ti); err != nil {
			t.Fatal(err)
		}
		if done(ti.Task) {
			return ti.Task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s stuck in %s", id, ti.Task.Status.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func terminal(t *a2a.Task) bool { return t.Status.State.Terminal() }

func pendingApprovals(t *testing.T, sock string) []hub.PendingRequest {
	t.Helper()
	var out []hub.PendingRequest
	if err := hub.Admin(context.Background(), sock, "/axpace/api/approvals", &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestPeerRequestWithApproval is the step 4 scenario: A adds B's hub by link, finds B's published
// artist, the user confirms the request, B approves it in the inbox, and the image comes back to A.
func TestPeerRequestWithApproval(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveManual}), echo("secret"))
	a := startNetHub(t, false, echo("me-agent"))

	peer, err := a.h.AddPeer(ctx, b.public, "kim")
	if err != nil {
		t.Fatal(err)
	}
	if peer.HubID != identity.HubIDOf(b.key) || len(peer.Agents) != 1 || peer.Agents[0].Name != "artist" {
		t.Fatalf("peer = %+v (only the published agent, with B's hub ID)", peer)
	}

	res, err := a.h.Find(ctx, "컨셉 아트", "image/png", "")
	if err != nil {
		t.Fatal(err)
	}
	found := res.Candidates
	if len(found) != 1 || found[0].Agent != "kim/artist" || !found[0].Signed {
		t.Fatalf("find = %+v", found)
	}

	// Without the user's confirmation nothing goes out.
	c, err := hub.NewClient(ctx, a.sock, "kim/artist", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("/image cat"))}); err == nil {
		t.Fatal("sent to a peer without confirmation")
	}
	c.Destroy()

	ref := filepath.Join(a.dir, "ref.txt")
	if err := os.WriteFile(ref, []byte("참고 자료"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist", Reason: "아트 전문"}}, Text: "/image cat", Files: []string{ref}})
	if err != nil {
		t.Fatal(err)
	}
	_, task, err := a.h.Choose(ctx, p.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.h.Choose(ctx, p.ID, "1"); err == nil {
		t.Fatal("a proposal was sent twice")
	}

	// B: the request waits in the inbox.
	var pending []hub.PendingRequest
	for i := 0; i < 200 && (len(pending) == 0 || pending[0].Text == ""); i++ {
		pending = pendingApprovals(t, b.sock)
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 1 || pending[0].Sender != identity.HubIDOf(a.key) || pending[0].Text != "/image cat" {
		t.Fatalf("B's pending = %+v", pending)
	}
	waiting := waitTask(t, a.sock, string(task.ID), func(t *a2a.Task) bool {
		return t.Status.Message != nil && strings.Contains(executor.TextOf(t.Status.Message), hub.PendingNote)
	})
	if waiting.Status.State != a2a.TaskStateWorking {
		t.Fatalf("A sees %s while B decides", waiting.Status.State)
	}
	if err := b.h.Decide(ctx, a2a.TaskID(pending[0].TaskID), true, ""); err != nil {
		t.Fatal(err)
	}

	done := waitTask(t, a.sock, string(task.ID), terminal)
	if done.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s: %s", done.Status.State, executor.TextOf(done.Status.Message))
	}
	var file string
	for _, art := range done.Artifacts {
		for _, part := range art.Parts {
			if u, ok := part.Content.(a2a.URL); ok {
				pu, _ := url.Parse(string(u))
				file = pu.Path
			}
		}
	}
	got, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(got, executor.TinyPNG) {
		t.Fatalf("image not saved at %q: %v", file, err)
	}
	if !strings.HasPrefix(file, filepath.Join(a.dir, "files")) {
		t.Fatalf("file outside the files folder: %s", file)
	}
}

func TestPublicEntranceRejects(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveAuto}), echo("secret"))
	post := func(path, auth string) int {
		body := `{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]}}`
		req, _ := http.NewRequest(http.MethodPost, b.public+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("A2A-Version", "1.0")
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusBadRequest {
			b, _ := io.ReadAll(resp.Body)
			t.Logf("400: %s", b)
		}
		return resp.StatusCode
	}
	if code := post("/a/artist/message:send", ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	wrongAud, _ := identity.SignToken(other, b.public+"/a/secret", "", time.Now())
	if code := post("/a/artist/message:send", wrongAud); code != http.StatusUnauthorized {
		t.Fatalf("token for another agent: %d", code)
	}
	good, _ := identity.SignToken(other, b.public+"/a/artist", "", time.Now())
	if code := post("/a/artist/message:send", good); code != http.StatusOK {
		t.Fatalf("signed request: %d", code)
	}
	if code := post("/a/artist/message:send", good); code != http.StatusUnauthorized {
		t.Fatalf("replayed token: %d", code)
	}
	if code := post("/a/secret/message:send", good); code != http.StatusNotFound {
		t.Fatalf("private agent: %d", code)
	}
	for _, p := range []string{"/axpace/api/hub", "/axpace/api/tasks", "/a/secret"} {
		resp, err := http.Get(b.public + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s on the public entrance: %d", p, resp.StatusCode)
		}
	}

	// A blocked hub is turned away.
	if err := b.db.Block(ctx, identity.HubIDOf(other)); err != nil {
		t.Fatal(err)
	}
	tok, _ := identity.SignToken(other, b.public+"/a/artist", "", time.Now())
	if code := post("/a/artist/message:send", tok); code != http.StatusForbidden {
		t.Fatalf("blocked hub: %d", code)
	}
}

type signAs struct {
	key ed25519.PrivateKey
	aud string
}

func (s signAs) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	tok, _ := identity.SignToken(s.key, s.aud, "", time.Now())
	req.ServiceParams.Append("Authorization", "Bearer "+tok)
	return ctx, nil, nil
}
func (signAs) After(context.Context, *a2aclient.Response) error { return nil }

func remoteClient(t *testing.T, b *netHub, key ed25519.PrivateKey, agent string) *a2aclient.Client {
	t.Helper()
	aud := b.public + "/a/" + agent
	c, err := a2aclient.NewFromEndpoints(context.Background(),
		[]*a2a.AgentInterface{a2a.NewAgentInterface(aud, a2a.TransportProtocolHTTPJSON)},
		a2aclient.WithCallInterceptors(signAs{key, aud}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Destroy() })
	return c
}

func TestOtherHubsSeeOnlyTheirTasksAndLimits(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{
		Default: config.ApproveAuto,
		Limits:  config.Limits{PerPeerPerDay: 2},
	}))
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	c1, c2 := remoteClient(t, b, k1, "artist"), remoteClient(t, b, k2, "artist")

	res, err := c1.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕"))})
	if err != nil {
		t.Fatal(err)
	}
	task := res.(*a2a.Task)
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("auto-approved request: %s", task.Status.State)
	}
	if _, err := c2.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatal("hub 2 read hub 1's task")
	}
	if _, err := c1.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID}); err != nil {
		t.Fatalf("hub 1 can't read its own task: %v", err)
	}
	m := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("끼어들기"))
	m.ContextID = task.ContextID
	if _, err := c2.SendMessage(ctx, &a2a.SendMessageRequest{Message: m}); err == nil {
		t.Fatal("hub 2 joined hub 1's conversation")
	}
	if _, err := c1.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("더"))}); err == nil {
		t.Fatal("continued a task that isn't asking anything")
	}
	if _, err := c1.ListTasks(ctx, &a2a.ListTasksRequest{}); err == nil {
		t.Fatal("another hub listed tasks")
	}

	// Daily limit: 2 per hub.
	res, err = c1.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("둘"))})
	if err != nil || res.(*a2a.Task).Status.State != a2a.TaskStateCompleted {
		t.Fatalf("second request: %v %v", res, err)
	}
	res, err = c1.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("셋"))})
	if err != nil {
		t.Fatal(err)
	}
	if st := res.(*a2a.Task).Status; st.State != a2a.TaskStateRejected || !strings.Contains(executor.TextOf(st.Message), "한도") {
		t.Fatalf("third request: %s %s", st.State, executor.TextOf(st.Message))
	}
	// Another hub has its own count.
	res, err = c2.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕"))})
	if err != nil || res.(*a2a.Task).Status.State != a2a.TaskStateCompleted {
		t.Fatalf("hub 2: %v %v", res, err)
	}
}

func TestDenyRejectAndKeyChange(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveManual, Rules: []config.ApprovalRule{{From: "*", Action: config.ApproveManual}}}))
	a := startNetHub(t, false)
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}
	p, _ := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: "그려줘"})
	_, task, err := a.h.Choose(ctx, p.ID, "kim/artist")
	if err != nil {
		t.Fatal(err)
	}
	var pending []hub.PendingRequest
	for i := 0; i < 200 && len(pending) == 0; i++ {
		pending = pendingApprovals(t, b.sock)
		time.Sleep(10 * time.Millisecond)
	}
	if err := b.h.Decide(ctx, a2a.TaskID(pending[0].TaskID), false, "이번 주는 바빠요"); err != nil {
		t.Fatal(err)
	}
	done := waitTask(t, a.sock, string(task.ID), terminal)
	if done.Status.State != a2a.TaskStateRejected || !strings.Contains(executor.TextOf(done.Status.Message), "바빠요") {
		t.Fatalf("rejected request: %s %s", done.Status.State, executor.TextOf(done.Status.Message))
	}

	// Another hub answering at the same address is refused, like SSH known_hosts.
	c := startNetHub(t, true, published("artist", config.Approval{}))
	if err := a.db.PutPeer(ctx, store.Peer{Name: "lee", URL: c.public, HubID: "hub:0000000000000000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.h.AddPeer(ctx, c.public, ""); err == nil || !strings.Contains(err.Error(), "바뀌었습니다") {
		t.Fatalf("key change: %v", err)
	}
}

func TestReplyToPeerQuestionNeedsConfirmation(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveAuto}))
	a := startNetHub(t, false)
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}
	p, _ := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: "/ask 무슨 색?"})
	_, task, err := a.h.Choose(ctx, p.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	asked := waitTask(t, a.sock, string(task.ID), func(t *a2a.Task) bool { return t.Status.State == a2a.TaskStateInputRequired || terminal(t) })
	if asked.Status.State != a2a.TaskStateInputRequired || executor.TextOf(asked.Status.Message) != "무슨 색?" {
		t.Fatalf("question: %s %q", asked.Status.State, executor.TextOf(asked.Status.Message))
	}
	// A plain reply without confirmation is refused.
	c, _ := hub.NewClient(ctx, a.sock, "kim/artist", hub.Identity{})
	defer c.Destroy()
	if _, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessageForTask(a2a.MessageRoleUser, asked, a2a.NewTextPart("파랑"))}); err == nil {
		t.Fatal("answered a peer without confirmation")
	}
	r, err := a.h.Propose(ctx, hub.ProposeRequest{ReplyTo: string(task.ID), Text: "파랑"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.h.Choose(ctx, r.ID, "1"); err != nil {
		t.Fatal(err)
	}
	done := waitTask(t, a.sock, string(task.ID), terminal)
	if done.Status.State != a2a.TaskStateCompleted || !strings.Contains(executor.ResultText(done), "파랑") {
		t.Fatalf("after reply: %s %q", done.Status.State, executor.ResultText(done))
	}
}

func TestDirectoryIsSigned(t *testing.T) {
	b := startNetHub(t, true, published("artist", config.Approval{}))
	resp, err := http.Get(b.public + "/axpace/agents")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var dir struct {
		HubID  string            `json:"hubId"`
		Agents []json.RawMessage `json:"agents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&dir); err != nil {
		t.Fatal(err)
	}
	if len(dir.Agents) != 1 {
		t.Fatalf("agents = %d", len(dir.Agents))
	}
	pub := b.key.Public().(ed25519.PublicKey)
	if err := identity.VerifyCard(context.Background(), dir.Agents[0], pub); err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(dir.Agents[0], []byte("컨셉 아트를 그립니다"), []byte("가짜 설명"), 1)
	if err := identity.VerifyCard(context.Background(), tampered, pub); err == nil {
		t.Fatal("tampered card verified")
	}
}

func TestPendingRequestCantSkipApproval(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveManual}))
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	c := remoteClient(t, b, k, "artist")
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕")),
		Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		t.Fatal(err)
	}
	task := res.(*a2a.Task)
	if task.Status.State != a2a.TaskStateSubmitted {
		t.Fatalf("state = %s", task.Status.State)
	}
	if _, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("빨리"))}); err == nil {
		t.Fatal("a message got past the approval")
	}
	if got := pendingApprovals(t, b.sock); len(got) != 1 {
		t.Fatalf("pending = %d", len(got))
	}
}

// TestOwnerCallsAreSeparate: the owner's own calls to a published agent run apart from other
// people's requests and can't continue or cancel them (those are decided with approve/reject).
func TestOwnerCallsAreSeparate(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveManual}))
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	rc := remoteClient(t, b, other, "artist")
	res, err := rc.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("/ask 색은?")),
		Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		t.Fatal(err)
	}
	theirs := res.(*a2a.Task)
	var pending []hub.PendingRequest
	for i := 0; i < 200 && len(pending) == 0; i++ {
		pending = pendingApprovals(t, b.sock)
		time.Sleep(10 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("pending = %+v", pending)
	}
	if err := b.h.Decide(ctx, a2a.TaskID(pending[0].TaskID), true, ""); err != nil {
		t.Fatal(err)
	}
	waitTask(t, b.sock, string(theirs.ID), func(t *a2a.Task) bool { return t.Status.State == a2a.TaskStateInputRequired })

	own, err := hub.NewClient(ctx, b.sock, "artist", hub.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	defer own.Destroy()
	reply := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("빨강"))
	reply.TaskID = theirs.ID
	if _, err := own.SendMessage(ctx, &a2a.SendMessageRequest{Message: reply}); err == nil {
		t.Fatal("owner answered someone else's request on the socket")
	}
	if _, err := own.CancelTask(ctx, &a2a.CancelTaskRequest{ID: theirs.ID}); err == nil {
		t.Fatal("owner cancelled someone else's request on the socket")
	}
	res, err = own.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("안녕"))})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitTask(t, b.sock, string(res.(*a2a.Task).ID), terminal); got.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("owner's call: %s", got.Status.State)
	}
	if p := pendingApprovals(t, b.sock); len(p) != 0 {
		t.Fatalf("owner's call went through approval: %+v", p)
	}
}
