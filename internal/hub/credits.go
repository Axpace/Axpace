package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/store"
)

func (h *Hub) creditRoutes() {
	m := h.mux
	m.HandleFunc("GET /axpace/api/credits/balance", h.handleCreditBalance)
	m.HandleFunc("GET /axpace/api/credits/history", h.handleCreditHistory)
	m.HandleFunc("POST /axpace/api/credits/settle", h.handleCreditSettle)
}

func (h *Hub) ledgerURL() string {
	h.ledgerMu.RLock()
	defer h.ledgerMu.RUnlock()
	return strings.TrimRight(h.ledgerCfg.URL, "/")
}

// SetLedger updates the central ledger URL on config reload.
func (h *Hub) SetLedger(cfg config.Ledger) {
	h.ledgerMu.Lock()
	h.ledgerCfg = cfg
	h.ledgerMu.Unlock()
}

func (h *Hub) ledgerClient() (*ledger.Client, error) {
	u := h.ledgerURL()
	if u == "" {
		return nil, errors.New("중앙 크레딧 원장이 설정되지 않았습니다 (axpace credits use <주소>)")
	}
	if h.opts.Key == nil {
		return nil, errors.New("허브 키가 없습니다")
	}
	return &ledger.Client{URL: u, Key: h.opts.Key, HTTP: h.opts.HTTPClient, Now: h.opts.Now}, nil
}

func parseCredits(v any) int {
	switch x := v.(type) {
	case int:
		return max(x, 0)
	case int64:
		if x <= 0 {
			return 0
		}
		if x > int64(math.MaxInt) {
			return math.MaxInt
		}
		return int(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 {
			return 0
		}
		if x >= float64(math.MaxInt) {
			return math.MaxInt
		}
		return int(x)
	}
	return 0
}

// cardPrice extracts the declared credit price from a card's Axpace credits extension (0 if absent).
func cardPrice(card *a2a.AgentCard) int {
	if card == nil {
		return 0
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI != CreditsExtension || ext.Params == nil {
			continue
		}
		return parseCredits(ext.Params["price"])
	}
	return 0
}

func cardLedgerURL(card *a2a.AgentCard) string {
	if card == nil {
		return ""
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI != CreditsExtension || ext.Params == nil {
			continue
		}
		if u, ok := ext.Params["ledgerUrl"].(string); ok {
			return strings.TrimRight(strings.TrimSpace(u), "/")
		}
	}
	return ""
}

func cardApproval(card *a2a.AgentCard) string {
	if card == nil {
		return ""
	}
	for _, ext := range card.Capabilities.Extensions {
		if ext.URI != CreditsExtension || ext.Params == nil {
			continue
		}
		if a, ok := ext.Params["approval"].(string); ok {
			return strings.TrimSpace(a)
		}
	}
	return ""
}

func (h *Hub) taskHoldIDFromDB(ctx context.Context, taskID a2a.TaskID) string {
	at, err := h.opts.DB.Get(ctx, taskID)
	if err != nil {
		return ""
	}
	for _, m := range at.Task.History {
		if id := messageHoldID(m); id != "" {
			return id
		}
	}
	return ""
}

func (h *Hub) releaseHoldID(ctx context.Context, holdID, reason string) {
	holdID = strings.TrimSpace(holdID)
	if holdID == "" {
		return
	}
	lc, err := h.ledgerClient()
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := lc.ReleaseHold(rctx, holdID, reason); err != nil {
		h.log.Warn("에스크로 홀드 반환 실패", "hold", holdID, "reason", reason, "err", err)
	}
}

func (h *Hub) releaseTaskHold(ctx context.Context, taskID a2a.TaskID, reason string) {
	if holdID := h.taskHoldIDFromDB(ctx, taskID); holdID != "" {
		h.releaseHoldID(ctx, holdID, reason)
	}
}

func messageMaxSpend(m *a2a.Message) int {
	if m == nil || m.Metadata == nil {
		return 0
	}
	return parseCredits(m.Metadata[executor.MetaCredits])
}

// handleRemoteComplete inspects a completed peer task for a provider-signed receipt, verifies it,
// co-signs it as the requester, stores it locally, and settles it asynchronously on the central ledger.
func (h *Hub) handleRemoteComplete(ctx context.Context, localTaskID a2a.TaskID, peerRef string, remote *a2a.Task) {
	if remote == nil || remote.Status.Message == nil || h.opts.Key == nil {
		return
	}
	rcpt, ok, err := ledger.FromMetadata(remote.Status.Message.Metadata)
	if !ok {
		return
	}
	if err != nil {
		h.log.Warn("크레딧 영수증 파싱 실패", "task", localTaskID, "peer", peerRef, "err", err)
		return
	}
	if rcpt.Payload.Amount <= 0 {
		return
	}
	peer, pa, err := h.opts.DB.PeerAgent(ctx, peerRef)
	if err != nil || peer.HubID == "" {
		return
	}
	if rcpt.Payload.ProviderHub != peer.HubID || rcpt.Payload.RequesterHub != h.opts.HubID {
		h.log.Warn("크레딧 영수증 당사자 불일치", "task", localTaskID, "peer", peerRef)
		return
	}
	if rcpt.Payload.TaskID != string(remote.ID) || rcpt.Payload.Space != pa.Name {
		h.log.Warn("크레딧 영수증 작업·스페이스 불일치", "task", localTaskID, "rcptTask", rcpt.Payload.TaskID, "remoteTask", remote.ID, "rcptSpace", rcpt.Payload.Space, "wantSpace", pa.Name)
		return
	}
	if myLedger := h.ledgerURL(); myLedger != "" && rcpt.Payload.LedgerURL != "" && strings.TrimRight(strings.TrimSpace(rcpt.Payload.LedgerURL), "/") != myLedger {
		h.log.Warn("크레딧 영수증 원장 주소 불일치", "task", localTaskID, "rcptLedger", rcpt.Payload.LedgerURL, "ledger", myLedger)
		return
	}
	if _, exists, rerr := h.opts.DB.ReceiptByTask(ctx, string(localTaskID)); rerr != nil || exists {
		return
	}
	if err := rcpt.VerifyProvider(); err != nil {
		h.log.Warn("제공자 크레딧 영수증 서명 검증 실패", "task", localTaskID, "err", err)
		return
	}
	// Fail closed: never co-sign if we cannot verify the authorized maxSpend on the local task.
	at, err := h.opts.DB.Get(ctx, localTaskID)
	if err != nil || len(at.Task.History) == 0 {
		h.log.Warn("영수증 한도 확인용 로컬 작업 기록이 없습니다", "task", localTaskID, "err", err)
		return
	}
	if maxSpend := messageMaxSpend(at.Task.History[0]); rcpt.Payload.Amount > int64(maxSpend) {
		h.log.Warn("영수증 금액이 승인된 한도를 초과했습니다", "task", localTaskID, "amount", rcpt.Payload.Amount, "maxSpend", maxSpend)
		return
	}
	if expectedHoldID := messageHoldID(at.Task.History[0]); expectedHoldID != "" && rcpt.Payload.HoldID != expectedHoldID {
		h.log.Warn("영수증 에스크로 홀드 ID가 요청 시 생성한 홀드와 다릅니다", "task", localTaskID, "want", expectedHoldID, "got", rcpt.Payload.HoldID)
		return
	}
	if err := rcpt.SignRequester(h.opts.Key); err != nil {
		h.log.Warn("요청자 영수증 공동 서명 실패", "task", localTaskID, "err", err)
		return
	}
	raw, merr := json.Marshal(rcpt)
	if merr != nil {
		h.log.Warn("크레딧 영수증 직렬화 실패", "task", localTaskID, "err", merr)
		return
	}
	if perr := h.opts.DB.PutReceipt(ctx, store.StoredReceipt{
		TaskID:    rcpt.Payload.TaskID,
		LocalTask: string(localTaskID),
		Amount:    rcpt.Payload.Amount,
		Data:      raw,
	}); perr != nil {
		h.log.Warn("크레딧 영수증 저장 실패", "task", localTaskID, "err", perr)
		return
	}
	_ = h.opts.DB.Record(ctx, string(localTaskID), store.LedgerOut, peer.HubID, peerRef, int(rcpt.Payload.Amount))

	lc, err := h.ledgerClient()
	if err != nil {
		return
	}
	receiptCopy := *rcpt
	h.settleWg.Add(1)
	go func() {
		defer h.settleWg.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := lc.Settle(sctx, receiptCopy); err != nil {
			h.log.Warn("크레딧 자동 정산 실패 (나중에 `axpace credits settle`로 재시도하세요)", "task", localTaskID, "err", err)
			return
		}
		_ = h.opts.DB.MarkReceiptSettled(sctx, receiptCopy.Payload.TaskID)
		h.log.Info("크레딧 자동 정산 완료", "task", localTaskID, "peer", peerRef, "amount", receiptCopy.Payload.Amount)
	}()
}

func (h *Hub) handleCreditBalance(w http.ResponseWriter, r *http.Request) {
	lc, err := h.ledgerClient()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	acc, err := lc.Balance(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

func (h *Hub) handleCreditHistory(w http.ResponseWriter, r *http.Request) {
	lc, err := h.ledgerClient()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	hist, err := lc.History(r.Context(), 50)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (h *Hub) handleCreditSettle(w http.ResponseWriter, r *http.Request) {
	lc, err := h.ledgerClient()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Task string `json:"task"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	var list []store.StoredReceipt
	if req.Task != "" {
		sr, ok, err := h.opts.DB.ReceiptByTask(r.Context(), req.Task)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Errorf("작업 %s의 영수증이 없습니다", req.Task))
			return
		}
		list = []store.StoredReceipt{sr}
	} else {
		list, err = h.opts.DB.UnsettledReceipts(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	resp := struct {
		Results []ledger.SettleResult `json:"results"`
		Errors  []string              `json:"errors,omitempty"`
	}{Results: []ledger.SettleResult{}}
	for _, sr := range list {
		var rcpt ledger.Receipt
		if err := json.Unmarshal(sr.Data, &rcpt); err != nil {
			resp.Errors = append(resp.Errors, fmt.Sprintf("%s: 영수증 파싱 실패 (%v)", sr.TaskID, err))
			continue
		}
		res, err := lc.Settle(r.Context(), rcpt)
		if err != nil {
			if req.Task != "" {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			resp.Errors = append(resp.Errors, fmt.Sprintf("%s: %v", sr.TaskID, err))
			continue
		}
		_ = h.opts.DB.MarkReceiptSettled(r.Context(), sr.TaskID)
		resp.Results = append(resp.Results, res)
	}
	writeJSON(w, http.StatusOK, resp)
}
