package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/executor"
)

// maxWaitSeconds caps one long-poll HTTP request to GET /axpace/api/work so it always finishes
// inside the admin client's 1-minute timeout. Watchers loop if no item arrives in time.
const maxWaitSeconds = 55

func (h *Hub) mailboxRoutes() {
	m := h.mux
	m.HandleFunc("GET /axpace/api/work", h.handleWorkList)
	m.HandleFunc("GET /axpace/api/work/{task}", h.handleWorkGet)
	m.HandleFunc("POST /axpace/api/work/{task}/claim", h.handleWorkClaim)
	m.HandleFunc("POST /axpace/api/work/{task}/done", h.handleWorkDone)
	m.HandleFunc("POST /axpace/api/work/{task}/ask", h.handleWorkAsk)
	m.HandleFunc("POST /axpace/api/work/{task}/fail", h.handleWorkFail)
}

func (h *Hub) handleWorkGet(w http.ResponseWriter, r *http.Request) {
	taskID := a2a.TaskID(r.PathValue("task"))
	mb, err := h.mailboxForTask(taskID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	item, err := mb.Get(taskID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Hub) mailboxForSpace(name string) (*executor.Mailbox, error) {
	s, ok := h.space(name)
	if !ok {
		return nil, fmt.Errorf("없는 스페이스입니다: %s", name)
	}
	if s.mailbox == nil {
		return nil, fmt.Errorf("%s는 메일함 기반 스페이스(mailbox, remote-bridge, human)가 아닙니다", name)
	}
	return s.mailbox, nil
}

func (h *Hub) mailboxForTask(taskID a2a.TaskID) (*executor.Mailbox, error) {
	h.smu.RLock()
	defer h.smu.RUnlock()
	for _, s := range h.spaces {
		if s.mailbox != nil && s.mailbox.Has(taskID) {
			return s.mailbox, nil
		}
	}
	return nil, executor.ErrWorkNotFound
}

func (h *Hub) handleWorkList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	spaceName := q.Get("space")
	if spaceName == "" {
		spaceName = q.Get("agent")
	}
	status := q.Get("status")
	waitSec, _ := strconv.Atoi(q.Get("wait"))
	if waitSec < 0 {
		waitSec = 0
	}
	if waitSec > maxWaitSeconds {
		waitSec = maxWaitSeconds
	}

	if spaceName != "" {
		mb, err := h.mailboxForSpace(spaceName)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		var items []executor.WorkItem
		if waitSec > 0 && (status == "" || status == executor.WorkPending) {
			items = mb.Wait(r.Context(), time.Duration(waitSec)*time.Second)
		} else {
			items = mb.List(status)
		}
		if items == nil {
			items = []executor.WorkItem{}
		}
		writeJSON(w, http.StatusOK, items)
		return
	}

	h.smu.RLock()
	var mbs []*executor.Mailbox
	for _, s := range h.spaces {
		if s.mailbox != nil {
			mbs = append(mbs, s.mailbox)
		}
	}
	h.smu.RUnlock()

	items := []executor.WorkItem{}
	for _, mb := range mbs {
		items = append(items, mb.List(status)...)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		}
		return items[i].TaskID < items[j].TaskID
	})
	writeJSON(w, http.StatusOK, items)
}

func (h *Hub) handleWorkClaim(w http.ResponseWriter, r *http.Request) {
	taskID := a2a.TaskID(r.PathValue("task"))
	mb, err := h.mailboxForTask(taskID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	item, err := mb.Claim(r.Context(), taskID)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, executor.ErrWorkNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	h.waitTaskState(r.Context(), taskID, a2a.TaskStateWorking)
	h.emitEvent("work.updated", map[string]any{"taskId": string(taskID), "state": "working"})
	writeJSON(w, http.StatusOK, item)
}

// WorkDoneRequest is the body of POST /axpace/api/work/{task}/done.
type WorkDoneRequest struct {
	Text  string   `json:"text"`
	Files []string `json:"files,omitempty"`
}

// workAction decodes the request body into req, applies the mailbox action, waits for the new
// task state to be persisted and replies with it.
func workAction[T any](h *Hub, w http.ResponseWriter, r *http.Request, state a2a.TaskState, stateName string, apply func(context.Context, *executor.Mailbox, a2a.TaskID, T) error) {
	taskID := a2a.TaskID(r.PathValue("task"))
	var req T
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	mb, err := h.mailboxForTask(taskID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err := apply(r.Context(), mb, taskID, req); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, executor.ErrWorkNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	h.waitTaskState(r.Context(), taskID, state)
	h.emitEvent("work.updated", map[string]any{"taskId": string(taskID), "state": stateName})
	writeJSON(w, http.StatusOK, map[string]string{"task": string(taskID), "state": stateName})
}

func (h *Hub) handleWorkDone(w http.ResponseWriter, r *http.Request) {
	workAction(h, w, r, a2a.TaskStateCompleted, "completed", func(ctx context.Context, mb *executor.Mailbox, id a2a.TaskID, req WorkDoneRequest) error {
		return mb.Complete(ctx, id, req.Text, req.Files)
	})
}

func (h *Hub) handleWorkAsk(w http.ResponseWriter, r *http.Request) {
	workAction(h, w, r, a2a.TaskStateInputRequired, "input-required", func(ctx context.Context, mb *executor.Mailbox, id a2a.TaskID, req struct {
		Question string `json:"question"`
	}) error {
		return mb.Ask(ctx, id, req.Question)
	})
}

func (h *Hub) handleWorkFail(w http.ResponseWriter, r *http.Request) {
	workAction(h, w, r, a2a.TaskStateFailed, "failed", func(ctx context.Context, mb *executor.Mailbox, id a2a.TaskID, req struct {
		Error string `json:"error"`
	}) error {
		return mb.Fail(ctx, id, req.Error)
	})
}

// waitTaskState waits briefly for a2asrv's event consumer to persist the new state in SQLite,
// so an immediate `axpace task get` or `axpace inbox` right after `work done/ask/fail/claim` sees it.
func (h *Hub) waitTaskState(ctx context.Context, taskID a2a.TaskID, want a2a.TaskState) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if at, err := h.opts.DB.Get(ctx, taskID); err == nil {
			st := at.Task.Status.State
			if st == want || (want != a2a.TaskStateWorking && st.Terminal()) {
				return
			}
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
}
