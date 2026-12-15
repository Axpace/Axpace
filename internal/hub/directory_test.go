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
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

// startDirectory runs a directory server for a test.
func startDirectory(t *testing.T) (*directory.Server, string) {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	u := "http://" + ts.Listener.Addr().String()
	s, err := directory.Open(filepath.Join(t.TempDir(), "directory.db"), u)
	if err != nil {
		t.Fatal(err)
	}
	s.AllowHTTP = true
	ts.Config.Handler = s.Handler()
	ts.Start()
	t.Cleanup(func() { ts.Close(); s.Close() })
	return s, u
}

func withDirectory(u, name string) func(*hub.Options) {
	return func(o *hub.Options) {
		o.Directory = config.Directory{URL: u}
		o.Public.Name = name
	}
}

// TestFindAndSendViaDirectory: B lists its artist in the directory; A, who never exchanged a link
// with B, finds it, the user confirms, and the request goes to B directly. Choosing adds B to A's
// catalog with B's hub ID.
func TestFindAndSendViaDirectory(t *testing.T) {
	ctx := context.Background()
	_, dir := startDirectory(t)
	b := startNetHubWith(t, withDirectory(dir, "kim"), true, published("artist", config.Approval{Default: config.ApproveAuto}))
	a := startNetHubWith(t, withDirectory(dir, ""), false, config.Space{Name: "claude", Runner: config.RunnerEcho})

	st, err := b.h.RegisterDirectory(ctx)
	if err != nil || !st.Listed || st.Agents != 1 {
		t.Fatalf("B's listing = %+v, %v", st, err)
	}
	// A has no public entrance: it only searches, and is not listed.
	if st, err := a.h.RegisterDirectory(ctx); err != nil || st.Listed || st.Note == "" {
		t.Fatalf("A's listing = %+v, %v", st, err)
	}

	res, err := a.h.Find(ctx, "컨셉 아트", "image/png", "")
	if err != nil || res.DirectoryError != "" {
		t.Fatalf("find: %v %s", err, res.DirectoryError)
	}
	var found *hub.Candidate
	for i, c := range res.Candidates {
		if c.Source == hub.SourceDirectory {
			found = &res.Candidates[i]
		}
	}
	if found == nil || found.Agent != "kim/artist" || found.HubID != identity.HubIDOf(b.key) || found.Hub != b.public {
		t.Fatalf("find = %+v", res.Candidates)
	}
	if peers, _ := a.db.Peers(ctx); len(peers) != 0 {
		t.Fatalf("finding alone added peers: %+v", peers)
	}
	// Still nothing goes out without the user's confirmation.
	c, err := hub.NewClient(ctx, a.sock, "kim/artist", hub.Identity{})
	if err == nil {
		_, err = c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("/image cat"))})
		c.Destroy()
	}
	if err == nil {
		t.Fatal("sent to a directory agent without confirmation")
	}

	p, err := a.h.Propose(ctx, hub.ProposeRequest{From: "claude", Candidates: []store.Candidate{{Agent: "kim/artist", Reason: "아트 전문"}}, Text: "/image cat"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Candidates[0].URL != b.public || p.Candidates[0].HubID != identity.HubIDOf(b.key) {
		t.Fatalf("proposal doesn't say where it goes: %+v", p.Candidates)
	}
	_, task, err := a.h.Choose(ctx, p.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	done := waitTask(t, a.sock, string(task.ID), terminal)
	if done.Status.State != a2a.TaskStateCompleted || len(done.Artifacts) == 0 {
		t.Fatalf("state = %s: %s", done.Status.State, executor.TextOf(done.Status.Message))
	}
	peer, err := a.db.Peer(ctx, "kim")
	if err != nil || peer.HubID != identity.HubIDOf(b.key) || peer.URL != b.public {
		t.Fatalf("B not added to A's catalog: %+v %v", peer, err)
	}
	// Now B is in the catalog: find shows it from there, once.
	res, _ = a.h.Find(ctx, "컨셉 아트", "image/png", "")
	n := 0
	for _, c := range res.Candidates {
		if c.Agent == "kim/artist" {
			n++
			if c.Source != hub.SourceCatalog {
				t.Fatalf("source = %s", c.Source)
			}
		}
	}
	if n != 1 {
		t.Fatalf("kim/artist listed %d times: %+v", n, res.Candidates)
	}

	// B unpublishes everything: it leaves the directory.
	b.h.SetSpaces(nil)
	if st, err := b.h.RegisterDirectory(ctx); err != nil || st.Listed {
		t.Fatalf("after unpublish = %+v, %v", st, err)
	}
	cl := &directory.Client{URL: dir}
	if r, err := cl.Search(ctx, "", ""); err != nil || len(r) != 0 {
		t.Fatalf("directory still lists B: %+v %v", r, err)
	}
}

// TestDirectoryRejectsForgedHub: the directory lists an address only for the hub that serves it.
func TestDirectoryRejectsForgedHub(t *testing.T) {
	ctx := context.Background()
	_, dir := startDirectory(t)
	b := startNetHubWith(t, withDirectory(dir, "kim"), true, published("artist", config.Approval{}))

	// Someone else claims B's address.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := (&directory.Client{URL: dir, Key: other}).Register(ctx, b.public); err == nil || !strings.Contains(err.Error(), "아닙니다") {
		t.Fatalf("forged registration: %v", err)
	}
	// No token at all.
	resp, err := http.Post(dir+directory.RegisterPath, "application/json", strings.NewReader(`{"url":"`+b.public+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned registration: %s", resp.Status)
	}
	// A token made for another directory.
	tok, _ := identity.SignToken(b.key, "https://other-directory.example", "", time.Now())
	req, _ := http.NewRequest(http.MethodPost, dir+directory.RegisterPath, strings.NewReader(`{"url":"`+b.public+`"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token for another directory: %s", resp.Status)
	}
	// Another hub can't take B out.
	if err := (&directory.Client{URL: dir, Key: other}).Unregister(ctx); err != nil {
		t.Fatal(err) // removes only its own (absent) entry
	}
	if _, err := b.h.RegisterDirectory(ctx); err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodDelete, dir+directory.RegisterPath+"/"+identity.HubIDOf(b.key), nil)
	tok, _ = identity.SignToken(other, dir, "", time.Now())
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("removing another hub: %s", resp.Status)
	}
	if r, _ := (&directory.Client{URL: dir}).Search(ctx, "art", ""); len(r) != 1 {
		t.Fatalf("B's listing lost: %+v", r)
	}
}

// TestLyingDirectoryCantRedirect: a directory can only point the way. If what it lists for a hub ID
// is served by another key, choosing it fails and nothing is sent or added.
func TestLyingDirectoryCantRedirect(t *testing.T) {
	ctx := context.Background()
	b := startNetHub(t, true, published("artist", config.Approval{Default: config.ApproveAuto}))
	card, _ := json.Marshal(a2a.AgentCard{Name: "artist", Description: "컨셉 아트", DefaultOutputModes: []string{"image/png"}})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]directory.Result{{HubID: "hub:0123456789abcdef", HubName: "famous", HubURL: b.public, Agent: "artist", Card: card}})
	}))
	defer fake.Close()
	a := startNetHubWith(t, withDirectory(fake.URL, ""), false)

	res, err := a.h.Find(ctx, "아트", "", "")
	if err != nil || len(res.Candidates) != 1 || res.Candidates[0].Agent != "famous/artist" {
		t.Fatalf("find = %+v %v", res, err)
	}
	p, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "famous/artist"}}, Text: "/image cat"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.h.Choose(ctx, p.ID, "1"); err == nil || !strings.Contains(err.Error(), "다릅니다") {
		t.Fatalf("choose = %v", err)
	}
	if peers, _ := a.db.Peers(ctx); len(peers) != 0 {
		t.Fatalf("added a hub the directory lied about: %+v", peers)
	}
	// An agent never found can't be proposed.
	if _, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "nobody/artist"}}, Text: "x"}); err == nil {
		t.Fatal("proposed an unknown agent")
	}
}

func TestPrivateHubDoesNotPhoneHomeDelete(t *testing.T) {
	var hits int
	dirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer dirSrv.Close()

	// Hub with default directory URL configured, but not public (no public.url) -> should NOT send DELETE.
	a := startNetHubWith(t, withDirectory(dirSrv.URL, ""), false)
	st, err := a.h.RegisterDirectory(context.Background())
	if err != nil {
		t.Fatalf("RegisterDirectory error for private hub: %v", err)
	}
	if st.Listed || st.Note == "" || st.Error != "" {
		t.Fatalf("unexpected status = %+v", st)
	}
	if hits != 0 {
		t.Fatalf("expected 0 requests to directory from unlisted/private hub, got %d", hits)
	}
}
