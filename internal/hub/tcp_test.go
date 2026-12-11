package hub_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

const tcpToken = "tcp-test-token"

type bearerTok struct {
	a2aclient.PassthroughInterceptor
}

func (bearerTok) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	req.ServiceParams.Append("Authorization", "Bearer "+tcpToken)
	return ctx, nil, nil
}

// startTCP runs a hub on both the socket and a loopback TCP port and returns the TCP base URL.
func startTCP(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "axpace.sock")
	sl, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{Socket: sock, DB: newDB(t), Agents: []config.Agent{echo("alpha"), echo("beta")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { _ = h.Serve(ctx, sl); done <- struct{}{} }()
	go func() { _ = h.ServeTCP(ctx, tl, tcpToken); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done })
	return "http://" + tl.Addr().String()
}

// An ordinary A2A client reaches the hub over TCP: resolve the card, then send with the token.
func TestTCPWithToken(t *testing.T) {
	base := startTCP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	card, err := agentcard.DefaultResolver.Resolve(ctx, base+"/a/alpha")
	if err != nil {
		t.Fatal(err)
	}
	if got := card.SupportedInterfaces[0].URL; got != base+"/a/alpha" {
		t.Fatalf("card URL = %s, want TCP URL", got)
	}
	c, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithCallInterceptors(bearerTok{}))
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("@beta 안녕"))})
	if err != nil {
		t.Fatal(err)
	}
	if got := executor.ResultText(res); got != "[alpha] beta의 답: [beta] 안녕" {
		t.Fatalf("reply = %q", got)
	}
}

func TestTCPRejects(t *testing.T) {
	base := startTCP(t)
	do := func(method, url, host, auth string) int {
		req, _ := http.NewRequest(method, url, strings.NewReader(`{}`))
		if host != "" {
			req.Host = host
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if s := do("POST", base+"/a/alpha/message:send", "", ""); s != 401 {
		t.Errorf("no token: %d, want 401", s)
	}
	if s := do("POST", base+"/a/alpha/message:send", "", "Bearer wrong"); s != 401 {
		t.Errorf("wrong token: %d, want 401", s)
	}
	if s := do("GET", base+"/axpace/api/tasks", "", ""); s != 401 {
		t.Errorf("admin without token: %d, want 401", s)
	}
	if s := do("GET", base+"/a/alpha", "evil.example:80", "Bearer "+tcpToken); s != 403 {
		t.Errorf("rebinding host: %d, want 403", s)
	}
	if s := do("GET", base+"/axpace/api/tasks", "", "Bearer "+tcpToken); s != 200 {
		t.Errorf("admin with token: %d, want 200", s)
	}
	var card a2a.AgentCard
	resp, _ := http.Get(base + "/a/alpha/.well-known/agent-card.json")
	_ = json.NewDecoder(resp.Body).Decode(&card)
	resp.Body.Close()
	if card.Name != "alpha" {
		t.Errorf("well-known card without token: %+v", card)
	}
}

func TestRequireLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:7777": true, "localhost:1": true, "[::1]:1": true, "0.0.0.0:7777": false, "192.168.0.2:1": false} {
		if err := hub.RequireLoopback(addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
