package hub

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// DefaultAllowedOrigins lists browser origins allowed to call the loopback TCP listener.
var DefaultAllowedOrigins = []string{
	"https://axpace.app",
	"https://www.axpace.app",
	"http://localhost:5173",
	"http://127.0.0.1:5173",
	"http://localhost:4173",
	"http://127.0.0.1:4173",
}

func envAllowedOrigins() []string {
	out := append([]string(nil), DefaultAllowedOrigins...)
	raw := strings.TrimSpace(os.Getenv("AXPACE_CORS_ORIGINS"))
	if raw == "" {
		return out
	}
	for _, part := range strings.Split(raw, ",") {
		if o := strings.TrimRight(strings.TrimSpace(part), "/"); o != "" {
			out = append(out, o)
		}
	}
	return out
}

func originAllowed(origin string, allowed []string) bool {
	if origin == "" {
		return false
	}
	norm := strings.TrimRight(strings.TrimSpace(origin), "/")
	for _, a := range allowed {
		a = strings.TrimRight(strings.TrimSpace(a), "/")
		if a == "*" || strings.EqualFold(norm, a) {
			return true
		}
	}
	return false
}

// The Unix socket is the default way in. The TCP listener is an opt-in for ordinary A2A tools
// (A2A Inspector, SDK sample clients) that only speak http://host:port. Because any local process
// and any web page in a browser can reach a loopback port, it requires a bearer token and only
// answers requests addressed to a loopback host name (which stops DNS-rebinding pages).

type baseURLKey struct{}

// TCPHandler wraps the hub for the TCP listener using DefaultAllowedOrigins and AXPACE_CORS_ORIGINS.
func (h *Hub) TCPHandler(token string) http.Handler {
	return h.TCPHandlerWithOrigins(token, envAllowedOrigins())
}

// TCPHandlerWithOrigins wraps the hub for the TCP listener with an explicit CORS origin allowlist.
func (h *Hub) TCPHandlerWithOrigins(token string, allowedOrigins []string) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" {
			if !originAllowed(origin, allowedOrigins) {
				if r.Method == http.MethodOptions {
					http.Error(w, "forbidden origin", http.StatusForbidden)
					return
				}
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept")
				if strings.EqualFold(r.Header.Get("Access-Control-Request-Private-Network"), "true") {
					w.Header().Set("Access-Control-Allow-Private-Network", "true")
				}
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
		} else if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		ctx := context.WithValue(r.Context(), baseURLKey{}, "http://"+r.Host)
		r = r.WithContext(ctx)
		// Agent cards stay readable without the token, so tools can discover the agents.
		if r.Method == http.MethodGet && h.isCardPath(r.URL.Path) {
			h.mux.ServeHTTP(w, r)
			return
		}
		// remote-bridge MCP endpoints authenticate with their own per-space bridge token.
		if strings.HasPrefix(r.URL.Path, BridgePathPrefix) {
			h.mux.ServeHTTP(w, r)
			return
		}
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		h.mux.ServeHTTP(w, r)
	})
}

func (h *Hub) isCardPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/a/")
	if !ok {
		return false
	}
	name, tail, _ := strings.Cut(rest, "/")
	if _, ok := h.space(name); !ok {
		return false
	}
	return tail == "" || "/"+tail == a2asrv.WellKnownAgentCardPath
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cardForListener serves the card with the URL of the listener it was fetched from:
// http://axpace/a/<name> on the socket, http://127.0.0.1:<port>/a/<name> over TCP.
func cardForListener(card *a2a.AgentCard, name string) a2asrv.AgentCardProducerFn {
	return func(ctx context.Context) (*a2a.AgentCard, error) {
		base, ok := ctx.Value(baseURLKey{}).(string)
		if !ok {
			return card, nil
		}
		c := *card
		c.SupportedInterfaces = []*a2a.AgentInterface{a2a.NewAgentInterface(base+"/a/"+name, a2a.TransportProtocolHTTPJSON)}
		return &c, nil
	}
}

// RequireLoopback checks that a TCP listen address is on loopback.
func RequireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !loopbackHost(net.JoinHostPort(host, "0")) {
		return errLoopbackOnly{addr}
	}
	return nil
}

type errLoopbackOnly struct{ addr string }

func (e errLoopbackOnly) Error() string {
	return "TCP 입구는 루프백 주소(127.0.0.1, localhost)에만 열 수 있습니다: " + e.addr
}

// IsLoopbackHost reports whether host (with or without port) is a loopback name.
func IsLoopbackHost(host string) bool { return loopbackHost(host) }
