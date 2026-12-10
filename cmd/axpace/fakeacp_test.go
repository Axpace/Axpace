package main

// A tiny ACP agent for tests, run as a child process: `<test binary> fake-acp`.
// It behaves like a coding agent that has the hub's MCP tools:
//
//   - "@<agent> <text>": asks permission to use mcp__axpace__send_message (the hub approves it by
//     itself), then calls the tool through the MCP server the hub put in the session and replies
//     "[me] <agent>의 답: <result>".
//   - "ask <text>": asks permission to run a shell command and replies whether it was allowed.
//   - anything else: replies "[me] <text>".

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type fakeACP struct {
	name string
	out  *json.Encoder
	wmu  sync.Mutex

	mu      sync.Mutex
	nextID  int
	pending map[string]chan json.RawMessage
	mcp     map[string]json.RawMessage // session → its axpace MCP server entry
	nextSes int
}

func runFakeACP() {
	f := &fakeACP{
		name:    os.Getenv("AXPACE_AGENT"),
		out:     json.NewEncoder(os.Stdout),
		pending: map[string]chan json.RawMessage{},
		mcp:     map[string]json.RawMessage{},
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var m rpcMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" { // response to our request
			f.mu.Lock()
			ch := f.pending[string(m.ID)]
			delete(f.pending, string(m.ID))
			f.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		go f.handle(m)
	}
	os.Exit(0)
}

func (f *fakeACP) send(m rpcMsg) {
	m.JSONRPC = "2.0"
	f.wmu.Lock()
	defer f.wmu.Unlock()
	_ = f.out.Encode(m)
}

func (f *fakeACP) respond(id json.RawMessage, result any) {
	b, _ := json.Marshal(result)
	f.send(rpcMsg{ID: id, Result: b})
}

func (f *fakeACP) call(method string, params any) json.RawMessage {
	f.mu.Lock()
	f.nextID++
	id := json.RawMessage(fmt.Sprint(f.nextID))
	ch := make(chan json.RawMessage, 1)
	f.pending[string(id)] = ch
	f.mu.Unlock()
	b, _ := json.Marshal(params)
	f.send(rpcMsg{ID: id, Method: method, Params: b})
	return <-ch
}

func (f *fakeACP) handle(m rpcMsg) {
	switch m.Method {
	case "initialize":
		f.respond(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": false}})
	case "session/new":
		var p struct {
			MCPServers []json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(m.Params, &p)
		f.mu.Lock()
		f.nextSes++
		id := fmt.Sprintf("s%d", f.nextSes)
		for _, s := range p.MCPServers {
			var e struct{ Name string }
			if json.Unmarshal(s, &e) == nil && e.Name == "axpace" {
				f.mcp[id] = s
			}
		}
		f.mu.Unlock()
		f.respond(m.ID, map[string]any{"sessionId": id})
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(m.Params, &p)
		var text string
		for _, b := range p.Prompt {
			text += b.Text
		}
		reply := f.work(p.SessionID, strings.TrimSpace(text))
		f.send(rpcMsg{Method: "session/update", Params: mustJSON(map[string]any{
			"sessionId": p.SessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": reply},
			},
		})})
		f.respond(m.ID, map[string]any{"stopReason": "end_turn"})
	case "session/cancel":
	default:
		if len(m.ID) > 0 {
			f.send(rpcMsg{ID: m.ID, Error: mustJSON(map[string]any{"code": -32601, "message": "not found"})})
		}
	}
}

func (f *fakeACP) permission(session, title, kind string) bool {
	res := f.call("session/request_permission", map[string]any{
		"sessionId": session,
		"toolCall":  map[string]any{"toolCallId": "tc1", "title": title, "kind": kind},
		"options": []map[string]any{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "deny", "name": "Reject", "kind": "reject_once"},
		},
	})
	var r struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	_ = json.Unmarshal(res, &r)
	return r.Outcome.Outcome == "selected" && r.Outcome.OptionID == "allow"
}

func (f *fakeACP) work(session, text string) string {
	switch {
	case strings.HasPrefix(text, "ask "):
		if f.permission(session, "rm -rf build", "execute") {
			return fmt.Sprintf("[%s] 허락받음: %s", f.name, strings.TrimPrefix(text, "ask "))
		}
		return fmt.Sprintf("[%s] 거절됨", f.name)
	case strings.HasPrefix(text, "@"):
		to, rest, _ := strings.Cut(text[1:], " ")
		if !f.permission(session, "mcp__axpace__send_message", "other") {
			return fmt.Sprintf("[%s] 도구 사용이 거절됨", f.name)
		}
		res, err := f.callTool(session, "send_message", map[string]any{"to": to, "text": rest})
		if err != nil {
			return fmt.Sprintf("[%s] 오류: %v", f.name, err)
		}
		return fmt.Sprintf("[%s] %s의 답: %s", f.name, to, res)
	}
	return fmt.Sprintf("[%s] %s", f.name, text)
}

// callTool runs the session's axpace MCP server the way a real agent would and calls a tool.
func (f *fakeACP) callTool(session, tool string, args map[string]any) (string, error) {
	f.mu.Lock()
	raw := f.mcp[session]
	f.mu.Unlock()
	if raw == nil {
		return "", fmt.Errorf("세션에 axpace MCP 서버가 없습니다")
	}
	var srv struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Env     []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"env"`
	}
	if err := json.Unmarshal(raw, &srv); err != nil {
		return "", err
	}
	cmd := exec.Command(srv.Command, srv.Args...)
	cmd.Env = os.Environ()
	for _, e := range srv.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "fake-acp", Version: "0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		return "", err
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out struct {
		State  string `json:"state"`
		Result string `json:"result"`
	}
	_ = json.Unmarshal(b, &out)
	if res.IsError || out.State != "completed" {
		var sb strings.Builder
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				sb.WriteString(t.Text)
			}
		}
		return "", fmt.Errorf("%s %s", out.State, sb.String())
	}
	return out.Result, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
