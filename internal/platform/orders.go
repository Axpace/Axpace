package platform

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
)

// OrderArtifact represents a downloadable or inline artifact produced by a remote agent for a web order.
type OrderArtifact struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Filename   string `json:"filename,omitempty"`
	MediaType  string `json:"mediaType,omitempty"`
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	DataBase64 string `json:"dataBase64,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Order represents a web outsourcing request managed by the platform gateway on behalf of a logged-in buyer.
type Order struct {
	ID           string          `json:"id"`
	UserID       string          `json:"userId"`
	BuyerHubID   string          `json:"buyerHubId"`
	TargetHubID  string          `json:"targetHubId,omitempty"`
	TargetHubURL string          `json:"targetHubUrl"`
	Agent        string          `json:"agent"`
	EndpointURL  string          `json:"endpointUrl"`
	RemoteTaskID string          `json:"remoteTaskId,omitempty"`
	RemoteCtxID  string          `json:"remoteContextId,omitempty"`
	Prompt       string          `json:"prompt"`
	Price        int             `json:"price"`
	HoldID       string          `json:"holdId,omitempty"`
	State        string          `json:"state"`
	ResultText   string          `json:"resultText,omitempty"`
	Artifacts    []OrderArtifact `json:"artifacts,omitempty"`
	ErrorText    string          `json:"error,omitempty"`
	Rating       string          `json:"rating,omitempty"`
	Settled      bool            `json:"settled"`
	CreatedAt    time.Time       `json:"createdAt"`
	UpdatedAt    time.Time       `json:"updatedAt"`
}

type orderFileInput struct {
	Name       string `json:"name"`
	MediaType  string `json:"mediaType,omitempty"`
	DataBase64 string `json:"dataBase64"`
}

type createOrderRequest struct {
	TargetHubID  string           `json:"targetHubId"`
	TargetHubURL string           `json:"targetHubUrl"`
	Agent        string           `json:"agent"`
	Prompt       string           `json:"prompt"`
	Files        []orderFileInput `json:"files,omitempty"`
}

type hubSigner struct {
	key ed25519.PrivateKey
	sub string
	now func() time.Time
}

func (s *hubSigner) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	tok, err := identity.SignToken(s.key, strings.TrimRight(req.BaseURL, "/"), s.sub, s.now())
	if err != nil {
		return ctx, nil, err
	}
	req.ServiceParams.Append("Authorization", "Bearer "+tok)
	return ctx, nil, nil
}

func (s *hubSigner) After(context.Context, *a2aclient.Response) error { return nil }

func (s *Server) safeHTTPClient() *http.Client {
	return directory.SafeHTTPClient(s.HTTPClient, s.cfg.AllowHTTP)
}

func (s *Server) validateRemoteURL(ctx context.Context, rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && !(s.cfg.AllowHTTP && u.Scheme == "http")) {
		return nil, errors.New("올바른 원격 URL이 아닙니다")
	}
	if !s.cfg.AllowHTTP {
		if err := directory.CheckPublicHost(ctx, u.Hostname()); err != nil {
			return nil, fmt.Errorf("사설/로컬 호스트에는 웹 게이트웨이가 연결할 수 없습니다: %w", err)
		}
	}
	return u, nil
}

func (s *Server) validateCardInterfaces(ctx context.Context, card *a2a.AgentCard) error {
	if card == nil || len(card.SupportedInterfaces) == 0 {
		return errors.New("대상 Agent Card에 엔드포인트 URL이 없습니다")
	}
	for _, iface := range card.SupportedInterfaces {
		if iface == nil || strings.TrimSpace(iface.URL) == "" {
			continue
		}
		if _, err := s.validateRemoteURL(ctx, iface.URL); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) dialRemoteCard(ctx context.Context, card *a2a.AgentCard, key ed25519.PrivateKey) (*a2aclient.Client, error) {
	if err := s.validateCardInterfaces(ctx, card); err != nil {
		return nil, err
	}
	hc := s.safeHTTPClient()
	opts := []a2aclient.FactoryOption{
		a2aclient.WithRESTTransport(hc),
		a2aclient.WithJSONRPCTransport(hc),
		a2aclient.WithCallInterceptors(&hubSigner{key: key, sub: "web-order", now: s.Now}),
	}
	return a2aclient.NewFromCard(ctx, card, opts...)
}

func (s *Server) resolveOrderCard(ctx context.Context, req createOrderRequest) (*a2a.AgentCard, string, string, error) {
	agent := strings.TrimSpace(req.Agent)
	if agent == "" {
		return nil, "", "", errors.New("agent 이름이 필요합니다")
	}

	// 1. Try embedded directory first if targetHubId is provided.
	if strings.TrimSpace(req.TargetHubID) != "" {
		hits, err := s.Directory.Search(ctx, agent, "", directory.MaxResults)
		if err == nil {
			for _, h := range hits {
				if h.HubID == req.TargetHubID && (h.Agent == agent || catalog.Slug(h.Agent) == catalog.Slug(agent)) {
					var card a2a.AgentCard
					if json.Unmarshal(h.Card, &card) == nil {
						if err := s.validateCardInterfaces(ctx, &card); err != nil {
							return nil, "", "", err
						}
						return &card, h.HubID, h.HubURL, nil
					}
				}
			}
		}
	}

	// 2. Fallback to fetching directly from targetHubUrl.
	hubURL := strings.TrimRight(strings.TrimSpace(req.TargetHubURL), "/")
	if hubURL == "" && strings.TrimSpace(req.TargetHubID) != "" && identity.ValidHubID(req.TargetHubID) {
		hubURL = strings.TrimRight(s.cfg.URL, "/") + "/h/" + req.TargetHubID
	}
	if hubURL == "" {
		return nil, "", "", errors.New("대상 에이전트 또는 허브 주소를 찾을 수 없습니다")
	}
	if _, err := s.validateRemoteURL(ctx, hubURL); err != nil {
		return nil, "", "", err
	}

	cardURL := hubURL + "/a/" + url.PathEscape(agent) + "/.well-known/agent-card.json"
	card, err := catalog.FetchCard(ctx, s.safeHTTPClient(), cardURL)
	if err != nil {
		return nil, "", "", fmt.Errorf("대상 Agent Card 조회 실패: %w", err)
	}
	if err := s.validateCardInterfaces(ctx, card); err != nil {
		return nil, "", "", err
	}
	return card, strings.TrimSpace(req.TargetHubID), hubURL, nil
}

func extractCardPrice(card *a2a.AgentCard) int {
	if card == nil {
		return 0
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI != hub.CreditsExtension || ext.Params == nil {
			continue
		}
		switch v := ext.Params["price"].(type) {
		case int:
			return max(v, 0)
		case int64:
			if v > 0 && v <= int64(math.MaxInt) {
				return int(v)
			}
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v < float64(math.MaxInt) {
				return int(v)
			}
		}
	}
	return 0
}

func extractCardApproval(card *a2a.AgentCard) string {
	if card == nil {
		return ""
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI != hub.CreditsExtension || ext.Params == nil {
			continue
		}
		if s, ok := ext.Params["approval"].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	var req createOrderRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 25<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("prompt가 비어 있습니다"))
		return
	}

	card, targetHubID, targetHubURL, err := s.resolveOrderCard(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(card.SupportedInterfaces) == 0 || strings.TrimSpace(card.SupportedInterfaces[0].URL) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("대상 Agent Card에 엔드포인트 URL이 없습니다"))
		return
	}
	endpointURL := strings.TrimRight(card.SupportedInterfaces[0].URL, "/")
	price := extractCardPrice(card)
	orderID := "ord_" + randomHex(10)

	var holdID string
	if price > 0 {
		if !identity.ValidHubID(targetHubID) {
			writeErr(w, http.StatusBadRequest, errors.New("유료 에이전트 외주에는 유효한 targetHubId(hub:...)가 필요합니다"))
			return
		}
		ttlSeconds := int64(24 * 3600)
		if extractCardApproval(card) == "manual" {
			ttlSeconds = 72 * 3600
		}
		h, status, herr := s.Ledger.CreateHoldDirect(r.Context(), u.BuyerHubID, ledger.CreateHoldRequest{
			TaskID:      orderID,
			ProviderHub: targetHubID,
			Space:       req.Agent,
			Amount:      int64(price),
			TTLSeconds:  ttlSeconds,
		})
		if herr != nil {
			writeErr(w, status, herr)
			return
		}
		holdID = h.HoldID
	}

	releaseHoldOnSendFail := func(reason string) {
		if holdID != "" {
			_, _, _ = s.Ledger.ReleaseHoldDirect(context.Background(), holdID, "", reason, true)
		}
	}

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(req.Prompt))
	for _, f := range req.Files {
		raw, derr := base64.StdEncoding.DecodeString(f.DataBase64)
		if derr != nil {
			releaseHoldOnSendFail("invalid attachment")
			writeErr(w, http.StatusBadRequest, fmt.Errorf("첨부 파일 %s 디코딩 실패: %w", f.Name, derr))
			return
		}
		part := a2a.NewRawPart(raw)
		part.Filename = strings.TrimSpace(f.Name)
		part.MediaType = strings.TrimSpace(f.MediaType)
		if part.MediaType == "" {
			part.MediaType = "application/octet-stream"
		}
		msg.Parts = append(msg.Parts, part)
	}
	if price > 0 {
		msg.SetMeta(executor.MetaCredits, price)
		if holdID != "" {
			msg.SetMeta(executor.MetaHoldID, holdID)
		}
	}

	client, err := s.dialRemoteCard(r.Context(), card, u.buyerKey)
	if err != nil {
		releaseHoldOnSendFail("dial failed")
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Destroy()

	res, err := client.SendMessage(r.Context(), &a2a.SendMessageRequest{
		Message: msg,
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		releaseHoldOnSendFail("send failed")
		writeErr(w, http.StatusBadGateway, fmt.Errorf("에이전트 요청 전송 실패: %w", err))
		return
	}

	now := s.Now()
	ord := Order{
		ID:           orderID,
		UserID:       u.ID,
		BuyerHubID:   u.BuyerHubID,
		TargetHubID:  targetHubID,
		TargetHubURL: targetHubURL,
		Agent:        req.Agent,
		EndpointURL:  endpointURL,
		Prompt:       req.Prompt,
		Price:        price,
		HoldID:       holdID,
		State:        normalizeTaskState(a2a.TaskStateSubmitted),
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	var completedTask *a2a.Task
	switch v := res.(type) {
	case *a2a.Task:
		ord.RemoteTaskID = string(v.ID)
		ord.RemoteCtxID = v.ContextID
		ord.State = normalizeTaskState(v.Status.State)
		if v.Status.Message != nil {
			ord.ResultText = executor.TextOf(v.Status.Message)
		}
		ord.Artifacts = extractOrderArtifacts(v.Artifacts)
		if v.Status.State == a2a.TaskStateCompleted {
			completedTask = v
		} else if v.Status.State == a2a.TaskStateFailed || v.Status.State == a2a.TaskStateRejected || v.Status.State == a2a.TaskStateCanceled {
			ord.ErrorText = ord.ResultText
			releaseHoldOnSendFail(ord.State)
		}
	case *a2a.Message:
		ord.State = normalizeTaskState(a2a.TaskStateCompleted)
		ord.ResultText = executor.TextOf(v)
	}

	if completedTask != nil {
		if s.settleOrderReceipt(r.Context(), &ord, u.buyerKey, completedTask) {
			ord.Settled = true
		}
	}

	if err := s.insertOrder(r.Context(), &ord); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.mOrders != nil {
		s.mOrders.With(ord.State).Inc()
	}

	if ord.RemoteTaskID != "" && !isTerminalOrWaitingState(ord.State) {
		s.launchOrderTracker(ord.ID, u.buyerKey, card)
	}

	writeJSON(w, http.StatusCreated, ord)
}

func normalizeTaskState(st a2a.TaskState) string {
	switch st {
	case a2a.TaskStateSubmitted:
		return "submitted"
	case a2a.TaskStateWorking:
		return "working"
	case a2a.TaskStateInputRequired:
		return "input-required"
	case a2a.TaskStateAuthRequired:
		return "auth-required"
	case a2a.TaskStateCompleted:
		return "completed"
	case a2a.TaskStateFailed:
		return "failed"
	case a2a.TaskStateRejected:
		return "rejected"
	case a2a.TaskStateCanceled:
		return "canceled"
	default:
		s := strings.ToLower(string(st))
		s = strings.TrimPrefix(s, "task_state_")
		return strings.ReplaceAll(s, "_", "-")
	}
}

func isTerminalState(st string) bool {
	switch st {
	case "completed", "failed", "rejected", "canceled":
		return true
	}
	return false
}

func isTerminalOrWaitingState(st string) bool {
	return isTerminalState(st) || st == "input-required"
}

func (s *Server) launchOrderTracker(orderID string, buyerKey ed25519.PrivateKey, card *a2a.AgentCard) {
	s.trackWg.Add(1)
	go func() {
		defer s.trackWg.Done()
		s.trackOrder(s.ctx, orderID, buyerKey, card)
	}()
}

func (s *Server) trackOrder(ctx context.Context, orderID string, buyerKey ed25519.PrivateKey, card *a2a.AgentCard) {
	ord, err := s.getOrderByID(ctx, orderID)
	if err != nil || ord.RemoteTaskID == "" {
		return
	}
	client, err := s.dialRemoteCard(ctx, card, buyerKey)
	if err != nil {
		s.Log.Warn("주문 추적 클라이언트 생성 실패", "order", orderID, "err", err)
		return
	}
	defer client.Destroy()

	delay := 150 * time.Millisecond
	const maxDelay = 2 * time.Second
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}

		remote, gerr := client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(ord.RemoteTaskID)})
		if gerr != nil {
			failures++
			if failures >= 120 {
				return
			}
			delay = min(delay*2, maxDelay)
			continue
		}
		failures = 0
		st := normalizeTaskState(remote.Status.State)
		text := ""
		if remote.Status.Message != nil {
			text = executor.TextOf(remote.Status.Message)
		}
		arts := extractOrderArtifacts(remote.Artifacts)

		if st != ord.State || text != ord.ResultText || len(arts) != len(ord.Artifacts) {
			ord.State = st
			ord.ResultText = text
			ord.Artifacts = arts
			ord.UpdatedAt = s.Now()
			if remote.Status.State == a2a.TaskStateFailed || remote.Status.State == a2a.TaskStateRejected || remote.Status.State == a2a.TaskStateCanceled {
				ord.ErrorText = text
			}
			_ = s.updateTrackedOrderState(ctx, &ord)
			delay = 150 * time.Millisecond
		} else {
			delay = min(delay*2, maxDelay)
		}

		switch remote.Status.State {
		case a2a.TaskStateCompleted:
			if s.settleOrderReceipt(ctx, &ord, buyerKey, remote) {
				ord.Settled = true
				_ = s.updateOrderState(ctx, &ord)
			}
			if s.mOrders != nil {
				s.mOrders.With(ord.State).Inc()
			}
			return
		case a2a.TaskStateFailed, a2a.TaskStateRejected, a2a.TaskStateCanceled:
			if ord.HoldID != "" {
				_, _, _ = s.Ledger.ReleaseHoldDirect(ctx, ord.HoldID, "", ord.State, true)
			}
			if s.mOrders != nil {
				s.mOrders.With(ord.State).Inc()
			}
			return
		case a2a.TaskStateInputRequired:
			if s.mOrders != nil {
				s.mOrders.With(ord.State).Inc()
			}
			return
		}
	}
}

func (s *Server) settleOrderReceipt(ctx context.Context, ord *Order, buyerKey ed25519.PrivateKey, remote *a2a.Task) bool {
	if ord.Settled || ord.Price <= 0 || remote == nil || remote.Status.Message == nil {
		return ord.Settled
	}
	rcpt, ok, err := ledger.FromMetadata(remote.Status.Message.Metadata)
	if !ok || err != nil {
		return false
	}
	if rcpt.Payload.Amount <= 0 || rcpt.Payload.RequesterHub != ord.BuyerHubID {
		return false
	}
	if ord.TargetHubID != "" && rcpt.Payload.ProviderHub != ord.TargetHubID {
		return false
	}
	if rcpt.Payload.Amount > int64(ord.Price) {
		return false
	}
	if err := rcpt.VerifyProvider(); err != nil {
		s.Log.Warn("웹 주문 제공자 영수증 서명 검증 실패", "order", ord.ID, "err", err)
		return false
	}
	if ord.HoldID != "" && rcpt.Payload.HoldID != ord.HoldID {
		s.Log.Warn("웹 주문 영수증 에스크로 홀드 ID 불일치", "order", ord.ID, "want", ord.HoldID, "got", rcpt.Payload.HoldID)
		return false
	}
	if err := rcpt.SignRequester(buyerKey); err != nil {
		s.Log.Warn("웹 주문 요청자 공동 서명 실패", "order", ord.ID, "err", err)
		return false
	}
	if _, _, serr := s.Ledger.SettleDirect(ctx, *rcpt); serr != nil {
		s.Log.Warn("웹 주문 원장 정산 실패", "order", ord.ID, "err", serr)
		return false
	}
	return true
}

func extractOrderArtifacts(list []*a2a.Artifact) []OrderArtifact {
	out := make([]OrderArtifact, 0, len(list))
	for _, art := range list {
		if art == nil {
			continue
		}
		for _, p := range art.Parts {
			if p == nil {
				continue
			}
			item := OrderArtifact{
				ID:        string(art.ID),
				Name:      art.Name,
				Filename:  p.Filename,
				MediaType: p.MediaType,
			}
			switch c := p.Content.(type) {
			case a2a.Text:
				item.Kind = "text"
				item.Text = string(c)
			case a2a.Raw:
				item.Kind = "raw"
				item.DataBase64 = base64.StdEncoding.EncodeToString([]byte(c))
			case a2a.URL:
				item.Kind = "url"
				item.URL = string(c)
			case a2a.Data:
				item.Kind = "data"
				b, _ := json.MarshalIndent(c, "", "  ")
				item.Text = string(b)
			}
			out = append(out, item)
		}
	}
	return out
}

func (s *Server) insertOrder(ctx context.Context, ord *Order) error {
	artJSON, _ := json.Marshal(ord.Artifacts)
	settled := 0
	if ord.Settled {
		settled = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO orders (id, user_id, buyer_hub_id, target_hub_id, target_hub_url, agent, endpoint_url, remote_task_id, remote_ctx_id, prompt, price, hold_id, state, result_text, artifacts_json, error_text, rating, settled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ord.ID, ord.UserID, ord.BuyerHubID, ord.TargetHubID, ord.TargetHubURL, ord.Agent, ord.EndpointURL,
		ord.RemoteTaskID, ord.RemoteCtxID, ord.Prompt, ord.Price, ord.HoldID, ord.State, ord.ResultText,
		string(artJSON), ord.ErrorText, ord.Rating, settled, ord.CreatedAt.UnixNano(), ord.UpdatedAt.UnixNano(),
	)
	return err
}

func (s *Server) updateOrderState(ctx context.Context, ord *Order) error {
	artJSON, _ := json.Marshal(ord.Artifacts)
	settled := 0
	if ord.Settled {
		settled = 1
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE orders SET state = ?, result_text = ?, artifacts_json = ?, error_text = ?, settled = ?, rating = ?, updated_at = ? WHERE id = ?`,
		ord.State, ord.ResultText, string(artJSON), ord.ErrorText, settled, ord.Rating, s.Now().UnixNano(), ord.ID,
	)
	return err
}

func (s *Server) updateTrackedOrderState(ctx context.Context, ord *Order) error {
	artJSON, _ := json.Marshal(ord.Artifacts)
	settled := 0
	if ord.Settled {
		settled = 1
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE orders SET state = ?, result_text = ?, artifacts_json = ?, error_text = ?, settled = ?, rating = ?, updated_at = ? WHERE id = ? AND state NOT IN ('completed','failed','rejected','canceled')`,
		ord.State, ord.ResultText, string(artJSON), ord.ErrorText, settled, ord.Rating, s.Now().UnixNano(), ord.ID,
	)
	return err
}

func scanOrder(row interface{ Scan(dest ...any) error }) (Order, error) {
	var ord Order
	var artJSON string
	var settled int
	var cAt, uAt int64
	err := row.Scan(
		&ord.ID, &ord.UserID, &ord.BuyerHubID, &ord.TargetHubID, &ord.TargetHubURL,
		&ord.Agent, &ord.EndpointURL, &ord.RemoteTaskID, &ord.RemoteCtxID, &ord.Prompt,
		&ord.Price, &ord.HoldID, &ord.State, &ord.ResultText, &artJSON, &ord.ErrorText,
		&ord.Rating, &settled, &cAt, &uAt,
	)
	if err != nil {
		return Order{}, err
	}
	ord.Settled = settled != 0
	ord.CreatedAt = time.Unix(0, cAt)
	ord.UpdatedAt = time.Unix(0, uAt)
	if artJSON != "" {
		_ = json.Unmarshal([]byte(artJSON), &ord.Artifacts)
	}
	return ord, nil
}

func (s *Server) getOrderByID(ctx context.Context, id string) (Order, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, buyer_hub_id, target_hub_id, target_hub_url, agent, endpoint_url, remote_task_id, remote_ctx_id, prompt, price, hold_id, state, result_text, artifacts_json, error_text, rating, settled, created_at, updated_at
		 FROM orders WHERE id = ?`, id,
	)
	return scanOrder(row)
}

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	rows, err := s.db.QueryContext(r.Context(),
		`SELECT id, user_id, buyer_hub_id, target_hub_id, target_hub_url, agent, endpoint_url, remote_task_id, remote_ctx_id, prompt, price, hold_id, state, result_text, artifacts_json, error_text, rating, settled, created_at, updated_at
		 FROM orders WHERE user_id = ? ORDER BY created_at DESC LIMIT 100`, u.ID,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	out := []Order{}
	for rows.Next() {
		ord, serr := scanOrder(rows)
		if serr != nil {
			writeErr(w, http.StatusInternalServerError, serr)
			return
		}
		out = append(out, ord)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	ord, err := s.getOrderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("주문을 찾을 수 없습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if ord.UserID != u.ID {
		writeErr(w, http.StatusForbidden, errors.New("이 주문을 조회할 권한이 없습니다"))
		return
	}
	writeJSON(w, http.StatusOK, ord)
}

func (s *Server) handleReplyOrder(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	ord, err := s.getOrderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("주문을 찾을 수 없습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if ord.UserID != u.ID {
		writeErr(w, http.StatusForbidden, errors.New("권한이 없습니다"))
		return
	}
	if ord.RemoteTaskID == "" || ord.State != "input-required" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("현재 상태(%s)에서는 답변을 보낼 수 없습니다", ord.State))
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("답변 내용(text)이 필요합니다"))
		return
	}
	card := &a2a.AgentCard{
		Name:                ord.Agent,
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(ord.EndpointURL, a2a.TransportProtocolHTTPJSON)},
	}
	client, err := s.dialRemoteCard(r.Context(), card, u.buyerKey)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Destroy()

	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(req.Text))
	msg.TaskID = a2a.TaskID(ord.RemoteTaskID)
	msg.ContextID = ord.RemoteCtxID
	if _, err := client.SendMessage(r.Context(), &a2a.SendMessageRequest{
		Message: msg,
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	}); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	ord.State = normalizeTaskState(a2a.TaskStateWorking)
	_ = s.updateOrderState(r.Context(), &ord)
	s.launchOrderTracker(ord.ID, u.buyerKey, card)
	writeJSON(w, http.StatusOK, ord)
}

func (s *Server) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	ord, err := s.getOrderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("주문을 찾을 수 없습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if ord.UserID != u.ID {
		writeErr(w, http.StatusForbidden, errors.New("권한이 없습니다"))
		return
	}
	if ord.Settled || isTerminalState(ord.State) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("이미 종료되거나 정산된 주문(%s)은 취소할 수 없습니다", ord.State))
		return
	}
	if ord.RemoteTaskID != "" {
		card := &a2a.AgentCard{
			Name:                ord.Agent,
			SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(ord.EndpointURL, a2a.TransportProtocolHTTPJSON)},
		}
		if client, derr := s.dialRemoteCard(r.Context(), card, u.buyerKey); derr == nil {
			_, _ = client.CancelTask(r.Context(), &a2a.CancelTaskRequest{ID: a2a.TaskID(ord.RemoteTaskID)})
			_ = client.Destroy()
		}
	}
	if ord.HoldID != "" && !ord.Settled {
		_, _, _ = s.Ledger.ReleaseHoldDirect(r.Context(), ord.HoldID, "", "buyer canceled", true)
	}
	ord.State = normalizeTaskState(a2a.TaskStateCanceled)
	_ = s.updateOrderState(r.Context(), &ord)
	writeJSON(w, http.StatusOK, ord)
}

func (s *Server) handleRateOrder(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	ord, err := s.getOrderByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("주문을 찾을 수 없습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if ord.UserID != u.ID {
		writeErr(w, http.StatusForbidden, errors.New("권한이 없습니다"))
		return
	}
	if ord.State != "completed" {
		writeErr(w, http.StatusBadRequest, errors.New("완료된 주문만 평가할 수 있습니다"))
		return
	}
	var req struct {
		Rating string `json:"rating"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil || (req.Rating != "good" && req.Rating != "bad") {
		writeErr(w, http.StatusBadRequest, errors.New("rating은 good 또는 bad여야 합니다"))
		return
	}

	synced := false
	if identity.ValidHubID(ord.TargetHubID) {
		taskID := ord.RemoteTaskID
		if taskID == "" {
			taskID = ord.ID
		}
		dc := &directory.Client{URL: s.cfg.URL, Key: u.buyerKey, HTTP: s.HTTPClient, Now: s.Now}
		if serr := dc.SubmitRating(r.Context(), directory.RatingSubmission{
			TaskID:    taskID,
			TargetHub: ord.TargetHubID,
			Agent:     ord.Agent,
			Rating:    req.Rating,
		}); serr == nil {
			synced = true
		} else {
			s.Log.Warn("웹 주문 디렉터리 평판 반영 실패", "order", ord.ID, "err", serr)
		}
	}
	ord.Rating = req.Rating
	_ = s.updateOrderState(r.Context(), &ord)
	writeJSON(w, http.StatusOK, map[string]any{
		"order":  ord,
		"synced": synced,
	})
}

func (s *Server) handleBuyerBalance(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	acc, err := s.Ledger.BalanceDirect(r.Context(), u.BuyerHubID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *Server) handleBuyerHistory(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	hist, err := s.Ledger.HistoryDirect(r.Context(), u.BuyerHubID, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (s *Server) handleBuyerGrant(w http.ResponseWriter, r *http.Request) {
	authorizedAdmin := false
	if s.cfg.AdminToken != "" {
		if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok &&
			subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AdminToken)) == 1 {
			authorizedAdmin = true
		}
	}
	var req struct {
		HubID      string `json:"hubId,omitempty"`
		Amount     int64  `json:"amount"`
		CreditType string `json:"creditType,omitempty"`
		Note       string `json:"note,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !authorizedAdmin && !s.cfg.AllowDevAuth {
		writeErr(w, http.StatusForbidden, errors.New("개발용 충전(AllowDevAuth) 또는 관리자 토큰이 필요합니다"))
		return
	}
	targetHub := strings.TrimSpace(req.HubID)
	if targetHub == "" {
		u, err := s.authenticateSession(r)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, err)
			return
		}
		targetHub = u.BuyerHubID
	}
	creditType := req.CreditType
	if !authorizedAdmin {
		creditType = ledger.CreditFree
	}
	acc, err := s.Ledger.GrantWithTypeDirect(r.Context(), targetHub, req.Amount, creditType, req.Note)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, acc)
}
