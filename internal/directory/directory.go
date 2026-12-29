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
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"golang.org/x/time/rate"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/metrics"
	"github.com/axpace/axpace/internal/store"
)

// DefaultURL is the official central directory URL. Override at build time with:
//
//	go build -ldflags "-X github.com/axpace/axpace/internal/directory.DefaultURL=https://..."
var DefaultURL = "https://directory.axpace.app"

// Version reported by /v1/stats.
const Version = "0.6.0"

// API paths.
const (
	RegisterPath   = "/v1/hubs"
	SearchPath     = "/v1/search"
	HealthPath     = "/healthz"
	StatsPath      = "/v1/stats"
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
	// ExtraAudiences lists additional public base URLs accepted as valid JWT `aud` values
	// (for example accepting https://directory.axpace.app when the unified platform serves on https://api.axpace.app).
	ExtraAudiences []string
	db             *sql.DB
	// HTTPClient fetches registering hubs.
	HTTPClient *http.Client
	// AllowHTTP accepts hub addresses without TLS and skips private-IP SSRF checks (local testing only).
	AllowHTTP bool
	// TrustProxy trusts forwarded client IP headers when the direct peer is loopback/private.
	TrustProxy bool
	// ClientIPHeader selects an explicit client IP header (e.g. "Fly-Client-IP") when TrustProxy or explicit header is set from a loopback/private peer.
	ClientIPHeader string
	// SearchRatePerMin and RegisterRatePerMin cap requests per client IP per minute (0 = default, <0 = unlimited).
	SearchRatePerMin   int
	RegisterRatePerMin int
	MetricsToken       string
	Metrics            *metrics.Registry
	StartedAt          time.Time
	Now                func() time.Time
	Log                *slog.Logger

	mRequests    *metrics.CounterVec
	mRateLimited *metrics.CounterVec

	seenMu sync.Mutex
	seen   map[string]time.Time // token IDs, against replay

	limiterMu        sync.Mutex
	limiters         map[string]*ipLimiter
	lastLimiterSweep time.Time
}

const (
	maxDirectoryLimiters = 10000
	limiterSweepInterval = time.Minute
	maxClientBody        = 5 << 20
)

type ipLimiter struct {
	lim      *rate.Limiter
	lastSeen time.Time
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
		PRIMARY KEY (target_hub, agent, rater_hub)
	);
	CREATE INDEX IF NOT EXISTS ratings_target ON ratings(target_hub, agent);`); err != nil {
		db.Close()
		return nil, err
	}
	s := &Server{
		URL:        strings.TrimRight(selfURL, "/"),
		db:         db,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
		StartedAt:  time.Now(),
		Now:        time.Now,
		Log:        slog.Default(),
		seen:       map[string]time.Time{},
		limiters:   map[string]*ipLimiter{},
		Metrics:    metrics.NewRegistry(),
	}
	s.initMetrics()
	return s, nil
}

func (s *Server) initMetrics() {
	if s.Metrics == nil {
		s.Metrics = metrics.NewRegistry()
	}
	s.mRequests = s.Metrics.NewCounterVec("axpace_directory_requests_total", "Total HTTP requests served by the directory.", "endpoint", "status")
	s.mRateLimited = s.Metrics.NewCounterVec("axpace_directory_rate_limited_total", "Total requests rejected by directory rate limiters.", "bucket")
	s.Metrics.NewFuncGauge("axpace_directory_hubs_active", "Number of active registered hubs.", func() float64 {
		st, err := s.Stats(context.Background())
		if err != nil {
			return 0
		}
		return float64(st.Hubs)
	})
	s.Metrics.NewFuncGauge("axpace_directory_agents_active", "Number of active registered agents.", func() float64 {
		st, err := s.Stats(context.Background())
		if err != nil {
			return 0
		}
		return float64(st.Agents)
	})
	metrics.RegisterRuntime(s.Metrics, "directory", s.StartedAt)
}

func (s *Server) observeRequest(endpoint string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)
		if s.mRequests != nil {
			s.mRequests.With(endpoint, strconv.Itoa(rec.status)).Inc()
		}
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Close closes the database.
func (s *Server) Close() error { return s.db.Close() }

// Handler is the directory's HTTP API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, s.observeRequest("health", s.handleHealth))
	mux.HandleFunc("GET "+StatsPath, s.observeRequest("stats", s.withRateLimit("search", s.searchRPM(), s.handleStats)))
	mux.HandleFunc("POST "+RegisterPath, s.observeRequest("register", s.withRateLimit("register", s.registerRPM(), s.handleRegister)))
	mux.HandleFunc("DELETE "+RegisterPath+"/{hub}", s.observeRequest("unregister", s.withRateLimit("register", s.registerRPM(), s.handleUnregister)))
	mux.HandleFunc("GET "+SearchPath, s.observeRequest("search", s.withRateLimit("search", s.searchRPM(), s.handleSearch)))
	mux.HandleFunc("GET "+RegisterPath+"/{hub}", s.observeRequest("get_hub", s.withRateLimit("search", s.searchRPM(), s.handleGet)))
	mux.HandleFunc("POST "+RatingsPath, s.observeRequest("rate", s.withRateLimit("register", s.registerRPM(), s.handleSubmitRating)))
	mux.HandleFunc("GET "+ReputationPath, s.observeRequest("reputation", s.withRateLimit("search", s.searchRPM(), s.handleReputation)))
	if s.Metrics != nil {
		mux.Handle("GET /metrics", metrics.ProtectHandler(s.Metrics.Handler(), s.MetricsToken))
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"service": "axpace-directory",
			"version": Version,
			"search":  SearchPath + "?q=...",
			"stats":   StatsPath,
			"health":  HealthPath,
		})
	})
	return withReadCORS(mux)
}

func (s *Server) audienceAllowed(aud string) bool {
	want := strings.TrimRight(strings.TrimSpace(aud), "/")
	if want == "" {
		return false
	}
	if want == strings.TrimRight(strings.TrimSpace(s.URL), "/") {
		return true
	}
	for _, extra := range s.ExtraAudiences {
		if e := strings.TrimRight(strings.TrimSpace(extra), "/"); e != "" && want == e {
			return true
		}
	}
	return false
}

// caller checks the hub token: it must be made for this directory and used once.
func (s *Server) caller(r *http.Request) (string, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", errors.New("허브 서명 토큰이 필요합니다")
	}
	now := s.Now()
	c, err := identity.VerifyToken(tok, s.audienceAllowed, now)
	if err != nil {
		return "", err
	}
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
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
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(req.URL), "/"))
	relayHubID, isRelay := relayHubIDFromPath(u)
	validPath := u != nil && (u.Path == "" || u.Path == "/" || isRelay)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!validPath || (u.Scheme != "https" && !(s.AllowHTTP && u.Scheme == "http")) {
		writeErr(w, http.StatusBadRequest, errors.New("공개 주소는 https://호스트 또는 https://중계서버/h/<허브ID> 형태여야 합니다"))
		return
	}
	if isRelay && relayHubID != hubID {
		writeErr(w, http.StatusForbidden, fmt.Errorf("중계 경로의 허브(%s)는 요청한 허브(%s)와 다릅니다", relayHubID, hubID))
		return
	}
	if !s.AllowHTTP {
		if err := CheckPublicHost(r.Context(), u.Hostname()); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	// Fetch the hub ourselves: the address must serve cards signed by the same key that signed the token.
	p, err := catalog.Fetch(r.Context(), s.safeHTTPClient(), u.String())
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

// Stats summarizes active hubs and published agents in the directory.
type Stats struct {
	Service              string `json:"service"`
	Version              string `json:"version"`
	URL                  string `json:"url"`
	Hubs                 int    `json:"hubs"`
	Agents               int    `json:"agents"`
	StaleAfterSeconds    int64  `json:"staleAfterSeconds"`
	RegisterEverySeconds int64  `json:"registerEverySeconds"`
	UptimeSeconds        int64  `json:"uptimeSeconds"`
}

// Stats returns counts of currently active (non-stale) hubs and published agents.
func (s *Server) Stats(ctx context.Context) (Stats, error) {
	cutoff := s.Now().Add(-StaleAfter).UnixNano()
	var hubs, agents int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(json_array_length(agents)), 0) FROM hubs WHERE last_seen >= ?`,
		cutoff,
	).Scan(&hubs, &agents); err != nil {
		return Stats{}, err
	}
	uptime := int64(0)
	if !s.StartedAt.IsZero() {
		uptime = max(int64(s.Now().Sub(s.StartedAt).Seconds()), 0)
	}
	return Stats{
		Service:              "axpace-directory",
		Version:              Version,
		URL:                  s.URL,
		Hubs:                 hubs,
		Agents:               agents,
		StaleAfterSeconds:    int64(StaleAfter.Seconds()),
		RegisterEverySeconds: int64(RegisterEvery.Seconds()),
		UptimeSeconds:        uptime,
	}, nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.db.PingContext(r.Context()); err != nil {
		if s.Log != nil {
			s.Log.Error("헬스체크 DB 핑 실패", "err", err)
		}
		writeErr(w, http.StatusServiceUnavailable, errors.New("service unavailable"))
		return
	}
	st, err := s.Stats(r.Context())
	if err != nil {
		if s.Log != nil {
			s.Log.Error("헬스체크 통계 조회 실패", "err", err)
		}
		writeErr(w, http.StatusServiceUnavailable, errors.New("service unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"service":       st.Service,
		"hubs":          st.Hubs,
		"agents":        st.Agents,
		"uptimeSeconds": st.UptimeSeconds,
	})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.Stats(r.Context())
	if err != nil {
		if s.Log != nil {
			s.Log.Error("디렉터리 통계 조회 실패", "err", err)
		}
		writeErr(w, http.StatusInternalServerError, errors.New("internal error"))
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// Prune deletes hub entries that have not re-registered within maxAge.
func (s *Server) Prune(ctx context.Context, maxAge time.Duration) (int64, error) {
	cutoff := s.Now().Add(-maxAge).UnixNano()
	res, err := s.db.ExecContext(ctx, `DELETE FROM hubs WHERE last_seen < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneLoop periodically removes long-expired hubs (older than 7 * StaleAfter) until ctx ends.
func (s *Server) PruneLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := s.Prune(ctx, 7*StaleAfter)
			if err != nil {
				if !errors.Is(err, context.Canceled) && s.Log != nil {
					s.Log.Error("오래된 허브 정리 실패", "err", err)
				}
				continue
			}
			if n > 0 && s.Log != nil {
				s.Log.Info("오래된 허브 항목을 정리했습니다", "removed", n)
			}
		}
	}
}

func (s *Server) searchRPM() int {
	if s.SearchRatePerMin == 0 {
		return 120
	}
	return s.SearchRatePerMin
}

func (s *Server) registerRPM() int {
	if s.RegisterRatePerMin == 0 {
		return 30
	}
	return s.RegisterRatePerMin
}

func (s *Server) withRateLimit(bucket string, rpm int, next http.HandlerFunc) http.HandlerFunc {
	if rpm < 0 {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ip := s.clientIP(r)
		now := s.Now()
		key := bucket + ":" + ip
		s.limiterMu.Lock()
		if len(s.limiters) >= maxDirectoryLimiters || (len(s.limiters) > 1000 && now.Sub(s.lastLimiterSweep) >= limiterSweepInterval) {
			for k, v := range s.limiters {
				if now.Sub(v.lastSeen) > 10*time.Minute {
					delete(s.limiters, k)
				}
			}
			s.lastLimiterSweep = now
		}
		entry := s.limiters[key]
		if entry == nil {
			if len(s.limiters) >= maxDirectoryLimiters {
				s.limiterMu.Unlock()
				w.Header().Set("Retry-After", "60")
				writeErr(w, http.StatusTooManyRequests, errors.New("요청이 너무 많습니다. 잠시 후 다시 시도하세요"))
				return
			}
			burst := max(rpm/4, 1)
			entry = &ipLimiter{lim: rate.NewLimiter(rate.Every(time.Minute/time.Duration(rpm)), burst)}
			s.limiters[key] = entry
		}
		entry.lastSeen = now
		allowed := entry.lim.AllowN(now, 1)
		s.limiterMu.Unlock()
		if !allowed {
			if s.mRateLimited != nil {
				s.mRateLimited.With(bucket).Inc()
			}
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, errors.New("요청이 너무 많습니다. 잠시 후 다시 시도하세요"))
			return
		}
		next(w, r)
	}
}

func (s *Server) clientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = host
	}
	remoteAddr, err := netip.ParseAddr(strings.TrimSpace(remoteHost))
	if err != nil {
		return "invalid"
	}
	remoteAddr = remoteAddr.Unmap()
	// Only trust forwarded headers when the direct connection came from a local/private reverse proxy.
	isTrustedPeer := !isPublicAddr(remoteAddr) && !remoteAddr.IsUnspecified()
	if isTrustedPeer && (s.TrustProxy || s.ClientIPHeader != "") {
		if hdr := strings.TrimSpace(s.ClientIPHeader); hdr != "" {
			if addr, ok := parseForwardedIP(r.Header.Get(hdr)); ok {
				return addr.String()
			}
		} else {
			if addr, ok := parseForwardedIP(r.Header.Get("X-Forwarded-For")); ok {
				return addr.String()
			}
			if addr, ok := parseForwardedIP(r.Header.Get("X-Real-IP")); ok {
				return addr.String()
			}
		}
	}
	return remoteAddr.String()
}

func parseForwardedIP(header string) (netip.Addr, bool) {
	if header == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(header, ",")
	// Walk right-to-left: proxies append the true client/hop IP on the right, so pick the
	// rightmost valid public IP (or rightmost valid IP if all are private).
	var fallback netip.Addr
	for i := len(parts) - 1; i >= 0; i-- {
		cand := strings.TrimSpace(parts[i])
		if cand == "" {
			continue
		}
		addr, err := netip.ParseAddr(cand)
		if err != nil || addr.Zone() != "" {
			continue
		}
		addr = addr.Unmap()
		if !fallback.IsValid() {
			fallback = addr
		}
		if isPublicAddr(addr) {
			return addr, true
		}
	}
	if fallback.IsValid() {
		return fallback, true
	}
	return netip.Addr{}, false
}

func withReadCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

var reservedSSRFPrefixes = mustParsePrefixes(
	"0.0.0.0/8",     // "This" network (Linux routes 0.0.0.x locally)
	"100.64.0.0/10", // CGNAT / Tailscale / Alibaba Cloud metadata (100.100.100.200)
	"192.0.0.0/24",  // IETF protocol assignments
	"198.18.0.0/15", // Benchmarking
	"240.0.0.0/4",   // Reserved for future use
	"64:ff9b::/96",  // NAT64
	"100::/64",      // Discard-Only
	"2001:db8::/32", // Documentation
	"2002::/16",     // 6to4
	"fec0::/10",     // Deprecated site-local
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, s := range cidrs {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func isPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, p := range reservedSSRFPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// CheckPublicHost validates that host does not resolve to loopback, private, link-local, or reserved IPs.
func CheckPublicHost(ctx context.Context, host string) error {
	low := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if low == "" {
		return errors.New("호스트 이름이 비어 있습니다")
	}
	if low == "localhost" || strings.HasSuffix(low, ".localhost") {
		return errors.New("로컬 호스트는 공개 디렉터리에 등록할 수 없습니다")
	}
	if addr, err := netip.ParseAddr(low); err == nil {
		if !isPublicAddr(addr) {
			return errors.New("사설/로컬 IP는 공개 디렉터리에 등록할 수 없습니다")
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, low)
	if err != nil || len(ips) == 0 {
		return errors.New("호스트 주소를 확인할 수 없습니다")
	}
	for _, ipAddr := range ips {
		if ipAddr.Zone != "" {
			return errors.New("링크 로컬 주소는 공개 디렉터리에 등록할 수 없습니다")
		}
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok || !isPublicAddr(addr) {
			return errors.New("사설/로컬 IP로 해석되는 호스트는 공개 디렉터리에 등록할 수 없습니다")
		}
	}
	return nil
}

func (s *Server) safeHTTPClient() *http.Client {
	return SafeHTTPClient(s.HTTPClient, s.AllowHTTP)
}

// SafeHTTPClient returns a cloned HTTP client that blocks redirects and rejects non-public IPs
// at dial time when allowHTTP is false.
func SafeHTTPClient(base *http.Client, allowHTTP bool) *http.Client {
	if base == nil {
		base = &http.Client{Timeout: 15 * time.Second}
	}
	if allowHTTP {
		return base
	}
	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("디렉터리는 리다이렉트를 따라가지 않습니다")
	}
	var tr *http.Transport
	switch t := base.Transport.(type) {
	case nil:
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			tr = dt.Clone()
		} else {
			tr = &http.Transport{}
		}
	case *http.Transport:
		tr = t.Clone()
	default:
		// Keep custom RoundTripper (e.g., unit-test stubs) while still enforcing CheckRedirect.
		return &cp
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, errors.New("잘못된 대상 주소입니다")
		}
		if err := CheckPublicHost(ctx, host); err != nil {
			return nil, err
		}
		var targetIP netip.Addr
		if literal, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimSpace(host), ".")); err == nil {
			targetIP = literal.Unmap()
		} else {
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("호스트 주소를 확인할 수 없습니다")
			}
			for _, ipAddr := range ips {
				if ipAddr.Zone != "" {
					return nil, errors.New("링크 로컬 주소는 허용되지 않습니다")
				}
				a, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok || !isPublicAddr(a) {
					return nil, errors.New("사설/로컬 IP로 해석되는 호스트는 허용되지 않습니다")
				}
				if !targetIP.IsValid() {
					targetIP = a.Unmap()
				}
			}
		}
		if !isPublicAddr(targetIP) {
			return nil, errors.New("사설/로컬 IP는 허용되지 않습니다")
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(targetIP.String(), port))
	}
	cp.Transport = tr
	return &cp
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
// When hubs is non-empty, only ratings for those target hub IDs are returned.
func (s *Server) Reputations(ctx context.Context, hubs ...string) (map[string]Reputation, error) {
	q := `SELECT target_hub, agent, rating, COUNT(*) FROM ratings`
	var args []any
	if len(hubs) > 0 {
		placeholders := make([]string, 0, len(hubs))
		seen := map[string]bool{}
		for _, h := range hubs {
			if h == "" || seen[h] {
				continue
			}
			seen[h] = true
			placeholders = append(placeholders, "?")
			args = append(args, h)
		}
		if len(placeholders) > 0 {
			q += ` WHERE target_hub IN (` + strings.Join(placeholders, ",") + `)`
		}
	}
	q += ` GROUP BY target_hub, agent, rating`
	rows, err := s.db.QueryContext(ctx, q, args...)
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

func (s *Server) hasRegisteredAgent(ctx context.Context, targetHub, agentSlug string) (bool, error) {
	rows, err := s.entries(ctx, targetHub)
	if err != nil {
		return false, err
	}
	for _, e := range rows {
		for _, raw := range e.Agents {
			var c a2a.AgentCard
			if json.Unmarshal(raw, &c) == nil && catalog.Slug(c.Name) == agentSlug {
				return true, nil
			}
		}
	}
	return false, nil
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
	if req.TaskID == "" || !identity.ValidHubID(req.TargetHub) || req.Agent == "" {
		writeErr(w, http.StatusBadRequest, errors.New("taskId, 유효한 targetHub(hub:...), agent가 필요합니다"))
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
	slug := catalog.Slug(req.Agent)
	exists, err := s.hasRegisteredAgent(r.Context(), req.TargetHub, slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !exists {
		writeErr(w, http.StatusNotFound, errors.New("디렉터리에 등록되지 않은 허브 또는 에이전트입니다"))
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO ratings (task_id, rater_hub, target_hub, agent, rating, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(target_hub, agent, rater_hub) DO UPDATE SET task_id = excluded.task_id, rating = excluded.rating, at = excluded.at`,
		req.TaskID, rater, req.TargetHub, slug, req.Rating, s.Now().UnixNano()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

func (s *Server) handleReputation(w http.ResponseWriter, r *http.Request) {
	hubs := r.URL.Query()["hub"]
	reps, err := s.Reputations(r.Context(), hubs...)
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
func (c *Client) Reputations(ctx context.Context, hubs ...string) (map[string]Reputation, error) {
	p := ReputationPath
	if len(hubs) > 0 {
		q := url.Values{}
		for _, h := range hubs {
			if h != "" {
				q.Add("hub", h)
			}
		}
		if enc := q.Encode(); enc != "" {
			p += "?" + enc
		}
	}
	var out map[string]Reputation
	err := c.do(ctx, http.MethodGet, p, nil, &out)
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
		_ = json.NewDecoder(io.LimitReader(resp.Body, maxClientBody)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("디렉터리: %s", e.Error)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxClientBody)).Decode(out)
}

// AsPeer turns a search result into a catalog entry candidate (not saved).
func (r Result) AsPeer() store.Peer {
	return store.Peer{URL: r.HubURL, HubID: r.HubID, HubName: r.HubName}
}

func relayHubIDFromPath(u *url.URL) (string, bool) {
	if u == nil {
		return "", false
	}
	rest, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/h/")
	if !ok || !identity.ValidHubID(rest) {
		return "", false
	}
	return rest, true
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
