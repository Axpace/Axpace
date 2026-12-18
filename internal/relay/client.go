package relay

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/axpace/axpace/internal/identity"
)

// Status describes the current outbound relay tunnel state for a hub.
type Status struct {
	RelayURL    string    `json:"relayUrl,omitempty"`
	PublicURL   string    `json:"publicUrl,omitempty"`
	Connected   bool      `json:"connected"`
	ConnectedAt time.Time `json:"connectedAt,omitzero"`
	Error       string    `json:"error,omitempty"`
}

// Client maintains a persistent outbound WebSocket+yamux tunnel from a hub to a relay server.
type Client struct {
	RelayURL   string
	Key        ed25519.PrivateKey
	Handler    http.Handler
	HTTPClient *http.Client
	Now        func() time.Time
	Log        *slog.Logger
	// Control connects to the separate owner control tunnel (/v1/control/connect) instead of the public tunnel.
	Control bool
	// MinBackoff / MaxBackoff bound reconnect delays (default 1s to 30s).
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// OnStatus is invoked whenever connection status changes.
	OnStatus func(Status)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

func (c *Client) emit(st Status) {
	if c.OnStatus != nil {
		c.OnStatus(st)
	}
}

// Run keeps the outbound tunnel connected until ctx is canceled, reconnecting with exponential backoff.
func (c *Client) Run(ctx context.Context) error {
	if c.Key == nil {
		return errors.New("relay client: 허브 키가 필요합니다")
	}
	if strings.TrimSpace(c.RelayURL) == "" {
		return errors.New("relay client: RelayURL이 필요합니다")
	}
	if c.Handler == nil {
		return errors.New("relay client: Handler가 필요합니다")
	}
	base := strings.TrimRight(strings.TrimSpace(c.RelayURL), "/")
	pubURL := HubURL(base, identity.HubIDOf(c.Key))
	minB, maxB := c.MinBackoff, c.MaxBackoff
	if minB <= 0 {
		minB = time.Second
	}
	if maxB <= 0 {
		maxB = 30 * time.Second
	}
	delay := minB

	for {
		connectedAt, err := c.connectOnce(ctx)
		if ctx.Err() != nil {
			c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: false})
			return ctx.Err()
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: false, Error: errMsg})
		if !connectedAt.IsZero() && c.now().Sub(connectedAt) > 5*time.Second {
			delay = minB
		}
		wait := withJitter(delay)
		c.log().Warn("중계 서버 연결이 끊어져 다시 연결합니다", "relay", base, "retryIn", wait, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		delay = min(delay*2, maxB)
	}
}

func withJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	// +/-20% jitter using factor in [0.8, 1.2).
	factor := 0.8 + 0.4*rand.Float64()
	return time.Duration(float64(d) * factor)
}

// ConnectOnce opens one authenticated tunnel session and serves c.Handler until the session ends.
func (c *Client) ConnectOnce(ctx context.Context) error {
	_, err := c.connectOnce(ctx)
	return err
}

func (c *Client) connectOnce(ctx context.Context) (time.Time, error) {
	base := strings.TrimRight(strings.TrimSpace(c.RelayURL), "/")
	hubID := identity.HubIDOf(c.Key)
	pubURL := HubURL(base, hubID)

	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return time.Time{}, fmt.Errorf("잘못된 중계 서버 주소: %s", c.RelayURL)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return time.Time{}, fmt.Errorf("중계 서버 주소는 http(s)여야 합니다: %s", c.RelayURL)
	}
	connectPath := ConnectPath
	sub := ""
	if c.Control {
		connectPath = ControlConnectPath
		sub = ChannelControl
	}
	u.Path = strings.TrimRight(u.Path, "/") + connectPath

	tok, err := identity.SignToken(c.Key, base, sub, c.now())
	if err != nil {
		return time.Time{}, err
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{
		HTTPClient: c.HTTPClient,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}},
	})
	dialCancel()
	if err != nil {
		if resp != nil {
			return time.Time{}, fmt.Errorf("중계 서버 연결 거부 (%s): %w", resp.Status, err)
		}
		return time.Time{}, err
	}

	// Keep the WebSocket transport context independent of ctx so srv.Shutdown can drain active
	// HTTP responses gracefully before connCancel aborts the underlying WebSocket.
	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()
	conn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)

	session, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return time.Time{}, err
	}
	defer session.Close()

	srv := &http.Server{
		Handler:           c.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
			_ = session.Close()
		case <-session.CloseChan():
		}
	}()

	connectedAt := c.now()
	c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: true, ConnectedAt: connectedAt})
	c.log().Info("중계 서버에 연결했습니다", "relay", base, "publicUrl", pubURL)

	err = srv.Serve(session)
	<-shutdownDone
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return connectedAt, ctx.Err()
	}
	return connectedAt, err
}
