package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/mcpserver"
	"github.com/axpace/axpace/internal/store"
)

type e2eHub struct {
	h      *hub.Hub
	sock   string
	public string
	dir    string
}

// startPeerHub runs a hub with spaces (defaulting to mailbox runner if unspecified). Published spaces get a public entrance.
func startPeerHub(t *testing.T, spaces ...config.Space) *e2eHub {
	t.Helper()
	dir := t.TempDir()
	n := &e2eHub{sock: tempSock(t), dir: dir}
	db, err := store.Open(filepath.Join(dir, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	var pubLn net.Listener
	var pub config.Public
	for i := range spaces {
		if spaces[i].Runner == "" {
			spaces[i].Runner = config.RunnerMailbox
		}
		if spaces[i].Cwd == "" && spaces[i].Runner != config.RunnerEcho {
			spaces[i].Cwd = dir
		}
		if spaces[i].Publish != nil && pubLn == nil {
			if pubLn, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			n.public = "http://" + pubLn.Addr().String()
			pub.URL = n.public
		}
	}
	ln, err := hub.Listen(n.sock)
	if err != nil {
		t.Fatal(err)
	}
	n.h, err = hub.New(hub.Options{
		Socket: n.sock, HubID: identity.HubIDOf(key), Key: key, Public: pub, MaxHops: 3, Spaces: spaces,
		DB: db, WorkDir: filepath.Join(dir, "work"), FilesDir: filepath.Join(dir, "files"),
		PollMin: 20 * time.Millisecond, PollMax: 200 * time.Millisecond, RefreshEvery: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { _ = n.h.Serve(ctx, ln); done <- struct{}{} }()
	if pubLn != nil {
		go func() { _ = n.h.ServePublic(ctx, pubLn); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		<-done
		if pubLn != nil {
			<-done
		}
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = n.h.Close(sctx)
		db.Close()
	})
	return n
}

// Step 4 completion criterion (design §11), with mailbox agents: A's Claude finds B's published
// agent, proposes it, the user confirms, B approves, B's artist writes hero.png into its out/
// folder and completes the work, and the image file comes back to A's Claude.
func TestClaudeAsksAnotherPersonsAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	b := startPeerHub(t, config.Space{Name: "artist", Description: "캐릭터 컨셉 아트를 그립니다",
		Publish: &config.Publish{Skill: "컨셉 아트", Tags: []string{"art"}, Output: []string{"image/png"},
			Approval: config.Approval{Default: config.ApproveManual}}})
	a := startPeerHub(t, config.Space{Name: "claude", Description: "게임 개발"})
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}

	// B's artist worker watches its mailbox, writes hero.png into its isolated out/ folder, and completes.
	artistDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, b.sock, "artist")
		if err != nil {
			artistDone <- err
			return
		}
		if !item.Remote || item.OutDir == "" {
			t.Errorf("expected remote work item with OutDir, got %+v", item)
		}
		if err := os.WriteFile(filepath.Join(item.OutDir, "hero.png"), []byte("PNG:hero"), 0o600); err != nil {
			artistDone <- err
			return
		}
		artistDone <- hub.AdminDo(ctx, b.sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
			hub.WorkDoneRequest{Text: "[artist] hero.png 완성"}, nil)
	}()

	// A's claude worker uses MCP tools to find kim/artist and propose it to the user.
	ct, st := mcp.NewInMemoryTransports()
	srv := mcpserver.New(&mcpserver.Server{Socket: a.sock, Space: "claude"})
	go func() { _ = srv.Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-claude", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	claudeDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, a.sock, "claude")
		if err != nil {
			claudeDone <- err
			return
		}
		fres, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "find_spaces",
			Arguments: map[string]any{"query": "컨셉 아트", "output": "image/png"},
		})
		if err != nil {
			claudeDone <- err
			return
		}
		var found struct {
			Candidates []hub.Candidate `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(fres.Content[0].(*mcp.TextContent).Text), &found); err != nil || len(found.Candidates) == 0 {
			claudeDone <- err
			return
		}
		pres, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name: "propose_recipients",
			Arguments: map[string]any{
				"candidates":   []map[string]any{{"agent": found.Candidates[0].Agent, "reason": "컨셉 아트 전문"}},
				"text":         "hero 그려줘",
				"wait_seconds": 15,
			},
		})
		if err != nil {
			claudeDone <- err
			return
		}
		var out mcpserver.TaskOut
		if err := json.Unmarshal([]byte(pres.Content[0].(*mcp.TextContent).Text), &out); err != nil {
			claudeDone <- err
			return
		}
		file := ""
		if len(out.Files) > 0 {
			file = out.Files[0]
		}
		claudeDone <- hub.AdminDo(ctx, a.sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
			hub.WorkDoneRequest{Text: "[claude] " + out.State + " " + file}, nil)
	}()

	// The user plays both people: confirm on A, approve on B, while A's agent waits in its tool call.
	go func() {
		deadline := time.Now().Add(15 * time.Second)
		confirmed, approved := false, false
		for time.Now().Before(deadline) && !(confirmed && approved) {
			time.Sleep(20 * time.Millisecond)
			if !confirmed {
				var ps []*store.Proposal
				if hub.Admin(ctx, a.sock, "/axpace/api/proposals?status=pending", &ps) == nil && len(ps) == 1 {
					if ps[0].From != "claude" || ps[0].Candidates[0].Agent != "kim/artist" {
						t.Errorf("proposal = %+v", ps[0])
					}
					var res hub.ChooseResult
					confirmed = hub.AdminDo(ctx, a.sock, http.MethodPost, "/axpace/api/proposals/"+ps[0].ID+"/choose", map[string]string{"choice": "1"}, &res) == nil
				}
			}
			if !approved {
				var pending []hub.PendingRequest
				if hub.Admin(ctx, b.sock, "/axpace/api/approvals", &pending) == nil && len(pending) == 1 {
					approved = hub.AdminDo(ctx, b.sock, http.MethodPost, "/axpace/api/approvals/"+pending[0].TaskID+"/approve", nil, nil) == nil
				}
			}
		}
	}()

	task := sendTo(t, a.sock, "claude", text("peer draw hero"))
	if err := <-artistDone; err != nil {
		t.Fatalf("artist worker: %v", err)
	}
	if err := <-claudeDone; err != nil {
		t.Fatalf("claude worker: %v", err)
	}
	got := executor.ResultText(task)
	if task.Status.State != a2a.TaskStateCompleted || !strings.HasPrefix(got, "[claude] completed ") {
		t.Fatalf("claude: %s %q %s", task.Status.State, got, executor.TextOf(task.Status.Message))
	}
	file := strings.TrimPrefix(got, "[claude] completed ")
	b2, err := os.ReadFile(file)
	if err != nil || string(b2) != "PNG:hero" {
		t.Fatalf("file %q: %q %v", file, b2, err)
	}
	if !strings.HasPrefix(file, filepath.Join(a.dir, "files")) {
		t.Fatalf("file saved outside A's files folder: %s", file)
	}
	matches, _ := filepath.Glob(filepath.Join(b.dir, "work", "artist", "*", "out", "hero.png"))
	if len(matches) != 1 {
		t.Fatalf("isolated output: %v", matches)
	}
}

// Remote requests to a published agent arrive marked Remote=true with an isolated WorkDir/OutDir,
// while the owner's direct calls arrive with Remote=false and the agent's own Cwd.
func TestPublishedMailboxRemoteVsOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ownerCwd := t.TempDir()
	b := startPeerHub(t, config.Space{Name: "artist", Cwd: ownerCwd,
		Publish: &config.Publish{Approval: config.Approval{Default: config.ApproveAuto}}})
	a := startPeerHub(t, config.Space{Name: "claude"})
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}

	// Handle 1 remote call + 1 owner call in artist's mailbox.
	seen := make(chan executor.WorkItem, 2)
	go func() {
		for range 2 {
			item, err := watchAndClaim(ctx, b.sock, "artist")
			if err != nil {
				return
			}
			seen <- item
			_ = hub.AdminDo(ctx, b.sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
				hub.WorkDoneRequest{Text: "[artist] ok"}, nil)
		}
	}()

	// 1) Remote call from hub A.
	p, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: "외부 요청"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.h.Choose(ctx, p.ID, "1"); err != nil {
		t.Fatal(err)
	}
	remoteItem := <-seen
	if !remoteItem.Remote || !strings.HasPrefix(remoteItem.WorkDir, filepath.Join(b.dir, "work", "artist")) || remoteItem.OutDir == "" {
		t.Fatalf("remote item = %+v", remoteItem)
	}

	// 2) Owner's direct call on hub B's socket.
	own := sendTo(t, b.sock, "artist", text("내 요청"))
	if own.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("owner task = %s", own.Status.State)
	}
	ownerItem := <-seen
	if ownerItem.Remote || ownerItem.WorkDir != ownerCwd || ownerItem.OutDir != "" {
		t.Fatalf("owner item = %+v", ownerItem)
	}
}

// A published native claude space executes remote peer requests in an isolated work/<space>/<ctx>
// folder with --restricted and no hub socket, returning files written to out/.
func TestPublishedNativeCLISpaceIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	scriptDir := t.TempDir()
	ownerCwd := t.TempDir()
	fakeClaude := writeFakeScript(t, scriptDir, "fake-claude", `
cat > /dev/null
restricted="no"
for arg in "$@"; do
  if [ "$arg" = "--restricted" ]; then restricted="yes"; fi
done
if [ -d out ]; then
  printf 'PNG:from-cli' > out/hero.png
fi
printf '{"session_id":"pub-s1","result":"restricted=%s sock=%s cwd=%s","is_error":false}\n' \
  "$restricted" "$AXPACE_SOCKET" "$(pwd)"
`)

	b := startPeerHub(t, config.Space{
		Name: "artist", Runner: config.RunnerClaude, Cwd: ownerCwd, Bin: fakeClaude,
		Publish: &config.Publish{
			Skill: "컨셉 아트", Output: []string{"image/png"},
			Approval: config.Approval{Default: config.ApproveAuto},
		},
	})
	a := startPeerHub(t, config.Space{Name: "dev"})
	if _, err := a.h.AddPeer(ctx, b.public, "kim"); err != nil {
		t.Fatal(err)
	}

	// 1) Remote peer request: must run restricted, with empty AXPACE_SOCKET, inside work/artist/<ctx>, and return out/hero.png.
	p, err := a.h.Propose(ctx, hub.ProposeRequest{Candidates: []store.Candidate{{Agent: "kim/artist"}}, Text: "영웅 그려줘"})
	if err != nil {
		t.Fatal(err)
	}
	_, task, err := a.h.Choose(ctx, p.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var ti hub.TaskInfo
	for time.Now().Before(deadline) {
		if err := hub.Admin(ctx, a.sock, "/axpace/api/tasks/"+string(task.ID), &ti); err == nil && ti.Task.Status.State.Terminal() {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if ti.Task == nil || ti.Task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("remote CLI task = %+v", ti)
	}
	reply := executor.ResultText(ti.Task)
	if !strings.Contains(reply, "restricted=yes") || !strings.Contains(reply, "sock= ") {
		t.Fatalf("remote CLI was not properly isolated: %q", reply)
	}
	matches, _ := filepath.Glob(filepath.Join(a.dir, "files", "*", "hero.png"))
	if len(matches) != 1 {
		t.Fatalf("downloaded hero.png = %v", matches)
	}
	got, _ := os.ReadFile(matches[0])
	if string(got) != "PNG:from-cli" {
		t.Fatalf("hero.png content = %q", got)
	}

	// 2) Owner's direct call: runs unrestricted inside ownerCwd with AXPACE_SOCKET set.
	own := sendTo(t, b.sock, "artist", text("내 요청"))
	if own.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("owner CLI task = %s", own.Status.State)
	}
	ownReply := executor.ResultText(own)
	if !strings.Contains(ownReply, "restricted=no") || !strings.Contains(ownReply, "sock="+b.sock) {
		t.Fatalf("owner CLI reply = %q", ownReply)
	}
}
