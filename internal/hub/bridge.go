package hub

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
)

// BridgePathPrefix is where remote-bridge MCP connectors attach: /bridge/{space}/mcp.
const BridgePathPrefix = "/bridge/"

// BridgeInfo describes how a remote agent connects to a remote-bridge space via MCP.
type BridgeInfo struct {
	Space     string `json:"space"`
	PublicURL string `json:"publicUrl,omitempty"`
	LocalURL  string `json:"localUrl,omitempty"`
	Token     string `json:"token"`
}

// routeBridge authenticates and dispatches requests to /bridge/{space}/mcp.
func (h *Hub) routeBridge(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, BridgePathPrefix)
	spaceName, tail, _ := strings.Cut(rest, "/")
	tail = strings.TrimRight(tail, "/")
	if spaceName == "" || tail != "mcp" {
		http.NotFound(w, r)
		return
	}
	s, ok := h.space(spaceName)
	if !ok || s.cfg.Runner != config.RunnerRemoteBridge || s.mailbox == nil {
		http.NotFound(w, r)
		return
	}
	if !h.checkBridgeToken(spaceName, r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="axpace-bridge"`)
		http.Error(w, "유효한 브리지 토큰이 필요합니다", http.StatusUnauthorized)
		return
	}
	h.bridgeHandler(spaceName).ServeHTTP(w, r)
}

func (h *Hub) checkBridgeToken(spaceName string, r *http.Request) bool {
	if h.opts.Credentials == nil {
		return false
	}
	cred, err := h.opts.Credentials.Get(spaceName, auth.BridgeScheme)
	if err != nil || cred.Secret == "" {
		return false
	}
	tok := ""
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		tok = strings.TrimSpace(v)
	} else if v := strings.TrimSpace(r.Header.Get("X-Axpace-Bridge-Token")); v != "" {
		tok = v
	}
	if tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(cred.Secret)) == 1
}

// EnsureBridgeToken returns the existing bridge token for spaceName or generates a new one.
func (h *Hub) EnsureBridgeToken(spaceName string, rotate bool) (string, error) {
	if h.opts.Credentials == nil {
		return "", errors.New("인증 저장소가 설정되지 않았습니다")
	}
	if !rotate {
		if cred, err := h.opts.Credentials.Get(spaceName, auth.BridgeScheme); err == nil && cred.Secret != "" {
			return cred.Secret, nil
		}
	}
	tok, err := auth.NewSecret()
	if err != nil {
		return "", err
	}
	if err := h.opts.Credentials.Set(spaceName, auth.Credential{
		Scheme: auth.BridgeScheme,
		Type:   "bridge",
		Secret: tok,
	}); err != nil {
		return "", err
	}
	return tok, nil
}

func (h *Hub) handleBridgeInfo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s, ok := h.space(name)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("없는 스페이스입니다: %s", name))
		return
	}
	if s.cfg.Runner != config.RunnerRemoteBridge {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("%s는 remote-bridge 스페이스가 아닙니다 (러너: %s)", name, s.cfg.Runner))
		return
	}
	rotate := r.Method == http.MethodPost
	tok, err := h.EnsureBridgeToken(name, rotate)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	info := BridgeInfo{Space: name, Token: tok}
	if h.opts.Public.URL != "" {
		info.PublicURL = strings.TrimRight(h.opts.Public.URL, "/") + BridgePathPrefix + name + "/mcp"
	}
	if h.opts.Public.Listen != "" {
		info.LocalURL = "http://" + h.opts.Public.Listen + BridgePathPrefix + name + "/mcp"
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Hub) bridgeHandler(spaceName string) http.Handler {
	h.bridgeMu.Lock()
	defer h.bridgeMu.Unlock()
	if h.bridges == nil {
		h.bridges = map[string]http.Handler{}
	}
	if existing, ok := h.bridges[spaceName]; ok {
		return existing
	}
	handler := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return h.newBridgeMCPServer(spaceName)
	}, &mcp.StreamableHTTPOptions{
		// Bridge traffic often arrives through a local tunnel (cloudflared/ngrok/tailscale) with a public Host header.
		// Requests are already gated by a 256-bit per-space Bearer token before reaching this handler.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        maxPushBody,
		SessionTimeout:             30 * time.Minute,
		Logger:                     h.log.With("bridge", spaceName),
	})
	h.bridges[spaceName] = handler
	return handler
}

func (h *Hub) dropBridgeHandler(spaceName string) {
	h.bridgeMu.Lock()
	delete(h.bridges, spaceName)
	h.bridgeMu.Unlock()
}

// --- In-process MCP tools for a remote-bridge space ---

type bridgeListWorkIn struct {
	Status string `json:"status,omitempty" jsonschema:"filter by status: pending, claimed, or all (default all)"`
}

type bridgeListWorkOut struct {
	Items []executor.WorkItem `json:"items"`
}

type bridgeWatchWorkIn struct {
	WaitSeconds *int `json:"wait_seconds,omitempty" jsonschema:"how long to wait for a pending task (default 30, max 55)"`
	Claim       bool `json:"claim,omitempty" jsonschema:"immediately claim the task when one arrives"`
}

type bridgeWatchWorkOut struct {
	Item *executor.WorkItem `json:"item,omitempty"`
	Note string             `json:"note,omitempty"`
}

type bridgeClaimWorkIn struct {
	TaskID string `json:"task_id"`
}

type bridgeAttachmentIn struct {
	Name       string `json:"name" jsonschema:"filename, e.g. report.md or concept.png"`
	MediaType  string `json:"media_type,omitempty" jsonschema:"MIME type, e.g. image/png or text/plain"`
	DataBase64 string `json:"data_base64" jsonschema:"base64-encoded file bytes"`
}

type bridgeCompleteWorkIn struct {
	TaskID      string               `json:"task_id"`
	Text        string               `json:"text" jsonschema:"result text to return to the requester"`
	Attachments []bridgeAttachmentIn `json:"attachments,omitempty" jsonschema:"optional inline base64-encoded files to attach (max 20 MB total)"`
}

type bridgeAskQuestionIn struct {
	TaskID   string `json:"task_id"`
	Question string `json:"question" jsonschema:"clarifying question for the requester"`
}

type bridgeFailWorkIn struct {
	TaskID string `json:"task_id"`
	Reason string `json:"reason" jsonschema:"reason the task could not be completed"`
}

type bridgeWorkStatusOut struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

type bridgeListSpacesIn struct{}

type bridgeListSpacesOut struct {
	Spaces []SpaceInfo `json:"spaces"`
}

type bridgeSendIn struct {
	To        string `json:"to" jsonschema:"target space name on the hub"`
	Text      string `json:"text" jsonschema:"message text"`
	ContextID string `json:"context_id,omitempty" jsonschema:"continue an earlier conversation"`
}

type bridgeSendOut struct {
	TaskID    string `json:"task_id"`
	Space     string `json:"space"`
	ContextID string `json:"context_id"`
	State     string `json:"state"`
	Result    string `json:"result,omitempty"`
}

func (h *Hub) newBridgeMCPServer(spaceName string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "axpace-bridge", Version: "0.5.0"}, &mcp.ServerOptions{
		Instructions: fmt.Sprintf(
			"You are connected as the remote-bridge agent for Axpace space %q. "+
				"Use list_work or watch_work (with claim=true) to receive incoming tasks, "+
				"and call complete_work, ask_question, or fail_work to deliver results back to the hub.",
			spaceName,
		),
	})

	getMailbox := func() (*executor.Mailbox, error) {
		s, ok := h.space(spaceName)
		if !ok || s.mailbox == nil {
			return nil, fmt.Errorf("스페이스 %s의 메일함을 찾을 수 없습니다", spaceName)
		}
		return s.mailbox, nil
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_work",
		Description: "List incoming tasks currently queued or claimed in this bridge space's mailbox.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in bridgeListWorkIn) (*mcp.CallToolResult, bridgeListWorkOut, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, bridgeListWorkOut{}, err
		}
		items := mb.List(in.Status)
		if items == nil {
			items = []executor.WorkItem{}
		}
		return nil, bridgeListWorkOut{Items: items}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "watch_work",
		Description: "Wait for a pending task in this bridge space's mailbox (up to 55s). Set claim=true to claim immediately.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeWatchWorkIn) (*mcp.CallToolResult, bridgeWatchWorkOut, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, bridgeWatchWorkOut{}, err
		}
		sec := 30
		if in.WaitSeconds != nil {
			sec = *in.WaitSeconds
		}
		if sec < 0 {
			sec = 0
		}
		if sec > maxWaitSeconds {
			sec = maxWaitSeconds
		}
		items := mb.Wait(ctx, time.Duration(sec)*time.Second)
		if len(items) == 0 {
			return nil, bridgeWatchWorkOut{Note: "No pending work right now."}, nil
		}
		item := items[0]
		if in.Claim {
			claimed, err := mb.Claim(ctx, a2a.TaskID(item.TaskID))
			if err != nil {
				return nil, bridgeWatchWorkOut{}, err
			}
			h.waitTaskState(ctx, a2a.TaskID(item.TaskID), a2a.TaskStateWorking)
			item = claimed
		}
		return nil, bridgeWatchWorkOut{Item: &item}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "claim_work",
		Description: "Claim a pending task in this bridge space's mailbox and mark it as working.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeClaimWorkIn) (*mcp.CallToolResult, executor.WorkItem, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, executor.WorkItem{}, err
		}
		if !mb.Has(a2a.TaskID(in.TaskID)) {
			return nil, executor.WorkItem{}, executor.ErrWorkNotFound
		}
		item, err := mb.Claim(ctx, a2a.TaskID(in.TaskID))
		if err != nil {
			return nil, executor.WorkItem{}, err
		}
		h.waitTaskState(ctx, a2a.TaskID(in.TaskID), a2a.TaskStateWorking)
		return nil, item, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "complete_work",
		Description: "Finish a task in this bridge space's mailbox with text and optional base64-encoded attachments.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeCompleteWorkIn) (*mcp.CallToolResult, bridgeWorkStatusOut, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		tid := a2a.TaskID(in.TaskID)
		if !mb.Has(tid) {
			return nil, bridgeWorkStatusOut{}, executor.ErrWorkNotFound
		}
		var atts []executor.InlineAttachment
		for _, a := range in.Attachments {
			raw, err := base64.StdEncoding.DecodeString(a.DataBase64)
			if err != nil {
				return nil, bridgeWorkStatusOut{}, fmt.Errorf("첨부 %q base64 디코딩 실패: %w", a.Name, err)
			}
			atts = append(atts, executor.InlineAttachment{Name: a.Name, MediaType: a.MediaType, Data: raw})
		}
		if err := mb.CompleteInline(ctx, tid, in.Text, atts); err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		h.waitTaskState(ctx, tid, a2a.TaskStateCompleted)
		return nil, bridgeWorkStatusOut{TaskID: in.TaskID, State: "completed"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ask_question",
		Description: "Ask the requester a clarifying question (transitions task to input-required).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeAskQuestionIn) (*mcp.CallToolResult, bridgeWorkStatusOut, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		tid := a2a.TaskID(in.TaskID)
		if !mb.Has(tid) {
			return nil, bridgeWorkStatusOut{}, executor.ErrWorkNotFound
		}
		if err := mb.Ask(ctx, tid, in.Question); err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		h.waitTaskState(ctx, tid, a2a.TaskStateInputRequired)
		return nil, bridgeWorkStatusOut{TaskID: in.TaskID, State: "input-required"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "fail_work",
		Description: "Report that a task in this bridge space's mailbox failed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeFailWorkIn) (*mcp.CallToolResult, bridgeWorkStatusOut, error) {
		mb, err := getMailbox()
		if err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		tid := a2a.TaskID(in.TaskID)
		if !mb.Has(tid) {
			return nil, bridgeWorkStatusOut{}, executor.ErrWorkNotFound
		}
		if err := mb.Fail(ctx, tid, in.Reason); err != nil {
			return nil, bridgeWorkStatusOut{}, err
		}
		h.waitTaskState(ctx, tid, a2a.TaskStateFailed)
		return nil, bridgeWorkStatusOut{TaskID: in.TaskID, State: "failed"}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_spaces",
		Description: "List other spaces registered on this Axpace hub.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ bridgeListSpacesIn) (*mcp.CallToolResult, bridgeListSpacesOut, error) {
		out := bridgeListSpacesOut{Spaces: []SpaceInfo{}}
		for _, n := range h.names() {
			if n == spaceName {
				continue
			}
			if sp, ok := h.space(n); ok {
				info := SpaceInfo{
					Name: sp.cfg.Name, Runner: sp.cfg.Runner, Cwd: sp.cfg.Cwd, RemoteURL: sp.cfg.URL,
					Description: sp.cfg.Description, URL: h.SpaceURL(sp.cfg.Name),
				}
				if sp.pubCard != nil {
					info.PublicURL = sp.pubCard.SupportedInterfaces[0].URL
				}
				out.Spaces = append(out.Spaces, info)
			}
		}
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "send_message",
		Description: "Delegate a task to another of the user's own spaces on this hub.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in bridgeSendIn) (*mcp.CallToolResult, bridgeSendOut, error) {
		if in.To == "" || in.Text == "" {
			return nil, bridgeSendOut{}, errors.New("to와 text가 필요합니다")
		}
		if in.To == spaceName {
			return nil, bridgeSendOut{}, errors.New("자기 자신 스페이스에는 보낼 수 없습니다")
		}
		if IsPeerRef(in.To) {
			return nil, bridgeSendOut{}, errors.New("다른 사람의 스페이스(peer/space)는 사용자 확인 후 보낼 수 있습니다")
		}
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(in.Text))
		msg.ContextID = in.ContextID
		res, err := h.Send(ctx, spaceName, in.To, msg)
		if err != nil {
			return nil, bridgeSendOut{}, err
		}
		out := bridgeSendOut{Space: in.To, Result: executor.ResultText(res)}
		switch v := res.(type) {
		case *a2a.Task:
			out.TaskID, out.ContextID, out.State = string(v.ID), v.ContextID, string(v.Status.State)
		case *a2a.Message:
			out.TaskID, out.ContextID, out.State = string(v.TaskID), v.ContextID, "completed"
		}
		return nil, out, nil
	})

	return srv
}
