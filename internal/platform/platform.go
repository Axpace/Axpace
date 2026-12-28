// Package platform provides the unified Axpace backend server combining the central Directory,
// Relay (public & owner-control tunnels), Credits Ledger, OAuth/device pairing, and the Web Outsourcing Gateway.
package platform

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/metrics"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

const platformSchema = `
CREATE TABLE IF NOT EXISTS users (
	id               TEXT PRIMARY KEY,
	provider         TEXT NOT NULL,
	provider_id      TEXT NOT NULL,
	email            TEXT NOT NULL DEFAULT '',
	name             TEXT NOT NULL DEFAULT '',
	avatar_url       TEXT NOT NULL DEFAULT '',
	buyer_hub_id     TEXT NOT NULL,
	buyer_key_hex    TEXT NOT NULL,
	initial_grant_at INTEGER NOT NULL DEFAULT 0,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	UNIQUE(provider, provider_id)
);
CREATE TABLE IF NOT EXISTS initial_grant_claims (
	claim_key  TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL,
	amount     INTEGER NOT NULL,
	granted_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token      TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user_id);
CREATE TABLE IF NOT EXISTS device_codes (
	device_code TEXT PRIMARY KEY,
	user_code   TEXT NOT NULL UNIQUE,
	hub_id      TEXT NOT NULL,
	hub_name    TEXT NOT NULL DEFAULT '',
	challenge   TEXT NOT NULL,
	user_id     TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL,
	expires_at  INTEGER NOT NULL,
	created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS user_hubs (
	user_id   TEXT NOT NULL,
	hub_id    TEXT NOT NULL,
	name      TEXT NOT NULL DEFAULT '',
	paired_at INTEGER NOT NULL,
	PRIMARY KEY (user_id, hub_id)
);
CREATE INDEX IF NOT EXISTS user_hubs_hub ON user_hubs(hub_id);
CREATE TABLE IF NOT EXISTS orders (
	id              TEXT PRIMARY KEY,
	user_id         TEXT NOT NULL,
	buyer_hub_id    TEXT NOT NULL,
	target_hub_id   TEXT NOT NULL DEFAULT '',
	target_hub_url  TEXT NOT NULL,
	agent           TEXT NOT NULL,
	endpoint_url    TEXT NOT NULL,
	remote_task_id  TEXT NOT NULL DEFAULT '',
	remote_ctx_id   TEXT NOT NULL DEFAULT '',
	prompt          TEXT NOT NULL,
	price           INTEGER NOT NULL DEFAULT 0,
	hold_id         TEXT NOT NULL DEFAULT '',
	state           TEXT NOT NULL,
	result_text     TEXT NOT NULL DEFAULT '',
	artifacts_json  TEXT NOT NULL DEFAULT '[]',
	error_text      TEXT NOT NULL DEFAULT '',
	rating          TEXT NOT NULL DEFAULT '',
	settled         INTEGER NOT NULL DEFAULT 0,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS orders_user ON orders(user_id, created_at DESC);
`

// Config configures the unified Axpace platform server.
type Config struct {
	URL            string
	WebURL         string
	DataDir        string
	AllowedOrigins []string
	InitialGrant   int64
	AdminToken     string
	MetricsToken   string
	AllowHTTP      bool
	AllowDevAuth   bool
	DemoHub        bool
	TrustProxy              bool
	ClientIPHeader          string
	ExtraDirectoryAudiences []string
	AuthRatePerMin          int
	OrderRatePerMin         int
	APIRatePerMin           int

	GitHubClientID     string
	GitHubClientSecret string
	GoogleClientID     string
	GoogleClientSecret string

	HTTPClient *http.Client
	Now        func() time.Time
	Log        *slog.Logger
}

// Server runs the unified Axpace Directory + Relay + Ledger + Auth + Web Gateway.
type Server struct {
	cfg        Config
	db         *sql.DB
	Directory  *directory.Server
	Relay      *relay.Server
	Ledger     *ledger.Server
	Metrics    *metrics.Registry
	HTTPClient *http.Client
	Log        *slog.Logger
	Now        func() time.Time
	StartedAt  time.Time

	mOrders      *metrics.CounterVec
	mRateLimited *metrics.CounterVec

	limiterMu        sync.Mutex
	limiters         map[string]*ipLimiter
	lastLimiterSweep time.Time

	demoMu    sync.Mutex
	demoHub   *hub.Hub
	demoHubID string
	demoDB    *store.DB

	trackWg sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

// Open initializes SQLite storage and embedded Directory, Relay, and Ledger servers.
func Open(cfg Config) (*Server, error) {
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if cfg.URL == "" {
		return nil, errors.New("platform: URL is required")
	}
	if strings.TrimSpace(cfg.WebURL) == "" {
		cfg.WebURL = "https://axpace.app"
	}
	cfg.WebURL = strings.TrimRight(strings.TrimSpace(cfg.WebURL), "/")
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("platform: DataDir is required")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}

	db, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.DataDir, "platform.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(platformSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migratePlatform(db); err != nil {
		db.Close()
		return nil, err
	}

	dirSrv, err := directory.Open(filepath.Join(cfg.DataDir, "directory.db"), cfg.URL)
	if err != nil {
		db.Close()
		return nil, err
	}
	dirSrv.AllowHTTP = cfg.AllowHTTP
	dirSrv.TrustProxy = cfg.TrustProxy
	dirSrv.ClientIPHeader = cfg.ClientIPHeader
	dirSrv.ExtraAudiences = append([]string(nil), cfg.ExtraDirectoryAudiences...)
	dirSrv.HTTPClient = cfg.HTTPClient
	dirSrv.Log = cfg.Log.With("subsystem", "directory")

	ledSrv, err := ledger.Open(filepath.Join(cfg.DataDir, "ledger.db"), cfg.URL)
	if err != nil {
		dirSrv.Close()
		db.Close()
		return nil, err
	}
	// Initial grants on the unified platform are issued once per logged-in user account
	// (with email deduplication), never per newly generated hub key.
	ledSrv.InitialGrant = 0
	ledSrv.AdminToken = cfg.AdminToken
	ledSrv.Log = cfg.Log.With("subsystem", "ledger")

	relSrv := relay.NewServer(cfg.URL)
	relSrv.Log = cfg.Log.With("subsystem", "relay")

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:        cfg,
		db:         db,
		Directory:  dirSrv,
		Relay:      relSrv,
		Ledger:     ledSrv,
		Metrics:    metrics.NewRegistry(),
		HTTPClient: cfg.HTTPClient,
		Log:        cfg.Log,
		Now:        cfg.Now,
		StartedAt:  cfg.Now(),
		limiters:   map[string]*ipLimiter{},
		ctx:        ctx,
		cancel:     cancel,
	}

	relSrv.ControlAuthorizer = s.authorizeControlRequest
	ledSrv.AccountResolver = s.resolveLedgerAccount
	ledSrv.AccountHubs = s.resolveLedgerAccountHubs
	s.initMetrics()
	return s, nil
}

func migratePlatform(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		return err
	}
	hasGrantCol := false
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "initial_grant_at" {
			hasGrantCol = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasGrantCol {
		if _, err := db.Exec(`ALTER TABLE users ADD COLUMN initial_grant_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		// Existing pre-migration users already received hub-level initial grants.
		if _, err := db.Exec(`UPDATE users SET initial_grant_at = created_at WHERE initial_grant_at = 0`); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT OR IGNORE INTO initial_grant_claims (claim_key, user_id, amount, granted_at) SELECT 'user:' || id, id, 0, created_at FROM users`); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT OR IGNORE INTO initial_grant_claims (claim_key, user_id, amount, granted_at) SELECT 'email:' || LOWER(TRIM(email)), id, 0, created_at FROM users WHERE TRIM(email) != ''`); err != nil {
			return err
		}
	}
	return nil
}

// resolveLedgerAccount maps any hub paired to a platform user to that user's shared buyer_hub_id
// wallet so all paired hubs and web orders share one balance.
func (s *Server) resolveLedgerAccount(ctx context.Context, hubID string) (string, error) {
	var buyerHubID string
	err := s.db.QueryRowContext(ctx,
		`SELECT u.buyer_hub_id FROM user_hubs uh JOIN users u ON u.id = uh.user_id WHERE uh.hub_id = ? LIMIT 1`,
		hubID,
	).Scan(&buyerHubID)
	if err == nil && buyerHubID != "" {
		return buyerHubID, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return hubID, nil
}

// resolveLedgerAccountHubs returns all hub IDs (buyer hub + paired hubs) belonging to the owner of hubID.
func (s *Server) resolveLedgerAccountHubs(ctx context.Context, hubID string) ([]string, error) {
	var userID, buyerHubID string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, buyer_hub_id FROM users WHERE buyer_hub_id = ? LIMIT 1`,
		hubID,
	).Scan(&userID, &buyerHubID)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRowContext(ctx,
			`SELECT u.id, u.buyer_hub_id FROM user_hubs uh JOIN users u ON u.id = uh.user_id WHERE uh.hub_id = ? LIMIT 1`,
			hubID,
		).Scan(&userID, &buyerHubID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return []string{hubID}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []string{buyerHubID}
	rows, err := s.db.QueryContext(ctx, `SELECT hub_id FROM user_hubs WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hid string
		if err := rows.Scan(&hid); err != nil {
			return nil, err
		}
		if hid != "" && hid != buyerHubID {
			out = append(out, hid)
		}
	}
	return out, rows.Err()
}

func (s *Server) initMetrics() {
	s.Metrics.Merge(s.Directory.Metrics)
	s.Metrics.Merge(s.Relay.Metrics)
	s.Metrics.Merge(s.Ledger.Metrics)
	s.mOrders = s.Metrics.NewCounterVec("axpace_platform_orders_total", "Total web outsourcing orders by terminal or current state.", "state")
	s.mRateLimited = s.Metrics.NewCounterVec("axpace_platform_rate_limited_total", "Total platform API requests rejected by rate limiters.", "bucket")
	s.Metrics.NewFuncGauge("axpace_platform_users_total", "Total registered web platform users.", func() float64 {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			return 0
		}
		return float64(n)
	})
	s.Metrics.NewFuncGauge("axpace_platform_hubs_paired_total", "Total hub pairings across all users.", func() float64 {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM user_hubs`).Scan(&n); err != nil {
			return 0
		}
		return float64(n)
	})
	metrics.RegisterRuntime(s.Metrics, "platform", s.StartedAt)
}

// Close shuts down background trackers, relay sessions, and SQLite databases.
func (s *Server) Close() error {
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.trackWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	s.demoMu.Lock()
	dh, ddb := s.demoHub, s.demoDB
	s.demoHub = nil
	s.demoHubID = ""
	s.demoDB = nil
	s.demoMu.Unlock()

	var errs []error
	if dh != nil {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		errs = append(errs, dh.Close(cctx))
		cancel()
	}
	if ddb != nil {
		errs = append(errs, ddb.Close())
	}
	errs = append(errs, s.Relay.Close(), s.Directory.Close(), s.Ledger.Close(), s.db.Close())
	return errors.Join(errs...)
}

// Handler returns the unified HTTP handler routing Directory, Relay, Ledger, Auth, Device Pairing,
// Owner Control Proxy, Web Outsourcing Orders, and Prometheus Metrics.
func (s *Server) Handler() http.Handler {
	dirH := s.Directory.Handler()
	relH := s.Relay.Handler()
	ledH := s.Ledger.Handler()

	mux := http.NewServeMux()

	// Unified health check & directory endpoints
	mux.HandleFunc("GET /healthz", s.handleCompositeHealth)
	mux.HandleFunc("OPTIONS /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("/v1/stats", dirH)
	mux.Handle("/v1/search", dirH)
	mux.Handle("/v1/hubs", dirH)
	mux.Handle("/v1/hubs/", dirH)
	mux.Handle("/v1/ratings", dirH)
	mux.Handle("/v1/reputation", dirH)

	// Relay endpoints
	mux.Handle(relay.ConnectPath, relH)
	mux.Handle(relay.ControlConnectPath, relH)
	mux.Handle(relay.HubPrefix, relH)
	mux.Handle(relay.ControlPrefix, relH)

	// Ledger endpoints
	mux.Handle(ledger.BalancePath, ledH)
	mux.Handle(ledger.HistoryPath, ledH)
	mux.Handle(ledger.SettlePath, ledH)
	mux.Handle(ledger.GrantPath, ledH)
	mux.Handle(ledger.HoldPath, ledH)
	mux.Handle(ledger.HoldPath+"/", ledH)

	// Auth & session endpoints
	mux.HandleFunc("GET /api/auth/providers", s.withRateLimit("api", s.apiRPM(), s.handleAuthProviders))
	mux.HandleFunc("POST /api/auth/dev-login", s.withRateLimit("auth", s.authRPM(), s.handleDevLogin))
	mux.HandleFunc("GET /api/auth/github", s.withRateLimit("auth", s.authRPM(), s.handleGitHubLogin))
	mux.HandleFunc("GET /api/auth/github/callback", s.withRateLimit("auth", s.authRPM(), s.handleGitHubCallback))
	mux.HandleFunc("GET /api/auth/google", s.withRateLimit("auth", s.authRPM(), s.handleGoogleLogin))
	mux.HandleFunc("GET /api/auth/google/callback", s.withRateLimit("auth", s.authRPM(), s.handleGoogleCallback))
	mux.HandleFunc("GET /api/auth/me", s.withRateLimit("api", s.apiRPM(), s.handleMe))
	mux.HandleFunc("POST /api/auth/logout", s.withRateLimit("auth", s.authRPM(), s.handleLogout))

	// Device pairing (`axpace login`)
	mux.HandleFunc("POST /api/device/start", s.withRateLimit("device", s.deviceRPM(), s.handleDeviceStart))
	mux.HandleFunc("POST /api/device/approve", s.withRateLimit("device", s.deviceRPM(), s.handleDeviceApprove))
	mux.HandleFunc("POST /api/device/poll", s.withRateLimit("device", s.deviceRPM(), s.handleDevicePoll))

	// Paired hubs & owner control proxy
	mux.HandleFunc("GET /api/hubs", s.withRateLimit("api", s.apiRPM(), s.handleListHubs))
	mux.HandleFunc("DELETE /api/hubs/{hubId}", s.withRateLimit("auth", s.authRPM(), s.handleUnpairHub))
	mux.HandleFunc("/api/hubs/{hubId}/control/", s.withRateLimit("api", s.apiRPM(), s.handleControlProxy))

	// Web outsourcing orders & credits
	mux.HandleFunc("POST /api/orders", s.withRateLimit("orders", s.orderRPM(), s.handleCreateOrder))
	mux.HandleFunc("GET /api/orders", s.withRateLimit("api", s.apiRPM(), s.handleListOrders))
	mux.HandleFunc("GET /api/orders/{id}", s.withRateLimit("api", s.apiRPM(), s.handleGetOrder))
	mux.HandleFunc("POST /api/orders/{id}/reply", s.withRateLimit("orders", s.orderRPM(), s.handleReplyOrder))
	mux.HandleFunc("POST /api/orders/{id}/cancel", s.withRateLimit("orders", s.orderRPM(), s.handleCancelOrder))
	mux.HandleFunc("POST /api/orders/{id}/rate", s.withRateLimit("orders", s.orderRPM(), s.handleRateOrder))
	mux.HandleFunc("GET /api/credits/balance", s.withRateLimit("api", s.apiRPM(), s.handleBuyerBalance))
	mux.HandleFunc("GET /api/credits/history", s.withRateLimit("api", s.apiRPM(), s.handleBuyerHistory))
	mux.HandleFunc("POST /api/credits/grant", s.withRateLimit("orders", s.orderRPM(), s.handleBuyerGrant))

	// Prometheus metrics
	mux.Handle("GET /metrics", metrics.ProtectHandler(s.Metrics.Handler(), s.cfg.MetricsToken))

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"service":       "axpace-platform",
			"version":       directory.Version,
			"url":           s.cfg.URL,
			"webUrl":        s.cfg.WebURL,
			"connectedHubs": s.Relay.ConnectedHubs(),
			"controlHubs":   s.Relay.ConnectedControlHubs(),
		})
	})

	return s.withCORS(mux)
}

func (s *Server) handleCompositeHealth(w http.ResponseWriter, r *http.Request) {
	st, err := s.Directory.Stats(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("directory unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"service":       "axpace-platform",
		"hubs":          st.Hubs,
		"agents":        st.Agents,
		"connectedHubs": s.Relay.ConnectedHubs(),
		"controlHubs":   s.Relay.ConnectedControlHubs(),
		"uptimeSeconds": max(int64(s.Now().Sub(s.StartedAt).Seconds()), 0),
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	allowed := append([]string(nil), hub.DefaultAllowedOrigins...)
	if s.cfg.WebURL != "" {
		allowed = append(allowed, s.cfg.WebURL)
	}
	allowed = append(allowed, s.cfg.AllowedOrigins...)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else if strings.HasPrefix(r.URL.Path, "/api/") {
			origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
			if origin != "" {
				if originAllowed(origin, allowed) {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Add("Vary", "Origin")
					w.Header().Set("Access-Control-Allow-Credentials", "true")
					w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept")
					if r.Method == http.MethodOptions {
						w.WriteHeader(http.StatusNoContent)
						return
					}
				} else if r.Method == http.MethodOptions {
					http.Error(w, "forbidden origin", http.StatusForbidden)
					return
				}
			} else if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func originAllowed(origin string, allowed []string) bool {
	norm := strings.TrimRight(strings.TrimSpace(origin), "/")
	for _, a := range allowed {
		a = strings.TrimRight(strings.TrimSpace(a), "/")
		if a == "*" || strings.EqualFold(norm, a) {
			return true
		}
	}
	return false
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
