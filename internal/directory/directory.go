// Package directory is the central directory of Axpace hubs (design §7.5): like a phone book,
// it keeps which hub offers which agents, so people can find a fitting agent without exchanging
// links first. It only knows what hubs publish anyway (their signed public cards) and never sits
// between two hubs: requests still go straight from hub to hub, signed and confirmed as before.
//
// A hub registers by sending its public address with a hub-signed token. The directory then
// fetches that address itself and checks the signatures, so an entry always proves two things:
// the hub holds the key of its hub ID, and the address really serves that hub's cards.
package directory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

// API paths.
const (
	RegisterPath   = "/v1/hubs"
	SearchPath     = "/v1/search"
	RatingsPath    = "/v1/ratings"
	ReputationPath = "/v1/reputation"
)

// StaleAfter is how long an entry stays searchable without the hub registering again.
// Hubs register again every RegisterEvery.
const (
	StaleAfter    = 24 * time.Hour
	RegisterEvery = 6 * time.Hour
	MaxResults    = 30
)

// Entry is one hub in the directory.
type Entry struct {
	HubID    string            `json:"hubId"`
	Name     string            `json:"name,omitempty"`
	URL      string            `json:"url"`
	Agents   []json.RawMessage `json:"agents"`
	LastSeen time.Time         `json:"lastSeen"`
}

// Reputation aggregates good/bad ratings submitted by other hubs for one published agent.
type Reputation struct {
	Good int `json:"good"`
	Bad  int `json:"bad"`
}

// RatingSubmission is the body of POST /v1/ratings.
type RatingSubmission struct {
	TaskID    string `json:"taskId"`
	TargetHub string `json:"targetHub"`
	Agent     string `json:"agent"`
	Rating    string `json:"rating"` // good or bad
}

// Result is one agent found in the directory.
type Result struct {
	HubID      string          `json:"hubId"`
	HubName    string          `json:"hubName,omitempty"`
	HubURL     string          `json:"hubUrl"`
	Agent      string          `json:"agent"`
	Card       json.RawMessage `json:"card"`
	Reputation *Reputation     `json:"reputation,omitempty"`
}

// RegisterRequest is the body of POST /v1/hubs.
type RegisterRequest struct {
	URL string `json:"url"`
}

// Server is the directory service (`axpace directory serve`).
type Server struct {
	// URL is the directory's own public address; tokens must be made for it.
	URL string
	db  *sql.DB
	// HTTPClient fetches registering hubs.
	HTTPClient *http.Client
	// AllowHTTP accepts hub addresses without TLS (local testing only).
	AllowHTTP bool
	Now       func() time.Time
	Log       *slog.Logger

	mu   sync.Mutex
	seen map[string]time.Time // token IDs, against replay
}

// Open opens the directory database at path.
func Open(path, selfURL string) (*Server, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS hubs (
		hub_id    TEXT PRIMARY KEY,
		name      TEXT NOT NULL,
		url       TEXT NOT NULL,
		agents    BLOB NOT NULL,
		last_seen INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS ratings (
		task_id    TEXT NOT NULL,
		rater_hub  TEXT NOT NULL,
		target_hub TEXT NOT NULL,
		agent      TEXT NOT NULL,
		rating     TEXT NOT NULL,
		at         INTEGER NOT NULL,
		PRIMARY KEY (task_id, rater_hub)
	);
	CREATE INDEX IF NOT EXISTS ratings_target ON ratings(target_hub, agent);`); err != nil {
		db.Close()
		return nil, err
	}
	return &Server{URL: strings.TrimRight(selfURL, "/"), db: db, HTTPClient: &http.Client{Timeout: 15 * time.Second},
		Now: time.Now, Log: slog.Default(), seen: map[string]time.Time{}}, nil
}

// Close closes the database.
func (s *Server) Close() error { return s.db.Close() }

// Handler is the directory's HTTP API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+RegisterPath, s.handleRegister)
	mux.HandleFunc("DELETE "+RegisterPath+"/{hub}", s.handleUnregister)
	mux.HandleFunc("GET "+SearchPath, s.handleSearch)
	mux.HandleFunc("GET "+RegisterPath+"/{hub}", s.handleGet)
	mux.HandleFunc("POST "+RatingsPath, s.handleSubmitRating)
	mux.HandleFunc("GET "+ReputationPath, s.handleReputation)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"service": "axpace-directory", "search": SearchPath + "?q=..."})
	})
	return mux
}

// caller checks the hub token: it must be made for this directory and used once.
func (s *Server) caller(r *http.Request) (string, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", errors.New("허브 서명 토큰이 필요합니다")
	}
	now := s.Now()
	c, err := identity.VerifyToken(tok, func(aud string) bool { return strings.TrimRight(aud, "/") == s.URL }, now)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, t := range s.seen {
		if now.After(t) {
			delete(s.seen, k)
		}
	}
	key := c.Iss + "/" + c.Jti
	if _, dup := s.seen[key]; dup {
		return "", errors.New("이미 쓴 토큰입니다")
	}
	s.seen[key] = time.Unix(c.Exp, 0).Add(2 * time.Minute)
	return c.Iss, nil
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	hubID, err := s.caller(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	var req RegisterRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	u, err := url.Parse(strings.TrimRight(req.URL, "/"))
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && !(s.AllowHTTP && u.Scheme == "http")) {
		writeErr(w, http.StatusBadRequest, errors.New("공개 주소는 https://호스트 형태여야 합니다"))
		return
	}
	// Fetch the hub ourselves: the address must serve cards signed by the same key that signed the token.
	p, err := catalog.Fetch(r.Context(), s.HTTPClient, u.String())
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("허브를 확인할 수 없습니다: %w", err))
		return
	}
	if p.HubID != hubID {
		writeErr(w, http.StatusForbidden, fmt.Errorf("그 주소의 허브(%s)는 요청한 허브(%s)가 아닙니다", orNone(p.HubID), hubID))
		return
	}
	if len(p.Agents) == 0 {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM hubs WHERE hub_id = ?`, hubID)
		writeJSON(w, http.StatusOK, Entry{HubID: hubID, URL: p.URL, Agents: []json.RawMessage{}})
		return
	}
	e := Entry{HubID: hubID, Name: p.HubName, URL: p.URL, LastSeen: s.Now()}
	for _, a := range p.Agents {
		e.Agents = append(e.Agents, a.Card)
	}
	agents, _ := json.Marshal(e.Agents)
	// One address belongs to one hub: a new key at an old address replaces the old entry only
	// because the new hub proved it serves that address now.
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM hubs WHERE url = ? AND hub_id != ?`, e.URL, hubID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO hubs (hub_id, name, url, agents, last_seen) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(hub_id) DO UPDATE SET name = excluded.name, url = excluded.url, agents = excluded.agents, last_seen = excluded.last_seen`,
		hubID, e.Name, e.URL, agents, e.LastSeen.UnixNano()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Log.Info("허브 등록", "hub", hubID, "url", e.URL, "agents", len(e.Agents))
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) handleUnregister(w http.ResponseWriter, r *http.Request) {
	hubID, err := s.caller(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	if hubID != r.PathValue("hub") {
		writeErr(w, http.StatusForbidden, errors.New("다른 허브는 지울 수 없습니다"))
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM hubs WHERE hub_id = ?`, hubID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": hubID})
}

func (s *Server) entries(ctx context.Context, hubID string) ([]Entry, error) {
	q := `SELECT hub_id, name, url, agents, last_seen FROM hubs WHERE last_seen >= ?`
	args := []any{s.Now().Add(-StaleAfter).UnixNano()}
	if hubID != "" {
		q += ` AND hub_id = ?`
		args = append(args, hubID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY last_seen DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var agents []byte
		var seen int64
		if err := rows.Scan(&e.HubID, &e.Name, &e.URL, &agents, &seen); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(agents, &e.Agents)
		e.LastSeen = time.Unix(0, seen)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Search finds agents by what they do. Agents whose card mentions the query come first; there is
// no score, the asking agent and the user decide.
func (s *Server) Search(ctx context.Context, query, output string, limit int) ([]Result, error) {
	if limit <= 0 || limit > MaxResults {
		limit = MaxResults
	}
	all, err := s.entries(ctx, "")
	if err != nil {
		return nil, err
	}
	reps, _ := s.Reputations(ctx)
	var hits, rest []Result
	for _, e := range all {
		for _, raw := range e.Agents {
			var c a2a.AgentCard
			if json.Unmarshal(raw, &c) != nil {
				continue
			}
			if output != "" && !catalog.ProducesType(catalog.CardOutputs(&c), output) {
				continue
			}
			slug := catalog.Slug(c.Name)
			r := Result{HubID: e.HubID, HubName: e.Name, HubURL: e.URL, Agent: slug, Card: raw}
			if rep, ok := reps[e.HubID+"/"+slug]; ok && rep.Good+rep.Bad > 0 {
				cp := rep
				r.Reputation = &cp
			}
			if query != "" && catalog.Mentions(string(raw), query) {
				hits = append(hits, r)
			} else {
				rest = append(rest, r)
			}
		}
	}
	out := append(hits, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []Result{}
	}
	return out, nil
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := s.Search(r.Context(), q.Get("q"), q.Get("output"), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	e, err := s.entries(r.Context(), r.PathValue("hub"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if len(e) == 0 {
		writeErr(w, http.StatusNotFound, errors.New("등록되지 않은 허브입니다"))
		return
	}
	writeJSON(w, http.StatusOK, e[0])
}

// --- client, used by hubs ---

// Client talks to a directory for a hub.
type Client struct {
	URL  string
	Key  identityKey
	HTTP *http.Client
	Now  func() time.Time
}

type identityKey = identity.PrivateKey

// Register asks the directory to list the hub at publicURL (with whatever agents it publishes now).
func (c *Client) Register(ctx context.Context, publicURL string) (Entry, error) {
	var e Entry
	err := c.do(ctx, http.MethodPost, RegisterPath, RegisterRequest{URL: publicURL}, &e)
	return e, err
}

// Unregister removes the hub from the directory.
func (c *Client) Unregister(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, RegisterPath+"/"+identity.HubIDOf(c.Key), nil, nil)
}

// Reputations returns aggregated good/bad counts keyed by "<targetHub>/<agent>".
func (s *Server) Reputations(ctx context.Context) (map[string]Reputation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT target_hub, agent, rating, COUNT(*) FROM ratings GROUP BY target_hub, agent, rating`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Reputation{}
	for rows.Next() {
		var hubID, agent, rating string
		var n int
		if err := rows.Scan(&hubID, &agent, &rating, &n); err != nil {
			return nil, err
		}
		key := hubID + "/" + agent
		rep := out[key]
		if rating == "good" {
			rep.Good += n
		} else if rating == "bad" {
			rep.Bad += n
		}
		out[key] = rep
	}
	return out, rows.Err()
}

func (s *Server) handleSubmitRating(w http.ResponseWriter, r *http.Request) {
	rater, err := s.caller(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	var req RatingSubmission
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.TaskID == "" || !strings.HasPrefix(req.TargetHub, "hub:") || req.Agent == "" {
		writeErr(w, http.StatusBadRequest, errors.New("taskId, targetHub(hub:...), agent가 필요합니다"))
		return
	}
	if req.Rating != "good" && req.Rating != "bad" {
		writeErr(w, http.StatusBadRequest, errors.New("rating은 good 또는 bad여야 합니다"))
		return
	}
	if req.TargetHub == rater {
		writeErr(w, http.StatusForbidden, errors.New("자기 자신의 허브는 평가할 수 없습니다"))
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO ratings (task_id, rater_hub, target_hub, agent, rating, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id, rater_hub) DO UPDATE SET rating = excluded.rating, at = excluded.at`,
		req.TaskID, rater, req.TargetHub, catalog.Slug(req.Agent), req.Rating, s.Now().UnixNano()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

func (s *Server) handleReputation(w http.ResponseWriter, r *http.Request) {
	reps, err := s.Reputations(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, reps)
}

// SubmitRating reports a good/bad rating for a completed task to the directory.
func (c *Client) SubmitRating(ctx context.Context, sub RatingSubmission) error {
	return c.do(ctx, http.MethodPost, RatingsPath, sub, nil)
}

// Reputations fetches aggregated ratings keyed by "<targetHub>/<agent>".
func (c *Client) Reputations(ctx context.Context) (map[string]Reputation, error) {
	var out map[string]Reputation
	err := c.do(ctx, http.MethodGet, ReputationPath, nil, &out)
	return out, err
}

// Search asks the directory for agents.
func (c *Client) Search(ctx context.Context, query, output string) ([]Result, error) {
	q := url.Values{"q": {query}}
	if output != "" {
		q.Set("output", output)
	}
	var res []Result
	err := c.do(ctx, http.MethodGet, SearchPath+"?"+q.Encode(), nil, &res)
	return res, err
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	base := strings.TrimRight(c.URL, "/")
	var rd *strings.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = strings.NewReader(string(b))
	}
	var req *http.Request
	var err error
	if rd != nil {
		req, err = http.NewRequestWithContext(ctx, method, base+path, rd)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, base+path, nil)
	}
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		now := time.Now
		if c.Now != nil {
			now = c.Now
		}
		tok, err := identity.SignToken(c.Key, base, "", now())
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("디렉터리: %s", e.Error)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// AsPeer turns a search result into a catalog entry candidate (not saved).
func (r Result) AsPeer() store.Peer {
	return store.Peer{URL: r.HubURL, HubID: r.HubID, HubName: r.HubName}
}

// SortByName orders results for stable output (tests).
func SortByName(rs []Result) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].HubURL+rs[i].Agent < rs[j].HubURL+rs[j].Agent })
}

func orNone(s string) string {
	if s == "" {
		return "서명 없음"
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
