package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

type hubEvent struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

type eventBroker struct {
	mu   sync.Mutex
	subs map[chan hubEvent]struct{}
}

func newEventBroker() *eventBroker {
	return &eventBroker{subs: map[chan hubEvent]struct{}{}}
}

func (b *eventBroker) subscribe() (chan hubEvent, func()) {
	ch := make(chan hubEvent, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

func (b *eventBroker) publish(eventType string, data any) {
	if b == nil {
		return
	}
	ev := hubEvent{Type: eventType, Data: data}
	b.mu.Lock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.Unlock()
}

func (h *Hub) emitEvent(eventType string, data any) {
	if h != nil && h.events != nil {
		h.events.publish(eventType, data)
	}
}

func (h *Hub) eventRoutes() {
	m := h.mux
	m.HandleFunc("GET /axpace/api/events", h.handleEvents)
	m.HandleFunc("GET /axpace/api/tasks/{id}/artifacts", h.handleTaskArtifacts)
	m.HandleFunc("GET /axpace/api/tasks/{id}/artifacts/{artifactId}/{partIndex}", h.handleDownloadArtifact)
}

func (h *Hub) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := h.events.subscribe()
	defer unsub()

	ready, _ := json.Marshal(map[string]string{"hubId": h.opts.HubID})
	fmt.Fprintf(w, "event: ready\ndata: %s\n\n", ready)
	flusher.Flush()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			raw, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, raw)
			flusher.Flush()
		}
	}
}

// ArtifactPartSummary describes one part of a task artifact.
type ArtifactPartSummary struct {
	Index       int    `json:"index"`
	Kind        string `json:"kind"`
	Filename    string `json:"filename,omitempty"`
	MediaType   string `json:"mediaType,omitempty"`
	Size        int    `json:"size,omitempty"`
	TextPreview string `json:"textPreview,omitempty"`
	URL         string `json:"url,omitempty"`
}

// TaskArtifactSummary describes one artifact attached to a task.
type TaskArtifactSummary struct {
	ID    string                `json:"id"`
	Name  string                `json:"name,omitempty"`
	Parts []ArtifactPartSummary `json:"parts"`
}

func (h *Hub) handleTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	at, err := h.opts.DB.Get(r.Context(), a2a.TaskID(r.PathValue("id")))
	if errors.Is(err, a2a.ErrTaskNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]TaskArtifactSummary, 0, len(at.Task.Artifacts))
	for _, art := range at.Task.Artifacts {
		if art == nil {
			continue
		}
		summary := TaskArtifactSummary{
			ID:    string(art.ID),
			Name:  art.Name,
			Parts: make([]ArtifactPartSummary, 0, len(art.Parts)),
		}
		for i, p := range art.Parts {
			if p == nil {
				continue
			}
			ps := ArtifactPartSummary{
				Index:     i,
				Filename:  p.Filename,
				MediaType: p.MediaType,
			}
			switch c := p.Content.(type) {
			case a2a.Text:
				ps.Kind = "text"
				ps.Size = len(c)
				runes := []rune(string(c))
				if len(runes) > 300 {
					ps.TextPreview = string(runes[:300]) + "..."
				} else {
					ps.TextPreview = string(c)
				}
			case a2a.Raw:
				ps.Kind = "raw"
				ps.Size = len(c)
			case a2a.URL:
				ps.Kind = "url"
				ps.URL = string(c)
			case a2a.Data:
				ps.Kind = "data"
				if b, merr := json.Marshal(c); merr == nil {
					ps.Size = len(b)
				}
			default:
				ps.Kind = "unknown"
			}
			summary.Parts = append(summary.Parts, ps)
		}
		out = append(out, summary)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleDownloadArtifact(w http.ResponseWriter, r *http.Request) {
	at, err := h.opts.DB.Get(r.Context(), a2a.TaskID(r.PathValue("id")))
	if errors.Is(err, a2a.ErrTaskNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	artID := r.PathValue("artifactId")
	partIdx, err := strconv.Atoi(r.PathValue("partIndex"))
	if err != nil || partIdx < 0 {
		writeErr(w, http.StatusBadRequest, errors.New("잘못된 파트 인덱스입니다"))
		return
	}
	for _, art := range at.Task.Artifacts {
		if art == nil || string(art.ID) != artID {
			continue
		}
		if partIdx >= len(art.Parts) || art.Parts[partIdx] == nil {
			writeErr(w, http.StatusNotFound, errors.New("아티팩트 파트를 찾을 수 없습니다"))
			return
		}
		p := art.Parts[partIdx]
		name := sanitizeDownloadFilename(p.Filename, art.Name, partIdx)
		mediaType := p.MediaType
		var payload []byte
		switch c := p.Content.(type) {
		case a2a.Raw:
			payload = []byte(c)
			if mediaType == "" {
				mediaType = "application/octet-stream"
			}
		case a2a.Text:
			payload = []byte(c)
			if mediaType == "" {
				mediaType = "text/plain; charset=utf-8"
			}
		case a2a.Data:
			payload, _ = json.MarshalIndent(c, "", "  ")
			if mediaType == "" {
				mediaType = "application/json"
			}
		case a2a.URL:
			payload = []byte(c)
			mediaType = "text/plain; charset=utf-8"
		default:
			writeErr(w, http.StatusUnsupportedMediaType, errors.New("지원하지 않는 아티팩트 형식입니다"))
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
		return
	}
	writeErr(w, http.StatusNotFound, errors.New("아티팩트를 찾을 수 없습니다"))
}

func sanitizeDownloadFilename(filename, artName string, idx int) string {
	cand := strings.TrimSpace(filename)
	if cand == "" {
		cand = strings.TrimSpace(artName)
	}
	cand = filepath.Base(cand)
	cand = strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '/' || r == '\r' || r == '\n' || r < 32 {
			return '_'
		}
		return r
	}, cand)
	if cand == "" || cand == "." || cand == ".." {
		return fmt.Sprintf("artifact-%d.bin", idx)
	}
	return cand
}
