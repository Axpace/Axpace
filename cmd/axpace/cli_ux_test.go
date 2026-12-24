package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
)

func TestTaskWatchAndTree(t *testing.T) {
	t.Setenv("AXPACE_LANG", "en")
	sock, home, _ := startLocalHub(t, "claude", "codex")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Send async task to claude; claude claims it, sends a child task to codex (--as claude),
	// codex finishes, then claude finishes while `axpace task watch` is observing.
	sendOut := runCLI(t, home, sock, "send", "claude", "전체 점검해줘", "--async")
	fields := strings.Fields(sendOut)
	if len(fields) < 2 || fields[0] != "task" {
		t.Fatalf("send output = %q", sendOut)
	}
	rootID := fields[1]

	workerDone := make(chan error, 1)
	go func() {
		item, err := watchAndClaim(ctx, sock, "claude")
		if err != nil {
			workerDone <- err
			return
		}
		// Claude delegates to codex asynchronously via A2A client with Identity{Space: "claude"}.
		c, err := hub.NewClient(ctx, sock, "codex", hub.Identity{Space: "claude"})
		if err != nil {
			workerDone <- err
			return
		}
		defer c.Destroy()
		res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{
			Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("단위 테스트 실행")),
			Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
		})
		if err != nil {
			workerDone <- err
			return
		}
		subTask := res.(*a2a.Task)
		subItem, err := watchAndClaim(ctx, sock, "codex")
		if err != nil {
			workerDone <- err
			return
		}
		if err := hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+subItem.TaskID+"/done",
			hub.WorkDoneRequest{Text: "테스트 통과"}, nil); err != nil {
			workerDone <- err
			return
		}
		_ = subTask
		workerDone <- hub.AdminDo(ctx, sock, http.MethodPost, "/axpace/api/work/"+item.TaskID+"/done",
			hub.WorkDoneRequest{Text: "전체 점검 완료"}, nil)
	}()

	watchOut := runCLI(t, home, sock, "task", "watch", rootID, "--timeout", "10s")
	if err := <-workerDone; err != nil {
		t.Fatalf("worker: %v", err)
	}
	if !strings.Contains(watchOut, "completed") || !strings.Contains(watchOut, "전체 점검 완료") {
		t.Fatalf("task watch output = %q", watchOut)
	}

	treeOut := runCLI(t, home, sock, "task", "tree", rootID)
	if !strings.Contains(treeOut, rootID) || !strings.Contains(treeOut, "└─ ") || !strings.Contains(treeOut, "codex") {
		t.Fatalf("task tree output =\n%s", treeOut)
	}
}

func TestTunnelDetectionAndArgs(t *testing.T) {
	fakeLook := func(installed ...string) func(string) (string, error) {
		have := map[string]bool{}
		for _, s := range installed {
			have[s] = true
		}
		return func(name string) (string, error) {
			if have[name] {
				return "/usr/local/bin/" + name, nil
			}
			return "", errors.New("not found")
		}
	}

	if got, err := detectTunnelTool("auto", fakeLook("ngrok", "cloudflared")); err != nil || got != "cloudflared" {
		t.Fatalf("auto priority = %q, %v", got, err)
	}
	if got, err := detectTunnelTool("auto", fakeLook("tailscale")); err != nil || got != "tailscale" {
		t.Fatalf("auto tailscale = %q, %v", got, err)
	}
	if _, err := detectTunnelTool("auto", fakeLook()); err == nil {
		t.Fatal("expected error when no tunnel tool is installed")
	}

	args, err := tunnelArgs("cloudflared", "127.0.0.1:7780")
	if err != nil || strings.Join(args, " ") != "cloudflared tunnel --url http://127.0.0.1:7780" {
		t.Fatalf("cloudflared args = %v %v", args, err)
	}
	args, err = tunnelArgs("tailscale", "127.0.0.1:7780")
	if err != nil || strings.Join(args, " ") != "tailscale funnel 7780" {
		t.Fatalf("tailscale args = %v %v", args, err)
	}
	if u := extractTunnelURL("INF | https://abc-123.trycloudflare.com |"); u != "https://abc-123.trycloudflare.com" {
		t.Fatalf("extractTunnelURL = %q", u)
	}
}

func TestAutostartTemplates(t *testing.T) {
	path, plist, err := autostartServiceSpec("darwin", "/Users/test", "/usr/local/bin/axpace", "/Users/test/.axpace", "/Users/test/.axpace/logs/hub.log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "Library/LaunchAgents/dev.axpace.hub.plist") {
		t.Fatalf("darwin path = %s", path)
	}
	for _, want := range []string{"<string>dev.axpace.hub</string>", "<string>/usr/local/bin/axpace</string>", "<string>serve</string>", "<string>/Users/test/.axpace</string>"} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}

	path, unit, err := autostartServiceSpec("linux", "/home/test", "/usr/local/bin/axpace", "/home/test/.axpace", "/home/test/.axpace/logs/hub.log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, ".config/systemd/user/axpace.service") {
		t.Fatalf("linux path = %s", path)
	}
	if !strings.Contains(unit, `ExecStart="/usr/local/bin/axpace" serve`) || !strings.Contains(unit, `AXPACE_HOME=/home/test/.axpace`) {
		t.Fatalf("systemd unit:\n%s", unit)
	}

	if _, _, err := autostartServiceSpec("windows", "C:\\Users\\test", "axpace.exe", "C:\\.axpace", "hub.log"); err == nil {
		t.Fatal("expected unsupported OS error")
	}

	// Render empty task tree gracefully.
	var buf bytes.Buffer
	if err := renderTaskTree(&buf, nil, ""); err != nil || !strings.Contains(buf.String(), "No tasks") {
		t.Fatalf("empty tree = %q %v", buf.String(), err)
	}
	_ = executor.WorkPending
}

func TestCreditsBalanceHistoryAndDefaultPublishPrice(t *testing.T) {
	t.Setenv("AXPACE_LANG", "en")
	home := t.TempDir()
	runCLI(t, home, "", "init")

	// Start a local test ledger server.
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()
	ls, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.AdminToken = "adm-test"
	srv.Config.Handler = ls.Handler()

	// Connect ledger and add an echo space.
	runCLI(t, home, "", "credits", "use", srv.URL)
	runCLI(t, home, "", "space", "add", "helper", "--runner", "echo")

	// Publishing without --price defaults to 10 credits when ledger is configured.
	pubDefault := runCLI(t, home, "", "space", "publish", "helper", "--skill", "Community helper")
	if !strings.Contains(pubDefault, "price: 10 credits") {
		t.Fatalf("expected default price 10 credits, got:\n%s", pubDefault)
	}
	// Explicit --price 0 sets completely free.
	pubFree := runCLI(t, home, "", "space", "publish", "helper", "--price", "0")
	if !strings.Contains(pubFree, "price: 0 credits") {
		t.Fatalf("expected explicit --price 0, got:\n%s", pubFree)
	}

	priv, err := identity.LoadKey(filepath.Join(home, config.KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	hubID := identity.HubIDOf(priv)

	// Grant 40 free and 25 paid via CLI grant command.
	grantFree := runCLI(t, home, "", "credits", "grant", hubID, "40", "--admin-token", "adm-test", "--note", "starter")
	if !strings.Contains(grantFree, "balance 40 credits (free: 40, paid: 0)") {
		t.Fatalf("unexpected free grant output:\n%s", grantFree)
	}
	grantPaid := runCLI(t, home, "", "credits", "grant", hubID, "25", "--type", "paid", "--admin-token", "adm-test", "--note", "topup")
	if !strings.Contains(grantPaid, "balance 65 credits (free: 40, paid: 25)") {
		t.Fatalf("unexpected paid grant output:\n%s", grantPaid)
	}

	balOut := runCLI(t, home, "", "credits", "balance")
	if !strings.Contains(balOut, "Balance: 65 credits (free: 40, paid: 25)") {
		t.Fatalf("unexpected credits balance output:\n%s", balOut)
	}

	histOut := runCLI(t, home, "", "credits", "history")
	if !strings.Contains(histOut, "BREAKDOWN") || !strings.Contains(histOut, "free 40") || !strings.Contains(histOut, "paid 25") {
		t.Fatalf("unexpected credits history output:\n%s", histOut)
	}
}
