package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/identity"
)

// The public entrance is the front door other people's hubs knock on, through the user's own
// tunnel (design §7.4). It is a separate listener from the socket and opens only:
//
//	GET /axpace/agents            this hub's ID, key and the signed cards of published agents
//	GET /axpace/jwks.json         the hub's public key
//	/a/<published agent>          its signed card, and its A2A endpoint (hub-signed token required)
//
// Everything else (the admin API, private agents, other people's agents) is not there at all.

// Caller names for requests from outside.
const (
	// Anonymous is the sender of a request without a hub signature.
	Anonymous = "anonymous"
)

// CreditsExtension is the URI of Axpace's credit extension on public cards (design §8, a placeholder:
// prices are 0 and nothing is charged).
const CreditsExtension = "https://axpace.app/ext/credits/v1"

// HubSecurityScheme names the hub-signature scheme on public cards.
const HubSecurityScheme = "axpaceHub"

// publicCard builds the signed card of a published space for the public entrance.
func (h *Hub) publicCard(sc config.Space) (*a2a.AgentCard, http.Handler, error) {
	p := sc.Publish
	base := strings.TrimRight(h.opts.Public.URL, "/")
	in, out := p.Input, p.Output
	if len(in) == 0 {
		in = []string{"text/plain"}
	}
	if len(out) == 0 {
		out = []string{"text/plain"}
	}
	desc := sc.Description
	if p.Skill != "" && desc == "" {
		desc = p.Skill
	}
	if desc == "" {
		desc = sc.Name
	}
	skill := p.Skill
	if skill == "" {
		skill = desc
	}
	creditsParams := map[string]any{
		"price":      p.Price,
		"unit":       "request",
		"approval":   orDefaultStr(p.Approval.Default, config.ApproveManual),
		"isolation":  p.Isolation.EffectiveMode(),
		"concurrent": p.Approval.Limits.WithDefaults().Concurrent,
		"escrow":     h.ledgerURL() != "",
	}
	if lu := h.ledgerURL(); lu != "" {
		creditsParams["ledgerUrl"] = lu
	}
	card := &a2a.AgentCard{
		Name:                sc.Name,
		Description:         desc,
		Version:             "0.1.0",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(base+"/a/"+sc.Name, a2a.TransportProtocolHTTPJSON)},
		DefaultInputModes:   in,
		DefaultOutputModes:  out,
		Capabilities: a2a.AgentCapabilities{
			Streaming:         true,
			PushNotifications: true,
			Extensions: []a2a.AgentExtension{{
				URI:         CreditsExtension,
				Description: "Axpace credits",
				Params:      creditsParams,
			}},
		},
		Skills: []a2a.AgentSkill{{
			ID: sc.Name, Name: skill, Description: desc, Tags: p.Tags, Examples: p.Examples,
			InputModes: in, OutputModes: out,
		}},
		SecuritySchemes: a2a.NamedSecuritySchemes{
			HubSecurityScheme: a2a.HTTPAuthSecurityScheme{
				Scheme: "Bearer", BearerFormat: "JWT",
				Description: "Axpace hub token: EdDSA JWT signed by the calling hub (iss = hub ID, aud = this agent's URL, 5 minutes)",
			},
		},
		SecurityRequirements: a2a.SecurityRequirementsOptions{{HubSecurityScheme: {}}},
	}
	if h.opts.Public.Name != "" {
		card.Provider = &a2a.AgentProvider{Org: h.opts.Public.Name, URL: base}
	}
	signer, err := identity.CardSigner(h.opts.Key, base+catalog.JWKSPath)
	if err != nil {
		return nil, nil, err
	}
	producer := a2asrv.NewSignedCardProducer(a2asrv.AgentCardProducerFn(func(context.Context) (*a2a.AgentCard, error) {
		return card, nil
	}), func(context.Context) ([]*a2acrypto.Signer, error) { return []*a2acrypto.Signer{signer}, nil })
	return card, a2asrv.NewAgentCardHandler(producer), nil
}

// validatePublish checks a published agent's settings.
func validatePublish(p *config.Publish) error {
	if p.Approval.Default != "" {
		if err := config.ValidateAction(p.Approval.Default); err != nil {
			return err
		}
	}
	for _, r := range p.Approval.Rules {
		if err := config.ValidateAction(r.Action); err != nil {
			return err
		}
		if r.From != "*" && r.From != Anonymous && !strings.HasPrefix(r.From, "hub:") {
			return fmt.Errorf("승인 규칙의 from %q: 허브 ID(hub:...), anonymous, * 중 하나여야 합니다", r.From)
		}
	}
	if p.Price < 0 {
		return fmt.Errorf("크레딧 가격 %d: 0 이상이어야 합니다", p.Price)
	}
	return config.ValidateIsolation(p.Isolation)
}

// PublicEnabled reports whether the hub can open its public entrance.
func (h *Hub) PublicEnabled() bool { return h.opts.Key != nil && h.opts.Public.URL != "" }

// ServePublic runs the public entrance on ln until ctx is canceled.
func (h *Hub) ServePublic(ctx context.Context, ln net.Listener) error {
	if !h.PublicEnabled() {
		return errors.New("공개 주소(public.url)와 허브 키가 있어야 공개 입구를 열 수 있습니다")
	}
	return serve(ctx, ln, h.PublicHandler())
}

// PublicHandler is the handler of the public entrance.
func (h *Hub) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+catalog.DirectoryPath, h.handleDirectory)
	mux.HandleFunc("GET "+catalog.JWKSPath, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, identity.JWKS{Keys: []identity.JWK{identity.PublicJWK(h.opts.Key.Public().(ed25519.PublicKey))}})
	})
	mux.HandleFunc("POST "+PushWebhookPath+"{task}", h.handlePushWebhook)
	mux.HandleFunc(BridgePathPrefix, h.routeBridge)
	mux.HandleFunc("/a/", h.routePublic)
	return mux
}

func (h *Hub) publishedSpaces() []*space {
	h.smu.RLock()
	defer h.smu.RUnlock()
	var out []*space
	for _, s := range h.spaces {
		if s.pubCardH != nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].cfg.Name < out[j].cfg.Name })
	return out
}

func (h *Hub) handleDirectory(w http.ResponseWriter, r *http.Request) {
	dir := catalog.Directory{
		HubID:  h.opts.HubID,
		Name:   h.opts.Public.Name,
		JWKS:   identity.JWKS{Keys: []identity.JWK{identity.PublicJWK(h.opts.Key.Public().(ed25519.PublicKey))}},
		Agents: []json.RawMessage{},
	}
	for _, s := range h.publishedSpaces() {
		rec := &bufferedWriter{header: http.Header{}}
		s.pubCardH.ServeHTTP(rec, r)
		if rec.status != 0 && rec.status != http.StatusOK {
			continue
		}
		dir.Agents = append(dir.Agents, json.RawMessage(rec.body))
	}
	writeJSON(w, http.StatusOK, dir)
}

// routePublic serves published spaces only; anything else looks like it doesn't exist.
func (h *Hub) routePublic(w http.ResponseWriter, r *http.Request) {
	name, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/a/"), "/")
	s, ok := h.space(name)
	if !ok || s.pubCardH == nil {
		http.NotFound(w, r)
		return
	}
	if (tail == "" && !strings.HasSuffix(r.URL.Path, "/")) || "/"+tail == a2asrv.WellKnownAgentCardPath {
		s.pubCardH.ServeHTTP(w, r)
		return
	}
	who, status, err := h.authenticatePeer(r, s)
	if err != nil {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="axpace"`)
		}
		http.Error(w, err.Error(), status)
		return
	}
	limits := s.cfg.Publish.Approval.Limits.WithDefaults()
	r.Body = http.MaxBytesReader(w, r.Body, int64(limits.MaxInputMB)<<20*4/3+1<<20) // base64 inflates files by 4/3
	s.pubRest.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, who)))
}

// authenticatePeer checks the hub token of a request to a published space.
func (h *Hub) authenticatePeer(r *http.Request, s *space) (caller, int, error) {
	auth := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || tok == "" {
		policy := h.opts.Public.Anonymous
		if policy == "" || policy == config.ApproveDeny {
			return caller{}, http.StatusUnauthorized, errors.New("허브 서명이 없는 요청은 받지 않습니다 (Axpace 허브 토큰이 필요합니다)")
		}
		return caller{who: Anonymous, remote: true}, 0, nil
	}
	want := s.pubCard.SupportedInterfaces[0].URL
	now := h.opts.Now()
	claims, err := identity.VerifyToken(tok, func(aud string) bool { return strings.TrimRight(aud, "/") == want }, now)
	if err != nil {
		return caller{}, http.StatusUnauthorized, err
	}
	if !h.tokens.add(claims.Iss+"/"+claims.Jti, time.Unix(claims.Exp, 0).Add(clockSkewAllowance), now) {
		return caller{}, http.StatusUnauthorized, errors.New("이미 쓴 토큰입니다")
	}
	if blocked, err := h.opts.DB.Blocked(r.Context(), claims.Iss); err != nil {
		return caller{}, http.StatusInternalServerError, err
	} else if blocked {
		return caller{}, http.StatusForbidden, errors.New("차단된 허브입니다")
	}
	return caller{who: claims.Iss, remote: true, sub: claims.Sub}, 0, nil
}

const clockSkewAllowance = time.Minute

// replayCache remembers token IDs until they expire, so a copied token can't be used again.
type replayCache struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func newReplayCache() *replayCache { return &replayCache{seen: map[string]time.Time{}} }

// add records id and reports whether it was new.
func (c *replayCache) add(id string, until, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.seen) > 1000 {
		for k, t := range c.seen {
			if now.After(t) {
				delete(c.seen, k)
			}
		}
	}
	if _, dup := c.seen[id]; dup {
		return false
	}
	c.seen[id] = until
	return true
}

func orDefaultStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// bufferedWriter captures a handler's response.
type bufferedWriter struct {
	header http.Header
	status int
	body   []byte
}

func (b *bufferedWriter) Header() http.Header { return b.header }
func (b *bufferedWriter) WriteHeader(s int)   { b.status = s }
func (b *bufferedWriter) Write(p []byte) (int, error) {
	b.body = append(b.body, p...)
	return len(p), nil
}
