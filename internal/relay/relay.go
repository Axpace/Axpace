// Package relay implements the Axpace outbound-tunnel relay server and hub client (roadmap step 6).
//
// A hub behind NAT opens a single outbound WebSocket connection to `GET /v1/connect`, authenticated
// with a short-lived EdDSA JWT signed by the hub key (aud = relay URL). Inside that WebSocket, yamux
// multiplexes concurrent HTTP/1.1 streams (including SSE A2A streaming, push webhooks, and Streamable
// HTTP MCP bridges). Other hubs and standard A2A clients reach the hub at:
//
//	https://relay.example.com/h/<hub-id>/...
//
// The relay strips `/h/<hub-id>` and proxies raw HTTP straight to the hub's PublicHandler without
// altering A2A payloads or hub signatures.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/axpace/axpace/internal/identity"
)

// HTTP paths exposed by the relay server.
const (
	ConnectPath = "/v1/connect"
	HubPrefix   = "/h/"
	HealthPath  = "/healthz"
)

// HubURL returns the public URL assigned to hubID on relayURL.
func HubURL(relayURL, hubID string) string {
	return strings.TrimRight(strings.TrimSpace(relayURL), "/") + HubPrefix + hubID
}

// IsRelayedHubPath reports whether path is a valid relay hub base path of the form `/h/hub:<hex>`.
func IsRelayedHubPath(path string) bool {
	trimmed := strings.TrimRight(path, "/")
	rest, ok := strings.CutPrefix(trimmed, HubPrefix)
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return false
	}
	return strings.HasPrefix(rest, "hub:")
}

type hubSession struct {
	hubID   string
	session *yamux.Session
	proxy   *httputil.ReverseProxy
	since   time.Time
}

// Server is the Axpace relay server (`axpace relay serve`).
type Server struct {
	// URL is the relay server's own public base URL; incoming hub tokens must set aud = URL.
	URL string
	// MaxHubs caps concurrent connected hubs (0 = unlimited).
	MaxHubs int
	Now     func() time.Time
	Log     *slog.Logger

	mu       sync.RWMutex
	sessions map[string]*hubSession
	seen     map[string]time.Time
}

// NewServer creates a relay server serving at public base URL selfURL.
func NewServer(selfURL string) *Server {
	return &Server{
		URL:      strings.TrimRight(strings.TrimSpace(selfURL), "/"),
		Now:      time.Now,
		Log:      slog.Default(),
		sessions: map[string]*hubSession{},
		seen:     map[string]time.Time{},
	}
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// ConnectedHubs returns the number of currently connected hubs.
func (s *Server) ConnectedHubs() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// Close closes all active hub tunnel sessions.
func (s *Server) Close() error {
	s.mu.Lock()
	list := make([]*hubSession, 0, len(s.sessions))
	for _, hs := range s.sessions {
		list = append(list, hs)
	}
	s.sessions = map[string]*hubSession{}
	s.mu.Unlock()
	var errs []error
	for _, hs := range list {
		errs = append(errs, hs.session.Close())
	}
	return errors.Join(errs...)
}

// Handler returns the HTTP handler for the relay server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":        "ok",
			"service":       "axpace-relay",
			"connectedHubs": s.ConnectedHubs(),
		})
	})
	mux.HandleFunc("GET "+ConnectPath, s.handleConnect)
	mux.HandleFunc(HubPrefix, s.handleProxy)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"service":       "axpace-relay",
			"connect":       ConnectPath,
			"hubPrefix":     HubPrefix,
			"connectedHubs": s.ConnectedHubs(),
		})
	})
	return mux
}

func (s *Server) authenticateHub(r *http.Request) (string, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || strings.TrimSpace(tok) == "" {
		return "", errors.New("허브 서명 토큰이 필요합니다")
	}
	now := s.now()
	claims, err := identity.VerifyToken(tok, func(aud string) bool {
		return strings.TrimRight(aud, "/") == s.URL
	}, now)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) > 1000 {
		for k, exp := range s.seen {
			if now.After(exp) {
				delete(s.seen, k)
			}
		}
	}
	key := claims.Iss + "/" + claims.Jti
	if _, dup := s.seen[key]; dup {
		return "", errors.New("이미 쓴 토큰입니다")
	}
	s.seen[key] = time.Unix(claims.Exp, 0).Add(2 * time.Minute)
	return claims.Iss, nil
}

func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.KeepAliveInterval = 20 * time.Second
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamCloseTimeout = 5 * time.Minute
	return cfg
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	hubID, err := s.authenticateHub(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="axpace-relay"`)
		writeErr(w, http.StatusUnauthorized, err)
		return
	}

	s.mu.RLock()
	_, replacing := s.sessions[hubID]
	count := len(s.sessions)
	s.mu.RUnlock()
	if !replacing && s.MaxHubs > 0 && count >= s.MaxHubs {
		writeErr(w, http.StatusServiceUnavailable, errors.New("중계 서버 최대 연결 수에 도달했습니다"))
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Non-browser hub clients; authenticated via EdDSA JWT above.
	})
	if err != nil {
		s.log().Warn("웹소켓 업그레이드 실패", "hub", hubID, "err", err)
		return
	}
	ws.SetReadLimit(-1) // Individual HTTP request sizes are enforced by the target hub.

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)

	session, err := yamux.Client(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		s.log().Warn("yamux 세션 생성 실패", "hub", hubID, "err", err)
		return
	}

	targetURL, _ := url.Parse("http://axpace-hub")
	tr := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return session.Open()
		},
		DisableCompression:    true,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.Host = pr.In.Host
			if proto := pr.In.Header.Get("X-Forwarded-Proto"); proto != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", proto)
			} else if pr.In.TLS != nil {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			} else {
				pr.Out.Header.Set("X-Forwarded-Proto", "http")
			}
			pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
			pr.Out.Header.Set("X-Forwarded-Prefix", HubPrefix+hubID)
		},
		Transport:     tr,
		FlushInterval: -1, // Flush immediately for A2A SSE streams & Streamable HTTP MCP.
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, perr error) {
			writeErr(rw, http.StatusBadGateway, fmt.Errorf("허브에 전달하지 못했습니다: %v", perr))
		},
	}

	hs := &hubSession{hubID: hubID, session: session, proxy: rp, since: s.now()}

	s.mu.Lock()
	old := s.sessions[hubID]
	s.sessions[hubID] = hs
	s.mu.Unlock()
	if old != nil {
		_ = old.session.Close()
	}

	s.log().Info("허브 중계 연결됨", "hub", hubID, "url", HubURL(s.URL, hubID))

	select {
	case <-session.CloseChan():
	case <-r.Context().Done():
		_ = session.Close()
	}

	s.mu.Lock()
	if s.sessions[hubID] == hs {
		delete(s.sessions, hubID)
	}
	s.mu.Unlock()
	s.log().Info("허브 중계 연결 해제", "hub", hubID)
}

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, HubPrefix)
	hubID, tail, hasSlash := strings.Cut(rest, "/")
	if hubID == "" || !strings.HasPrefix(hubID, "hub:") {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	hs := s.sessions[hubID]
	s.mu.RUnlock()
	if hs == nil || hs.session.IsClosed() {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("허브(%s)가 중계 서버에 연결되어 있지 않습니다", hubID))
		return
	}

	r2 := r.Clone(r.Context())
	if hasSlash {
		r2.URL.Path = "/" + tail
	} else {
		r2.URL.Path = "/"
	}
	r2.URL.RawPath = ""
	hs.proxy.ServeHTTP(w, r2)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
