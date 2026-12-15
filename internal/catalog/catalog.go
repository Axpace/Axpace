// Package catalog fetches other people's agents for the catalog (`axpace peer add`) and checks
// that their cards are really from the hub they claim (design §4.1, §7.1).
package catalog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

// Paths an Axpace hub serves on its public entrance.
const (
	DirectoryPath = "/axpace/agents"
	JWKSPath      = "/axpace/jwks.json"
)

// Directory is what an Axpace hub publishes at /axpace/agents: who it is and its published agents.
type Directory struct {
	HubID string        `json:"hubId"`
	Name  string        `json:"name,omitempty"`
	JWKS  identity.JWKS `json:"jwks"`
	// Agents are the signed cards of the published agents.
	Agents []json.RawMessage `json:"agents"`
}

// maxBody caps what we read from another hub.
const maxBody = 5 << 20

// Fetch reads the agents at rawURL, which is either an Axpace hub's public address (all its
// published agents) or one agent card URL (an Axpace agent or any A2A agent). Signed cards are
// checked against the hub key; the result's HubID is empty for an unsigned A2A agent.
// The returned peer has no Name; the caller chooses it (see DefaultName).
func Fetch(ctx context.Context, client *http.Client, rawURL string) (store.Peer, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return store.Peer{}, fmt.Errorf("http(s) 주소가 아닙니다: %s", rawURL)
	}
	base := u.String()
	isHubBase := u.Path == "" || isRelayedHubBasePath(u.Path)
	if isHubBase {
		var dir Directory
		err := getJSON(ctx, client, base+DirectoryPath, &dir)
		if err == nil && dir.HubID != "" {
			return fromDirectory(ctx, base, dir)
		}
		if u.Path == "" {
			// Not an Axpace hub: an ordinary A2A agent at the site's well-known card.
			return fromCard(ctx, client, base, base+a2asrv.WellKnownAgentCardPath)
		}
		if err == nil {
			err = errors.New("hubId가 비어 있습니다")
		}
		return store.Peer{}, fmt.Errorf("중계 허브(%s)의 에이전트 목록을 받을 수 없습니다: %w", base, err)
	}
	return fromCard(ctx, client, base, base)
}

func isRelayedHubBasePath(p string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(p, "/"), "/h/")
	return ok && identity.ValidHubID(rest)
}

func relayedHubIDFromPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(p, "/"), "/h/")
	if !ok {
		return "", false
	}
	if identity.ValidHubID(rest) {
		return rest, true
	}
	if before, _, hasA := strings.Cut(rest, "/a/"); hasA && identity.ValidHubID(before) {
		return before, true
	}
	return "", false
}

// FetchCard retrieves an A2A AgentCard from rawURL, which may be a base URL
// (resolved via /.well-known/agent-card.json) or a direct card URL.
func FetchCard(ctx context.Context, client *http.Client, rawURL string) (*a2a.AgentCard, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("http(s) 주소가 아닙니다: %s", rawURL)
	}
	base := u.String()
	candidates := []string{base}
	if !strings.HasSuffix(u.Path, ".json") {
		candidates = []string{base + a2asrv.WellKnownAgentCardPath, base}
	}
	var lastErr error
	for _, cu := range candidates {
		raw, err := get(ctx, client, cu)
		if err != nil {
			lastErr = err
			continue
		}
		var card a2a.AgentCard
		if err := json.Unmarshal(raw, &card); err != nil {
			lastErr = fmt.Errorf("에이전트 카드를 읽을 수 없습니다 (%s): %w", cu, err)
			continue
		}
		if len(card.SupportedInterfaces) == 0 || card.SupportedInterfaces[0].URL == "" {
			lastErr = fmt.Errorf("카드 %q에 접속 주소가 없습니다", card.Name)
			continue
		}
		return &card, nil
	}
	return nil, fmt.Errorf("에이전트 카드를 받을 수 없습니다 (%s): %w", rawURL, lastErr)
}

func fromDirectory(ctx context.Context, base string, dir Directory) (store.Peer, error) {
	pub, err := dir.JWKS.KeyFor(dir.HubID)
	if err != nil {
		return store.Peer{}, fmt.Errorf("허브 키가 허브 ID(%s)와 맞지 않습니다: %w", dir.HubID, err)
	}
	p := store.Peer{URL: base, HubID: dir.HubID, HubName: dir.Name}
	for _, raw := range dir.Agents {
		if err := identity.VerifyCard(ctx, raw, pub); err != nil {
			return store.Peer{}, err
		}
		a, err := agentOf(raw)
		if err != nil {
			return store.Peer{}, err
		}
		p.Agents = append(p.Agents, a)
	}
	return p, nil
}

func fromCard(ctx context.Context, client *http.Client, base, cardURL string) (store.Peer, error) {
	raw, err := get(ctx, client, cardURL)
	if err != nil {
		return store.Peer{}, fmt.Errorf("에이전트 카드를 받을 수 없습니다 (%s): %w", cardURL, err)
	}
	a, err := agentOf(raw)
	if err != nil {
		return store.Peer{}, err
	}
	p := store.Peer{URL: base, Agents: []store.PeerAgent{a}}
	var card a2a.AgentCard
	_ = json.Unmarshal(raw, &card)
	if len(card.Signatures) == 0 {
		return p, nil
	}
	// A signed card from an Axpace hub: the key comes from that site's own JWKS, and the hub ID
	// is the key's fingerprint, so the signature ties the card to the hub.
	kid := signatureKid(card.Signatures[0])
	origin, _ := url.Parse(cardURL)
	jwksBasePath := ""
	if before, _, ok := strings.Cut(origin.Path, "/a/"); ok && isRelayedHubBasePath(before) {
		jwksBasePath = strings.TrimRight(before, "/")
	}
	origin.Path, origin.RawQuery = jwksBasePath+JWKSPath, ""
	var set identity.JWKS
	if err := getJSON(ctx, client, origin.String(), &set); err != nil {
		return store.Peer{}, fmt.Errorf("서명된 카드인데 허브 키를 받을 수 없습니다: %w", err)
	}
	pub, err := set.KeyFor(kid)
	if err != nil {
		return store.Peer{}, err
	}
	if err := identity.VerifyCard(ctx, raw, pub); err != nil {
		return store.Peer{}, err
	}
	p.HubID = kid
	return p, nil
}

func signatureKid(s a2a.AgentCardSignature) string {
	b, err := base64.RawURLEncoding.DecodeString(s.Protected)
	if err != nil {
		return ""
	}
	var h struct {
		Kid string `json:"kid"`
	}
	_ = json.Unmarshal(b, &h)
	return h.Kid
}

func agentOf(raw json.RawMessage) (store.PeerAgent, error) {
	var card a2a.AgentCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return store.PeerAgent{}, fmt.Errorf("에이전트 카드를 읽을 수 없습니다: %w", err)
	}
	if len(card.SupportedInterfaces) == 0 || card.SupportedInterfaces[0].URL == "" {
		return store.PeerAgent{}, fmt.Errorf("카드 %q에 접속 주소가 없습니다", card.Name)
	}
	return store.PeerAgent{Name: Slug(card.Name), URL: card.SupportedInterfaces[0].URL, Card: raw}, nil
}

var notSlug = regexp.MustCompile(`[^a-z0-9-]+`)

// Slug turns a display name into a name usable in the catalog (peer/agent).
func Slug(s string) string {
	s = notSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	s = strings.Trim(s, "-")
	if len(s) > 63 {
		s = strings.Trim(s[:63], "-")
	}
	if s == "" {
		return "agent"
	}
	return s
}

// DefaultName suggests a catalog name for a peer: the name the hub gives itself, else the first
// part of its host name (kim from kim.example.com).
func DefaultName(p store.Peer) string {
	if p.HubName != "" {
		return Slug(p.HubName)
	}
	if u, err := url.Parse(p.URL); err == nil {
		if id, ok := relayedHubIDFromPath(u.Path); ok {
			short := strings.TrimPrefix(id, "hub:")
			if len(short) > 8 {
				short = short[:8]
			}
			return Slug("hub-" + short)
		}
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return "peer"
	}
	host, _, _ := strings.Cut(u.Hostname(), ".")
	return Slug(host)
}

// Card decodes a stored card.
func Card(a store.PeerAgent) (*a2a.AgentCard, error) {
	var c a2a.AgentCard
	if err := json.Unmarshal(a.Card, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func get(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBody {
		return nil, errors.New("응답이 너무 큽니다")
	}
	return b, nil
}

func getJSON(ctx context.Context, client *http.Client, u string, out any) error {
	b, err := get(ctx, client, u)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// ProducesType reports whether one of the modes covers want (image/png matches image/png, image/*, */*).
func ProducesType(modes []string, want string) bool {
	want = strings.ToLower(want)
	wantMain, _, _ := strings.Cut(want, "/")
	for _, m := range modes {
		m = strings.ToLower(m)
		main, sub, _ := strings.Cut(m, "/")
		if m == want || m == "*/*" || (sub == "*" && main == wantMain) || strings.HasSuffix(want, "/*") && main == wantMain {
			return true
		}
	}
	return false
}

// CardOutputs lists every output type a card declares (default and per skill).
func CardOutputs(c *a2a.AgentCard) []string {
	out := append([]string{}, c.DefaultOutputModes...)
	for _, s := range c.Skills {
		out = append(out, s.OutputModes...)
	}
	return out
}

// Mentions reports whether the text mentions any word of the query (case-insensitive).
// It only orders results: nothing is hidden for not matching.
func Mentions(text, query string) bool {
	text = strings.ToLower(text)
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}
