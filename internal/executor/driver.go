package executor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/axpace/axpace/internal/config"
)

// DriverCaps describes optional capabilities of a CLI agent driver.
type DriverCaps struct {
	Sessions          bool
	MCPInject         bool
	HasNativeRestrict bool
}

// DriverInfo describes a registered CLI runner driver.
type DriverInfo struct {
	Name        string
	DefaultBin  string
	Description string
	Caps        DriverCaps
	Custom      bool
}

// InvokeRequest carries per-turn context for building a CLI invocation.
type InvokeRequest struct {
	Space         config.Space
	WorkDir       string
	ExecWorkDir   string
	Remote        bool
	IsolationMode string
	SessionID     string
	Prompt        string
	ContextID     string
	Socket        string
	AxpaceBin     string
}

// Invocation holds the built arguments, stdin, optional temp output file, extra owner env, and cleanup hook.
type Invocation struct {
	Args      []string
	Stdin     string
	OutFile   string
	SessionID string
	Env       map[string]string
	Cleanup   func()
}

// InvokeResult holds the parsed response text and optional updated session ID.
type InvokeResult struct {
	Text      string
	SessionID string
}

// CLIDriver defines how a local CLI coding/AI agent is invoked and parsed.
type CLIDriver interface {
	Info() DriverInfo
	BuildInvocation(req InvokeRequest) (Invocation, error)
	ParseOutput(stdout, stderr string, outFile []byte, runErr error, prevSession string) (InvokeResult, error)
}

var builtinDrivers []CLIDriver
var builtinDriverMap = map[string]CLIDriver{}

func registerBuiltinDriver(d CLIDriver) {
	info := d.Info()
	builtinDrivers = append(builtinDrivers, d)
	builtinDriverMap[info.Name] = d
}

// BuiltinDrivers returns all built-in CLI drivers in display order.
func BuiltinDrivers() []CLIDriver {
	out := make([]CLIDriver, len(builtinDrivers))
	copy(out, builtinDrivers)
	return out
}

// LookupBuiltinDriver returns the built-in CLI driver by name.
func LookupBuiltinDriver(name string) (CLIDriver, bool) {
	d, ok := builtinDriverMap[name]
	return d, ok
}

// ResolveDriver resolves a built-in CLI driver or a declarative custom YAML runner.
func ResolveDriver(name string, custom map[string]config.CustomRunner) (CLIDriver, error) {
	if d, ok := LookupBuiltinDriver(name); ok {
		return d, nil
	}
	if custom != nil {
		if r, ok := custom[name]; ok {
			return NewCustomDriver(r), nil
		}
	}
	return nil, fmt.Errorf("지원하지 않는 CLI 러너입니다: %s", name)
}

func expandTemplate(s string, vars map[string]string) (out string, usedPrompt bool) {
	if strings.Contains(s, "{{prompt}}") {
		usedPrompt = true
	}
	r := strings.NewReplacer(
		"{{prompt}}", vars["prompt"],
		"{{cwd}}", vars["cwd"],
		"{{model}}", vars["model"],
		"{{session_id}}", vars["session_id"],
	)
	return r.Replace(s), usedPrompt
}

func expandArgsTemplate(args []string, vars map[string]string) (out []string, usedPrompt bool) {
	if len(args) == 0 {
		return nil, false
	}
	out = make([]string, 0, len(args))
	for _, a := range args {
		expanded, used := expandTemplate(a, vars)
		if used {
			usedPrompt = true
		}
		out = append(out, expanded)
	}
	return out, usedPrompt
}

func lookupJSONPath(obj map[string]any, dotPath string) (string, bool) {
	if obj == nil || dotPath == "" {
		return "", false
	}
	parts := strings.Split(dotPath, ".")
	var cur any = obj
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", false
		}
		val, exists := m[p]
		if !exists {
			return "", false
		}
		cur = val
	}
	switch v := cur.(type) {
	case string:
		return v, v != ""
	case map[string]any:
		if msg, ok := v["message"].(string); ok && msg != "" {
			return msg, true
		}
		if txt, ok := v["text"].(string); ok && txt != "" {
			return txt, true
		}
	}
	return "", false
}

func parseFlexibleJSONObject(obj map[string]any, resultField, sessionField string) (text, sessionID string, isErr bool, errMsg string, recognized bool) {
	if resultField != "" {
		if v, ok := lookupJSONPath(obj, resultField); ok {
			text = v
			recognized = true
		}
	}
	if text == "" {
		for _, k := range []string{"result", "response", "text", "message", "content", "part.text", "item.text"} {
			if v, ok := lookupJSONPath(obj, k); ok {
				text = v
				recognized = true
				break
			}
		}
	}
	if sessionField != "" {
		if v, ok := lookupJSONPath(obj, sessionField); ok {
			sessionID = v
			recognized = true
		}
	}
	if sessionID == "" {
		for _, k := range []string{"session_id", "conversation_id", "conversationId", "sessionId", "thread_id", "chat_id", "sessionID"} {
			if v, ok := lookupJSONPath(obj, k); ok {
				sessionID = v
				recognized = true
				break
			}
		}
	}
	if b, ok := obj["is_error"].(bool); ok && b {
		isErr = true
		recognized = true
	}
	if eVal, exists := obj["error"]; exists && eVal != nil {
		switch e := eVal.(type) {
		case string:
			if strings.TrimSpace(e) != "" {
				isErr = true
				errMsg = strings.TrimSpace(e)
				recognized = true
			}
		case map[string]any:
			if m, ok := e["message"].(string); ok && strings.TrimSpace(m) != "" {
				isErr = true
				errMsg = strings.TrimSpace(m)
				recognized = true
			}
		case bool:
			if e {
				isErr = true
				recognized = true
			}
		}
	}
	return text, sessionID, isErr, errMsg, recognized
}

// parseFlexibleJSON extracts text, session ID, and error status from a single JSON object or JSONL stream.
func parseFlexibleJSON(stdout, resultField, sessionField string) (text, sessionID string, isErr bool, errMsg string, ok bool) {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return "", "", false, "", false
	}
	var one map[string]any
	if json.Unmarshal([]byte(s), &one) == nil {
		t, sid, ie, em, rec := parseFlexibleJSONObject(one, resultField, sessionField)
		if rec {
			return t, sid, ie, em, true
		}
	}
	var lastText, lastErrMsg string
	var lastSID string
	var lastErr bool
	found := false
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var item map[string]any
		if json.Unmarshal([]byte(line), &item) != nil {
			continue
		}
		t, sid, ie, em, rec := parseFlexibleJSONObject(item, resultField, sessionField)
		if !rec {
			continue
		}
		found = true
		if t != "" {
			lastText = t
		}
		if sid != "" {
			lastSID = sid
		}
		if ie {
			lastErr = true
			if em != "" {
				lastErrMsg = em
			}
		}
	}
	return lastText, lastSID, lastErr, lastErrMsg, found
}
