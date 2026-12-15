package relay

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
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
		started := c.now()
		err := c.ConnectOnce(ctx)
		if ctx.Err() != nil {
			c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: false})
			return ctx.Err()
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: false, Error: errMsg})
		if c.now().Sub(started) > 5*time.Second {
			delay = minB
		}
		c.log().Warn("중계 서버 연결이 끊어져 다시 연결합니다", "relay", base, "retryIn", delay, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxB)
	}
}

// ConnectOnce opens one authenticated tunnel session and serves c.Handler until the session ends.
func (c *Client) ConnectOnce(ctx context.Context) error {
	base := strings.TrimRight(strings.TrimSpace(c.RelayURL), "/")
	hubID := identity.HubIDOf(c.Key)
	pubURL := HubURL(base, hubID)

	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("잘못된 중계 서버 주소: %s", c.RelayURL)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return fmt.Errorf("중계 서버 주소는 http(s)여야 합니다: %s", c.RelayURL)
	}
	u.Path = strings.TrimRight(u.Path, "/") + ConnectPath

	tok, err := identity.SignToken(c.Key, base, "", c.now())
	if err != nil {
		return err
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{
		HTTPClient: c.HTTPClient,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}},
	})
	dialCancel()
	if err != nil {
		if resp != nil {
			return fmt.Errorf("중계 서버 연결 거부 (%s): %w", resp.Status, err)
		}
		return err
	}
	ws.SetReadLimit(-1)

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()
	conn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)

	session, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer session.Close()

	srv := &http.Server{Handler: c.Handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
			_ = session.Close()
		case <-session.CloseChan():
		}
	}()

	c.emit(Status{RelayURL: base, PublicURL: pubURL, Connected: true, ConnectedAt: c.now()})
	c.log().Info("중계 서버에 연결했습니다", "relay", base, "publicUrl", pubURL)

	err = srv.Serve(session)
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
