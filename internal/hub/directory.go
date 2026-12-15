package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/store"
)

// This file connects the hub to the central directory (design §7.5): the hub lists its published
// agents there, and find also looks there, so the user can reach a fitting agent of someone they
// have never exchanged a link with. Choosing such an agent adds its hub to the catalog right
// before sending, after checking that the hub really is the one the directory listed.

// DirectoryStatus is what the hub knows about its directory listing.
type DirectoryStatus struct {
	URL      string `json:"url,omitempty"`
	Unlisted bool   `json:"unlisted,omitempty"`
	// Listed is true when the last registration listed at least one agent.
	Listed       bool      `json:"listed"`
	Agents       int       `json:"agents"`
	RegisteredAt time.Time `json:"registeredAt,omitzero"`
	// Error is why the last registration or search failed.
	Error string `json:"error,omitempty"`
	// Note explains why the hub is not listed, if it isn't.
	Note string `json:"note,omitempty"`
}

// dirHit is an agent found in the directory, remembered so a proposal can name it.
type dirHit struct {
	URL, HubID, HubName string
	Price               int
}

type dirState struct {
	mu        sync.Mutex
	cfg       config.Directory
	status    DirectoryStatus
	wasListed bool
	hits      map[string]dirHit // ref (name/agent) → hub
	kick      chan struct{}
}

func newDirState(cfg config.Directory) *dirState {
	return &dirState{cfg: cfg, hits: map[string]dirHit{}, kick: make(chan struct{}, 1)}
}

func (d *dirState) config() config.Directory {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// SetDirectory switches the directory (config reload). The listing is updated right away.
func (h *Hub) SetDirectory(cfg config.Directory) {
	d := h.dir
	d.mu.Lock()
	old := d.cfg
	oldWasListed := d.wasListed
	d.cfg = cfg
	if old.URL != cfg.URL {
		d.hits = map[string]dirHit{}
		d.status = DirectoryStatus{}
		d.wasListed = false
	}
	d.mu.Unlock()
	if old != cfg {
		if old.URL != "" && old.URL != cfg.URL && h.opts.Key != nil && oldWasListed {
			// Leave the old directory so it doesn't keep showing this hub.
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = h.dirClient(old.URL).Unregister(ctx)
			}()
		}
		h.kickDirectory()
	}
}

// kickDirectory asks Background to update the listing soon (agents published or removed).
func (h *Hub) kickDirectory() {
	select {
	case h.dir.kick <- struct{}{}:
	default:
	}
}

func (h *Hub) dirClient(u string) *directory.Client {
	return &directory.Client{URL: u, Key: h.opts.Key, HTTP: h.opts.HTTPClient, Now: h.opts.Now}
}

// RegisterDirectory lists the hub's published agents in the directory, or takes the hub out when
// it publishes nothing, is unlisted or has no public entrance. The directory fetches the public
// address itself, so the public entrance must be reachable.
func (h *Hub) RegisterDirectory(ctx context.Context) (DirectoryStatus, error) {
	h.dir.mu.Lock()
	cfg := h.dir.cfg
	wasListed := h.dir.wasListed
	h.dir.mu.Unlock()

	st := DirectoryStatus{URL: cfg.URL, Unlisted: cfg.Unlisted}
	if cfg.URL == "" {
		return st, nil
	}
	if h.opts.Key == nil {
		st.Note = "허브 키가 없습니다"
		return h.setDirStatus(st, false), nil
	}
	var (
		err    error
		listed = wasListed
	)
	c := h.dirClient(cfg.URL)
	switch {
	case cfg.Unlisted:
		st.Note = "목록에 올리지 않음 (찾기만 함)"
		if wasListed {
			if err = c.Unregister(ctx); err == nil {
				listed = false
			}
		}
	case !h.PublicEnabled():
		st.Note = "공개 입구가 닫혀 있어 찾기만 합니다 (axpace serve --public <터널 주소>)"
		if wasListed {
			if err = c.Unregister(ctx); err == nil {
				listed = false
			}
		}
	case len(h.publishedSpaces()) == 0:
		st.Note = "공개한 스페이스가 없어 찾기만 합니다 (axpace space publish)"
		if wasListed {
			if err = c.Unregister(ctx); err == nil {
				listed = false
			}
		}
	default:
		var e directory.Entry
		e, err = c.Register(ctx, strings.TrimRight(h.opts.Public.URL, "/"))
		if err == nil {
			st.Agents, st.Listed, st.RegisteredAt = len(e.Agents), len(e.Agents) > 0, h.opts.Now()
			listed = st.Listed
		}
	}
	if err != nil {
		st.Error = err.Error()
	}
	return h.setDirStatus(st, listed), err
}

func (h *Hub) setDirStatus(st DirectoryStatus, listed bool) DirectoryStatus {
	h.dir.mu.Lock()
	defer h.dir.mu.Unlock()
	if st.URL == h.dir.cfg.URL {
		h.dir.status = st
		h.dir.wasListed = listed
	}
	return st
}

// DirectoryInfo reports the directory listing.
func (h *Hub) DirectoryInfo() DirectoryStatus {
	h.dir.mu.Lock()
	defer h.dir.mu.Unlock()
	st := h.dir.status
	st.URL, st.Unlisted = h.dir.cfg.URL, h.dir.cfg.Unlisted
	return st
}

// directoryLoop keeps the listing fresh: right away, after changes, and every RegisterEvery.
// A failed registration is retried sooner.
func (h *Hub) directoryLoop(ctx context.Context) {
	every := h.opts.RegisterEvery
	if every <= 0 {
		every = directory.RegisterEvery
	}
	h.kickDirectory()
	t := time.NewTimer(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.dir.kick:
		case <-t.C:
		}
		next := every
		if h.dir.config().URL != "" {
			rctx, cancel := context.WithTimeout(ctx, time.Minute)
			if _, err := h.RegisterDirectory(rctx); err != nil {
				h.log.Warn("디렉터리 등록 실패", "directory", h.dir.config().URL, "err", err)
				next = min(every, 5*time.Minute)
			} else if st := h.DirectoryInfo(); st.Listed {
				h.log.Info("디렉터리에 올렸습니다", "directory", st.URL, "agents", st.Agents)
			}
			cancel()
		}
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(next)
	}
}

// searchDirectory finds agents in the directory and gives them refs the user can pick. A hub the
// catalog already knows keeps its catalog name; others get a name from the hub's own name.
func (h *Hub) searchDirectory(ctx context.Context, query, output string) ([]Candidate, error) {
	cfg := h.dir.config()
	if cfg.URL == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := h.dirClient(cfg.URL).Search(ctx, query, output)
	if err != nil {
		return nil, err
	}
	peers, err := h.opts.DB.Peers(ctx)
	if err != nil {
		return nil, err
	}
	byHub := map[string]store.Peer{}
	taken := map[string]string{} // catalog name → hub ID
	for _, p := range peers {
		taken[p.Name] = p.HubID
		if p.HubID != "" {
			byHub[p.HubID] = p
		}
	}
	var out []Candidate
	hits := map[string]dirHit{}
	for _, r := range res {
		if r.HubID == "" || r.HubID == h.opts.HubID {
			continue
		}
		if blocked, _ := h.opts.DB.Blocked(ctx, r.HubID); blocked {
			continue
		}
		var card a2a.AgentCard
		if json.Unmarshal(r.Card, &card) != nil {
			continue
		}
		name := ""
		if p, ok := byHub[r.HubID]; ok {
			if _, _, err := h.opts.DB.PeerAgent(ctx, p.Name+"/"+r.Agent); err == nil && p.Error == "" {
				continue // already a catalog candidate
			}
			name = p.Name
		} else {
			name = dirName(r, taken)
		}
		ref := name + "/" + r.Agent
		c := cardCandidate(ref, &card)
		c.HubID, c.Signed, c.Source, c.Hub = r.HubID, true, SourceDirectory, r.HubURL
		if r.Reputation != nil {
			c.GlobalGood, c.GlobalBad = r.Reputation.Good, r.Reputation.Bad
		}
		out = append(out, c)
		hits[ref] = dirHit{URL: r.HubURL, HubID: r.HubID, HubName: r.HubName, Price: c.Price}
	}
	h.dir.mu.Lock()
	if h.dir.cfg.URL == cfg.URL {
		for k, v := range hits {
			h.dir.hits[k] = v
		}
	}
	h.dir.mu.Unlock()
	return out, nil
}

// dirName names a hub found in the directory, avoiding names the catalog uses for other hubs.
// The suffix comes from the hub ID, so the same hub gets the same name every time.
func dirName(r directory.Result, taken map[string]string) string {
	name := catalog.DefaultName(store.Peer{URL: r.HubURL, HubName: r.HubName})
	if id, used := taken[name]; used && id != r.HubID {
		name += "-" + strings.TrimPrefix(r.HubID, "hub:")[:6]
	}
	return name
}

// directoryHit returns the hub of an agent found in the directory earlier.
func (h *Hub) directoryHit(ref string) (dirHit, bool) {
	h.dir.mu.Lock()
	defer h.dir.mu.Unlock()
	hit, ok := h.dir.hits[ref]
	return hit, ok
}

// adoptFromDirectory adds the hub of a directory candidate to the catalog, right before sending to
// it. The hub must still have the ID the directory listed: the directory can only point the way,
// the hub key decides who it is.
func (h *Hub) adoptFromDirectory(ctx context.Context, ref, hubURL, hubID string) error {
	name, agentName, _ := strings.Cut(ref, "/")
	p, err := catalog.Fetch(ctx, h.opts.HTTPClient, hubURL)
	if err != nil {
		return fmt.Errorf("디렉터리에서 찾은 허브에 연결할 수 없습니다: %w", err)
	}
	if p.HubID != hubID {
		return fmt.Errorf("디렉터리에 적힌 허브(%s)와 실제 주소의 허브(%s)가 다릅니다. 보내지 않았습니다", hubID, orNone(p.HubID))
	}
	// The same hub at a new address (a new tunnel): move the catalog entry, keeping its name.
	if old, err := h.opts.DB.Peer(ctx, name); err == nil && old.URL != p.URL {
		if old.HubID != hubID {
			return fmt.Errorf("이름 %s는 이미 다른 허브에 쓰였습니다", name)
		}
		if err := h.opts.DB.RemovePeer(ctx, name); err != nil {
			return err
		}
		h.forgetPeer(name)
	}
	if _, err := h.addFetched(ctx, p, name); err != nil {
		return err
	}
	if _, _, err := h.opts.DB.PeerAgent(ctx, ref); err != nil {
		return fmt.Errorf("%s 허브에 %s 에이전트가 더 이상 없습니다", name, agentName)
	}
	h.log.Info("디렉터리에서 찾은 허브를 목록에 추가했습니다", "peer", name, "hub", hubID, "url", p.URL)
	return nil
}

func (h *Hub) handleDirStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.DirectoryInfo())
}

func (h *Hub) handleDirectoryRegister(w http.ResponseWriter, r *http.Request) {
	st, err := h.RegisterDirectory(r.Context())
	if err != nil && !errors.Is(err, context.Canceled) {
		writeJSON(w, http.StatusBadGateway, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
