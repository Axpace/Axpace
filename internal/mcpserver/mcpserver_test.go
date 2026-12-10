package mcpserver_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/mcpserver"
	"github.com/axpace/axpace/internal/store"
)

// The user's own app (no --as) lists agents and hands one a task; the hub records it as from the user.
func TestUserModeSendMessage(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "axpace.sock")
	db, err := store.Open(filepath.Join(dir, "axpace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ln, err := hub.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(hub.Options{Socket: sock, DB: db, Agents: []config.Agent{{Name: "alpha", Kind: config.KindEcho}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Serve(ctx, ln) }()

	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = mcpserver.New(&mcpserver.Server{Socket: sock}).Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	call := func(name string, args map[string]any, out any) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}

	var agents struct{ Agents []mcpserver.AgentOut }
	call("list_agents", map[string]any{}, &agents)
	if len(agents.Agents) != 1 || agents.Agents[0].Name != "alpha" {
		t.Fatalf("agents = %+v", agents)
	}

	var out mcpserver.TaskOut
	call("send_message", map[string]any{"to": "alpha", "text": "안녕"}, &out)
	if out.State != "completed" || out.Result != "[alpha] 안녕" {
		t.Fatalf("send_message = %+v", out)
	}
	found, err := db.Find(ctx, store.Query{Agent: "alpha"})
	if err != nil || len(found) != 1 {
		t.Fatalf("tasks = %v %v", found, err)
	}
	if from := found[0].Task.History[0].Metadata[executor.MetaFrom]; from != hub.UserMe {
		t.Fatalf("from = %v", from)
	}
}
