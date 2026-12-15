package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/executor"
)

// PushWebhookPath is the prefix on the public entrance where remote A2A servers
// POST asynchronous task push notifications: POST /axpace/push/{task}.
const PushWebhookPath = "/axpace/push/"

// maxPushBody caps the size of one incoming push webhook payload.
const maxPushBody = 25 << 20

type pushSubEntry struct {
	token string
	ch    chan a2a.Event
}

// pushBroker manages live per-task push webhook subscriptions on this hub.
type pushBroker struct {
	hub  *Hub
	mu   sync.Mutex
	subs map[a2a.TaskID]*pushSubEntry
}

func newPushBroker(h *Hub) *pushBroker {
	return &pushBroker{hub: h, subs: map[a2a.TaskID]*pushSubEntry{}}
}

var _ executor.PushReceiver = (*pushBroker)(nil)

// Subscribe registers a webhook callback URL + verification token for localTask.
// Returns (nil, nil) if this hub has no public URL configured.
func (b *pushBroker) Subscribe(localTask a2a.TaskID, existingToken string) (*executor.PushSubscription, error) {
	base := strings.TrimRight(b.hub.opts.Public.URL, "/")
	if base == "" {
		return nil, nil
	}
	tok := existingToken
	if tok == "" {
		var err error
		tok, err = auth.NewSecret()
		if err != nil {
			return nil, err
		}
	}
	entry := &pushSubEntry{
		token: tok,
		ch:    make(chan a2a.Event, 16),
	}
	b.mu.Lock()
	b.subs[localTask] = entry
	b.mu.Unlock()

	cfg := &a2a.PushConfig{
		ID:    string(localTask),
		URL:   base + PushWebhookPath + url.PathEscape(string(localTask)),
		Token: tok,
	}
	var once sync.Once
	closeFn := func() {
		once.Do(func() {
			b.mu.Lock()
			if b.subs[localTask] == entry {
				delete(b.subs, localTask)
			}
			b.mu.Unlock()
		})
	}
	return &executor.PushSubscription{
		Config: cfg,
		Token:  tok,
		Events: entry.ch,
		Close:  closeFn,
	}, nil
}

// deliver validates the incoming token and wakes any live subscriber for taskID.
func (b *pushBroker) deliver(ctx context.Context, taskID a2a.TaskID, token string, ev a2a.Event) (status int, err error) {
	b.mu.Lock()
	entry := b.subs[taskID]
	b.mu.Unlock()

	expected := ""
	if entry != nil {
		expected = entry.token
	} else {
		link, ok, lerr := b.hub.opts.DB.Link(ctx, string(taskID))
		if lerr != nil {
			return http.StatusInternalServerError, lerr
		}
		if !ok || link.PushToken == "" {
			return http.StatusNotFound, errors.New("등록된 푸시 대상 작업이 아닙니다")
		}
		expected = link.PushToken
	}

	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		return http.StatusUnauthorized, errors.New("푸시 알림 토큰이 올바르지 않습니다")
	}

	if entry != nil && ev != nil {
		select {
		case entry.ch <- ev:
		default:
			// Drop oldest event and enqueue latest so the follower never stalls.
			select {
			case <-entry.ch:
			default:
			}
			select {
			case entry.ch <- ev:
			default:
			}
		}
	}
	return http.StatusOK, nil
}

// handlePushWebhook handles POST /axpace/push/{task} on the public entrance.
func (h *Hub) handlePushWebhook(w http.ResponseWriter, r *http.Request) {
	taskID := a2a.TaskID(r.PathValue("task"))
	if taskID == "" {
		http.NotFound(w, r)
		return
	}
	token := pushTokenFromRequest(r)
	if token == "" {
		http.Error(w, "푸시 알림 토큰이 필요합니다", http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxPushBody+1))
	if err != nil {
		http.Error(w, "요청을 읽지 못했습니다", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > maxPushBody {
		http.Error(w, "푸시 알림 본문이 너무 큽니다", http.StatusRequestEntityTooLarge)
		return
	}

	ev, err := decodePushEvent(body)
	if err != nil {
		http.Error(w, "올바른 A2A 푸시 이벤트가 아닙니다: "+err.Error(), http.StatusBadRequest)
		return
	}

	status, err := h.push.deliver(r.Context(), taskID, token, ev)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func pushTokenFromRequest(r *http.Request) string {
	// Official A2A v1.0 header used by a2a-go/v2 push.HTTPPushSender.
	if t := strings.TrimSpace(r.Header.Get("A2A-Notification-Token")); t != "" {
		return t
	}
	// Interop fallback used by some older A2A implementations.
	if t := strings.TrimSpace(r.Header.Get("X-A2A-Notification-Token")); t != "" {
		return t
	}
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

func decodePushEvent(body []byte) (a2a.Event, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, errors.New("빈 본문")
	}
	// 1. Standard A2A v1.0 StreamResponse wrapper (used by a2a-go/v2 HTTPPushSender).
	var sr a2a.StreamResponse
	if err := json.Unmarshal(body, &sr); err == nil && sr.Event != nil {
		return sr.Event, nil
	}
	// 2. Interop fallback: raw Task JSON object.
	var task a2a.Task
	if err := json.Unmarshal(body, &task); err == nil && task.ID != "" {
		return &task, nil
	}
	return nil, errors.New("지원하지 않는 푸시 페이로드 형식")
}

// validatePushConfig guards outbound push webhook URLs against SSRF on published spaces.
func (h *Hub) validatePushConfig(cfg *a2a.PushConfig) error {
	if cfg == nil || strings.TrimSpace(cfg.URL) == "" {
		return errors.New("push URL이 비어 있습니다")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return fmt.Errorf("잘못된 push URL: %w", err)
	}
	if u.Scheme != "https" && !(h.opts.AllowLocalPush && u.Scheme == "http") {
		return errors.New("push URL은 https://만 허용합니다")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("push URL에 호스트가 없습니다")
	}
	if !h.opts.AllowLocalPush {
		if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
			return errors.New("로컬 주소는 push URL로 등록할 수 없습니다")
		}
		if ip := net.ParseIP(host); ip != nil && isDisallowedPushIP(ip) {
			return errors.New("사설/로컬 IP는 push URL로 등록할 수 없습니다")
		}
		if ips, err := net.LookupIP(host); err == nil {
			for _, ip := range ips {
				if isDisallowedPushIP(ip) {
					return errors.New("사설/로컬 IP로 해석되는 호스트는 push URL로 등록할 수 없습니다")
				}
			}
		}
	}
	return nil
}

func isDisallowedPushIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// notifyRecoveredPush delivers push notifications for a recovered task that updated state
// directly in SQLite (outside a live a2asrv execution stream).
func (h *Hub) notifyRecoveredPush(ctx context.Context, spaceName string, taskID a2a.TaskID) {
	if h.pushSender == nil {
		return
	}
	ps := h.opts.DB.PushConfigs(spaceName, nil)
	cfgs, err := ps.List(ctx, taskID)
	if err != nil || len(cfgs) == 0 {
		return
	}
	at, err := h.opts.DB.Get(ctx, taskID)
	if err != nil || at.Task == nil {
		return
	}
	for _, cfg := range cfgs {
		c := cfg
		task := at.Task
		go func() {
			if err := h.pushSender.SendPush(context.Background(), c, task); err != nil {
				h.log.Warn("복구 작업 푸시 알림 전송 실패", "space", spaceName, "task", taskID, "err", err)
			}
		}()
	}
}

func newPushSender(allowLocal bool) *push.HTTPPushSender {
	return push.NewHTTPPushSender(&push.HTTPSenderConfig{
		Timeout:              15 * time.Second,
		AllowPrivateNetworks: allowLocal,
	})
}
