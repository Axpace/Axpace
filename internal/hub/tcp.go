package hub

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// The Unix socket is the default way in. The TCP listener is an opt-in for ordinary A2A tools
// (A2A Inspector, SDK sample clients) that only speak http://host:port. Because any local process
// and any web page in a browser can reach a loopback port, it requires a bearer token and only
// answers requests addressed to a loopback host name (which stops DNS-rebinding pages).

type baseURLKey struct{}

// TCPHandler wraps the hub for the TCP listener.
func (h *Hub) TCPHandler(token string) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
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
