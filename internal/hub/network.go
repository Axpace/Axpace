package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/store"
)

// This file is the user's side of the peer network: the catalog of other people's agents, finding
// candidates, the confirmation step before anything is sent (proposals), and the admin API the CLI
// and the MCP tools use for all of that.

// MaxAttachBytes caps the files attached to one request.
const MaxAttachBytes = 20 << 20

func (h *Hub) networkRoutes() {
	m := h.mux
	m.HandleFunc("GET /axpace/api/peers", h.handlePeers)
	m.HandleFunc("POST /axpace/api/peers", h.handleAddPeer)
	m.HandleFunc("POST /axpace/api/peers/refresh", h.handleRefreshPeers)
	m.HandleFunc("DELETE /axpace/api/peers/{name}", h.handleRemovePeer)
	m.HandleFunc("GET /axpace/api/blocks", h.handleBlocks)
	m.HandleFunc("POST /axpace/api/blocks", h.handleBlock)
	m.HandleFunc("DELETE /axpace/api/blocks/{hub}", h.handleUnblock)
	m.HandleFunc("GET /axpace/api/find", h.handleFind)
	m.HandleFunc("GET /axpace/api/proposals", h.handleProposals)
	m.HandleFunc("POST /axpace/api/proposals", h.handlePropose)
	m.HandleFunc("GET /axpace/api/proposals/{id}", h.handleProposal)
	m.HandleFunc("POST /axpace/api/proposals/{id}/choose", h.handleChoose)
	m.HandleFunc("POST /axpace/api/proposals/{id}/cancel", h.handleCancelProposal)
	m.HandleFunc("GET /axpace/api/approvals", h.handleApprovals)
	m.HandleFunc("POST /axpace/api/approvals/{task}/{action}", h.handleDecide)
	m.HandleFunc("POST /axpace/api/rate", h.handleRate)
	m.HandleFunc("GET /axpace/api/directory", h.handleDirStatus)
	m.HandleFunc("POST /axpace/api/directory/register", h.handleDirectoryRegister)
}

// --- other people's agents on the socket: /p/<peer>/<agent> ---

func (h *Hub) routePeer(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/p/")
	peer, rest, _ := strings.Cut(rest, "/")
	name, tail, _ := strings.Cut(rest, "/")
	ref := peer + "/" + name
	a, err := h.peerAgent(r.Context(), ref)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if (tail == "" && !strings.HasSuffix(r.URL.Path, "/")) || "/"+tail == a2asrv.WellKnownAgentCardPath {
		writeJSON(w, http.StatusOK, a.card)
		return
	}
	a.restH.ServeHTTP(w, r)
}

// peerAgent returns the stand-in (proxy) of another person's space, building it on first use.
func (h *Hub) peerAgent(ctx context.Context, ref string) (*space, error) {
	h.pmu.Lock()
	a, ok := h.peers[ref]
	h.pmu.Unlock()
	if ok {
		return a, nil
	}
	if h.opts.Key == nil {
		return nil, errors.New("허브 키가 없어 다른 사람의 스페이스를 쓸 수 없습니다")
	}
	peer, pa, err := h.opts.DB.PeerAgent(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	card, err := catalog.Card(pa)
	if err != nil {
		return nil, err
	}
	signed := peer.HubID != ""
	proxy := &executor.Proxy{
		Ref:     ref,
		Links:   h.opts.DB,
		Push:    h.push,
		CanPush: func() bool { return card.Capabilities.PushNotifications },
		Dial: func(ctx context.Context, sub string) (executor.RemoteClient, error) {
			opts := []a2aclient.FactoryOption{
				a2aclient.WithRESTTransport(h.opts.HTTPClient),
				a2aclient.WithJSONRPCTransport(h.opts.HTTPClient),
			}
			if signed {
				opts = append(opts, a2aclient.WithCallInterceptors(&hubSigner{hub: h, sub: sub}))
			}
			return a2aclient.NewFromCard(ctx, card, opts...)
		},
		FilesDir: h.opts.FilesDir,
		PollMin:  h.opts.PollMin,
		PollMax:  h.opts.PollMax,
		OnComplete: func(cctx context.Context, localTaskID a2a.TaskID, remote *a2a.Task) {
			h.handleRemoteComplete(cctx, localTaskID, ref, remote)
		},
		OnTerminal: func(cctx context.Context, localTaskID a2a.TaskID, holdID string, state a2a.TaskState, reason string) {
			if holdID == "" {
				return
			}
			if reason == "" {
				reason = string(state)
			}
			h.releaseHoldID(cctx, holdID, reason)
		},
		Logger: h.log.With("peer", ref),
	}
	ts := h.opts.DB.Tasks(ref)
	rh := a2asrv.NewHandler(proxy,
		a2asrv.WithTaskStore(ts),
		a2asrv.WithLogger(h.log.With("peer", ref)),
		a2asrv.WithCallInterceptors(&callerInterceptor{hub: h, space: ref, peer: true}),
	)
	rest := http.StripPrefix("/p/"+ref, a2asrv.NewRESTHandler(rh))
	a = &space{card: card, store: ts, exec: proxy, rest: rest, restH: h.authenticate(rest), peer: ref}
	h.pmu.Lock()
	if old, ok := h.peers[ref]; ok {
		a = old
	} else {
		h.peers[ref] = a
	}
	h.pmu.Unlock()
	return a, nil
}

// forgetPeer drops cached stand-ins of a peer's agents after the catalog changed.
func (h *Hub) forgetPeer(name string) {
	h.pmu.Lock()
	defer h.pmu.Unlock()
	for ref := range h.peers {
		if strings.HasPrefix(ref, name+"/") {
			delete(h.peers, ref)
		}
	}
}

// hubSigner puts a fresh hub-signed token on every request to another hub (design §7.2).
type hubSigner struct {
	hub *Hub
	sub string
}

func (s *hubSigner) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	tok, err := identity.SignToken(s.hub.opts.Key, strings.TrimRight(req.BaseURL, "/"), s.sub, s.hub.opts.Now())
	if err != nil {
		return ctx, nil, err
	}
	req.ServiceParams.Append("Authorization", "Bearer "+tok)
	return ctx, nil, nil
}

func (s *hubSigner) After(context.Context, *a2aclient.Response) error { return nil }

// spendProposal lets a request through to another person's agent only with a proposal the user
// confirmed for exactly that agent (and, for an answer, that task). Each proposal works once.
func (h *Hub) spendProposal(ctx context.Context, ref string, m *a2a.Message) error {
	id, _ := m.Metadata[executor.MetaProposal].(string)
	if id == "" {
		return fmt.Errorf("다른 사람의 에이전트(%s)에게는 사용자 확인 없이 보낼 수 없습니다. axpace send 또는 propose_recipients로 보내고 axpace inbox에서 확인하세요: %w", ref, a2a.ErrUnauthenticated)
	}
	p, err := h.opts.DB.Proposal(ctx, id)
	if err != nil {
		return fmt.Errorf("%v: %w", err, a2a.ErrUnauthenticated)
	}
	ok := p.Status == store.ProposalSent && p.Chosen == ref && p.TaskID == "" && p.ReplyTo == string(m.TaskID)
	h.usedMu.Lock()
	if ok && h.used[id] {
		ok = false
	}
	if ok {
		h.used[id] = true
	}
	h.usedMu.Unlock()
	if !ok {
		return fmt.Errorf("이 확인(%s)으로는 %s에게 보낼 수 없습니다: %w", id, ref, a2a.ErrUnauthenticated)
	}
	peer, _, err := h.opts.DB.PeerAgent(ctx, ref)
	if err != nil {
		return err
	}
	if peer.HubID != "" {
		if blocked, _ := h.opts.DB.Blocked(ctx, peer.HubID); blocked {
			return fmt.Errorf("차단한 허브입니다 (%s): %w", peer.HubID, a2a.ErrUnauthenticated)
		}
	}
	return nil
}

// --- catalog API ---

// AddPeerRequest is the body of POST /axpace/api/peers.
type AddPeerRequest struct {
	URL  string `json:"url"`
	Name string `json:"name,omitempty"`
}

// AddPeer fetches the agents at url, checks their signatures and adds them to the catalog.
func (h *Hub) AddPeer(ctx context.Context, url, name string) (store.Peer, error) {
	p, err := catalog.Fetch(ctx, h.opts.HTTPClient, url)
	if err != nil {
		return store.Peer{}, err
	}
	return h.addFetched(ctx, p, name)
}

// addFetched adds a fetched hub to the catalog under name (empty: a name from the hub).
func (h *Hub) addFetched(ctx context.Context, p store.Peer, name string) (store.Peer, error) {
	if p.HubID != "" && p.HubID == h.opts.HubID {
		return store.Peer{}, errors.New("내 허브입니다")
	}
	if p.HubID != "" {
		if blocked, _ := h.opts.DB.Blocked(ctx, p.HubID); blocked {
			return store.Peer{}, fmt.Errorf("차단한 허브입니다 (%s). 먼저 axpace peer unblock", p.HubID)
		}
	}
	if len(p.Agents) == 0 {
		return store.Peer{}, errors.New("공개된 에이전트가 없습니다")
	}
	// Like SSH known_hosts: an address keeps the hub ID it had when first added.
	if old, err := h.opts.DB.PeerByURL(ctx, p.URL); err == nil {
		if old.HubID != p.HubID {
			return store.Peer{}, fmt.Errorf("주의: %s의 허브 키가 바뀌었습니다 (전: %s, 지금: %s). 다른 사람일 수 있습니다. 확실하면 axpace peer rm %s 후 다시 추가하세요",
				p.URL, orNone(old.HubID), orNone(p.HubID), old.Name)
		}
		if name == "" {
			name = old.Name
		}
		p.AddedAt = old.AddedAt
	}
	if name == "" {
		name = catalog.DefaultName(p)
	}
	if err := validatePeerName(name); err != nil {
		return store.Peer{}, err
	}
	if old, err := h.opts.DB.Peer(ctx, name); err == nil && old.URL != p.URL {
		return store.Peer{}, fmt.Errorf("이름 %s는 이미 %s에 쓰였습니다. --name으로 다른 이름을 주세요", name, old.URL)
	}
	p.Name = name
	for i := range p.Agents {
		p.Agents[i].Peer = name
	}
	if err := h.opts.DB.PutPeer(ctx, p); err != nil {
		return store.Peer{}, err
	}
	h.forgetPeer(name)
	return h.opts.DB.Peer(ctx, name)
}

func validatePeerName(name string) error {
	if strings.Contains(name, "/") {
		return fmt.Errorf("피어 이름에 '/'를 쓸 수 없습니다: %s", name)
	}
	return config.ValidatePeerName(name)
}

func orNone(s string) string {
	if s == "" {
		return "서명 없음"
	}
	return s
}

// RefreshPeers fetches every peer again; a peer whose key changed is marked with an error and left as it was.
func (h *Hub) RefreshPeers(ctx context.Context) []store.Peer {
	peers, err := h.opts.DB.Peers(ctx)
	if err != nil {
		h.log.Warn("카탈로그를 읽지 못했습니다", "err", err)
		return nil
	}
	for _, old := range peers {
		p, err := catalog.Fetch(ctx, h.opts.HTTPClient, old.URL)
		switch {
		case err != nil:
			_ = h.opts.DB.SetPeerError(ctx, old.Name, err.Error())
		case p.HubID != old.HubID:
			_ = h.opts.DB.SetPeerError(ctx, old.Name, fmt.Sprintf("허브 키가 바뀌었습니다 (전: %s, 지금: %s)", orNone(old.HubID), orNone(p.HubID)))
		default:
			p.Name, p.AddedAt = old.Name, old.AddedAt
			for i := range p.Agents {
				p.Agents[i].Peer = old.Name
			}
			if err := h.opts.DB.PutPeer(ctx, p); err != nil {
				_ = h.opts.DB.SetPeerError(ctx, old.Name, err.Error())
			}
		}
		h.forgetPeer(old.Name)
	}
	out, _ := h.opts.DB.Peers(ctx)
	return out
}

// Background runs periodic work (catalog refresh, directory listing, recovered peer polling) until ctx ends.
func (h *Hub) Background(ctx context.Context) {
	go h.directoryLoop(ctx)
	h.startRecoveredPeers(ctx)
	every := h.opts.RefreshEvery
	if every == 0 {
		every = 6 * time.Hour
	}
	if every < 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.RefreshPeers(ctx)
		}
	}
}

func (h *Hub) handlePeers(w http.ResponseWriter, r *http.Request) {
	peers, err := h.opts.DB.Peers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if peers == nil {
		peers = []store.Peer{}
	}
	writeJSON(w, http.StatusOK, peers)
}

func (h *Hub) handleAddPeer(w http.ResponseWriter, r *http.Request) {
	var req AddPeerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := h.AddPeer(r.Context(), req.URL, req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Hub) handleRefreshPeers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.RefreshPeers(r.Context()))
}

func (h *Hub) handleRemovePeer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.opts.DB.RemovePeer(r.Context(), name); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	h.forgetPeer(name)
	writeJSON(w, http.StatusOK, map[string]string{"removed": name})
}

func (h *Hub) handleBlocks(w http.ResponseWriter, r *http.Request) {
	b, err := h.opts.DB.BlockedHubs(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (h *Hub) handleBlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubID string `json:"hubId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !strings.HasPrefix(req.HubID, "hub:") {
		writeErr(w, http.StatusBadRequest, errors.New("허브 ID(hub:...)가 필요합니다"))
		return
	}
	if err := h.opts.DB.Block(r.Context(), req.HubID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"blocked": req.HubID})
}

func (h *Hub) handleUnblock(w http.ResponseWriter, r *http.Request) {
	if err := h.opts.DB.Unblock(r.Context(), r.PathValue("hub")); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"unblocked": r.PathValue("hub")})
}

// --- find ---

// Candidate describes an agent the user could send a request to. There is no score: the calling
// agent judges which fits best, and the user picks (design §4.2).
type Candidate struct {
	// Agent is what to pass as recipient: a name of the user's agent, or peer/agent.
	Agent string `json:"agent"`
	// Source is where the candidate was found: mine, catalog (axpace peer add) or directory.
	Source string `json:"source"`
	// Hub is the address of a directory candidate's hub (added to the catalog when chosen).
	Hub         string   `json:"hub,omitempty"`
	Mine        bool     `json:"mine,omitempty"`
	HubID       string   `json:"hubId,omitempty"`
	Signed      bool     `json:"signed"`
	Description string   `json:"description"`
	Skills      []Skill  `json:"skills,omitempty"`
	Input       []string `json:"inputModes,omitempty"`
	Output      []string `json:"outputModes,omitempty"`
	// Good and Bad count the user's earlier ratings of this agent's results.
	Good int `json:"good,omitempty"`
	Bad  int `json:"bad,omitempty"`
	// GlobalGood and GlobalBad count aggregated ratings from the central directory.
	GlobalGood int `json:"globalGood,omitempty"`
	GlobalBad  int `json:"globalBad,omitempty"`
	// Price is the credit price declared on the card's credits extension (0 = free).
	Price int `json:"price,omitempty"`
}

// Skill is a skill from an agent card.
type Skill struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

// Where a candidate was found.
const (
	SourceMine      = "mine"
	SourceCatalog   = "catalog"
	SourceDirectory = "directory"
)

// FindResult is the answer of GET /axpace/api/find.
type FindResult struct {
	Candidates []Candidate `json:"candidates"`
	// Directory is the directory searched, if any; DirectoryError why it failed.
	Directory      string `json:"directory,omitempty"`
	DirectoryError string `json:"directoryError,omitempty"`
}

// MaxCandidates caps a find result.
const MaxCandidates = 30

// Find lists candidates for a request: the user's agents (except `exclude`) and catalog agents that
// can produce `output` (if given), are reachable and not blocked. Agents whose card mentions words
// of the query come first; nothing is scored or hidden for not matching.
func (h *Hub) Find(ctx context.Context, query, output, exclude string) (FindResult, error) {
	res := FindResult{Directory: h.dir.config().URL}
	ratings, err := h.opts.DB.Ratings(ctx)
	if err != nil {
		return res, err
	}
	var all []Candidate
	for _, n := range h.names() {
		s, ok := h.space(n)
		if !ok || n == exclude {
			continue
		}
		c := cardCandidate(n, s.card)
		c.Mine, c.Signed, c.Source = true, true, SourceMine
		all = append(all, c)
	}
	peers, err := h.opts.DB.Peers(ctx)
	if err != nil {
		return res, err
	}
	for _, p := range peers {
		if p.Blocked || p.Error != "" {
			continue
		}
		for _, pa := range p.Agents {
			card, err := catalog.Card(pa)
			if err != nil {
				continue
			}
			c := cardCandidate(pa.Ref(), card)
			c.HubID, c.Signed, c.Source = p.HubID, p.HubID != "", SourceCatalog
			all = append(all, c)
		}
	}
	// The directory finds hubs without a link; its candidates are filtered by output there.
	dir, err := h.searchDirectory(ctx, query, output)
	if err != nil {
		res.DirectoryError = err.Error()
		h.log.Warn("디렉터리 검색 실패", "directory", res.Directory, "err", err)
	}
	all = append(all, dir...)
	var globalReps map[string]directory.Reputation
	if dirURL := h.dir.config().URL; dirURL != "" {
		hubSeen := map[string]bool{}
		var hubIDs []string
		for _, c := range all {
			if c.HubID != "" && !hubSeen[c.HubID] {
				hubSeen[c.HubID] = true
				hubIDs = append(hubIDs, c.HubID)
			}
		}
		if len(hubIDs) > 0 {
			rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
			globalReps, _ = h.dirClient(dirURL).Reputations(rctx, hubIDs...)
			rcancel()
		}
	}
	var out []Candidate
	for _, c := range all {
		if output != "" && !catalog.ProducesType(c.Output, output) {
			continue
		}
		r := ratings[c.Agent]
		c.Good, c.Bad = r[0], r[1]
		if c.HubID != "" && c.GlobalGood == 0 && c.GlobalBad == 0 && globalReps != nil {
			if _, slug, ok := strings.Cut(c.Agent, "/"); ok {
				if rep, found := globalReps[c.HubID+"/"+slug]; found {
					c.GlobalGood, c.GlobalBad = rep.Good, rep.Bad
				}
			}
		}
		out = append(out, c)
	}
	words := strings.Fields(strings.ToLower(query))
	hits := func(c Candidate) bool {
		b, _ := json.Marshal(c)
		text := strings.ToLower(string(b))
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	sort.SliceStable(out, func(i, j int) bool { return hits(out[i]) && !hits(out[j]) })
	if len(out) > MaxCandidates {
		out = out[:MaxCandidates]
	}
	if out == nil {
		out = []Candidate{}
	}
	res.Candidates = out
	return res, nil
}

func cardCandidate(ref string, card *a2a.AgentCard) Candidate {
	c := Candidate{Agent: ref, Description: card.Description, Input: card.DefaultInputModes, Output: card.DefaultOutputModes, Price: cardPrice(card)}
	for _, s := range card.Skills {
		c.Skills = append(c.Skills, Skill{Name: s.Name, Description: s.Description, Tags: s.Tags, Examples: s.Examples})
		c.Output = append(c.Output, s.OutputModes...)
	}
	return c
}

func (h *Hub) handleFind(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := h.Find(r.Context(), q.Get("q"), q.Get("output"), q.Get("exclude"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// --- proposals: confirm before anything goes to another person ---

// ProposeRequest is the body of POST /axpace/api/proposals.
type ProposeRequest struct {
	// From is the proposing agent (empty: the user).
	From        string            `json:"from,omitempty"`
	FromContext string            `json:"fromContext,omitempty"`
	Candidates  []store.Candidate `json:"candidates"`
	Text        string            `json:"text"`
	Files       []string          `json:"files,omitempty"`
	ContextID   string            `json:"contextId,omitempty"`
	ReplyTo     string            `json:"replyTo,omitempty"`
}

// Propose records an outgoing request waiting for the user's choice and confirmation.
func (h *Hub) Propose(ctx context.Context, req ProposeRequest) (*store.Proposal, error) {
	if strings.TrimSpace(req.Text) == "" {
		return nil, errors.New("보낼 내용(text)이 비어 있습니다")
	}
	if req.ReplyTo != "" {
		at, err := h.opts.DB.Get(ctx, a2a.TaskID(req.ReplyTo))
		if err != nil {
			return nil, fmt.Errorf("작업 %s이 없습니다", req.ReplyTo)
		}
		if !IsPeerRef(at.Agent) {
			return nil, fmt.Errorf("작업 %s은 다른 사람의 에이전트 작업이 아닙니다", req.ReplyTo)
		}
		req.Candidates = []store.Candidate{{Agent: at.Agent, Reason: "질문에 대한 답"}}
	}
	if len(req.Candidates) == 0 {
		return nil, errors.New("받을 후보(candidates)가 하나 이상 필요합니다")
	}
	maxSpend := 0
	for i, c := range req.Candidates {
		req.Candidates[i].URL, req.Candidates[i].HubID, req.Candidates[i].Price = "", "", 0
		if _, pa, err := h.opts.DB.PeerAgent(ctx, c.Agent); err == nil {
			if card, cerr := catalog.Card(pa); cerr == nil {
				req.Candidates[i].Price = cardPrice(card)
				maxSpend = max(maxSpend, req.Candidates[i].Price)
			}
			continue
		}
		// Found in the directory: remember its hub and quoted price so choosing it can verify the price.
		hit, ok := h.directoryHit(c.Agent)
		if !ok {
			return nil, fmt.Errorf("후보 %s: 모르는 스페이스입니다 (find_spaces / axpace find로 먼저 찾으세요)", c.Agent)
		}
		req.Candidates[i].URL, req.Candidates[i].HubID, req.Candidates[i].Price = hit.URL, hit.HubID, hit.Price
		maxSpend = max(maxSpend, hit.Price)
	}
	var total int64
	for i, f := range req.Files {
		if !filepath.IsAbs(f) {
			return nil, fmt.Errorf("파일 경로는 절대 경로여야 합니다: %s", f)
		}
		fi, err := os.Stat(f)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("파일을 읽을 수 없습니다: %s", f)
		}
		total += fi.Size()
		req.Files[i] = filepath.Clean(f)
	}
	if total > MaxAttachBytes {
		return nil, fmt.Errorf("첨부 파일이 너무 큽니다 (%d MB까지)", MaxAttachBytes>>20)
	}
	p := &store.Proposal{
		ID: newID(), From: req.From, FromContext: req.FromContext, Candidates: req.Candidates, MaxSpend: maxSpend,
		Text: req.Text, Files: req.Files, ContextID: req.ContextID, ReplyTo: req.ReplyTo, Status: store.ProposalPending,
	}
	if err := h.opts.DB.PutProposal(ctx, p); err != nil {
		return nil, err
	}
	h.log.Info("보내기 전 확인을 기다립니다", "proposal", p.ID, "from", p.From, "candidates", len(p.Candidates))
	return p, nil
}

// Choose sends a pending proposal to the recipient the user picked: a 1-based candidate number or
// any peer/agent from the catalog.
func (h *Hub) Choose(ctx context.Context, id, choice string) (*store.Proposal, *a2a.Task, error) {
	p, err := h.opts.DB.Proposal(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if p.Status != store.ProposalPending {
		return p, nil, fmt.Errorf("이미 처리된 확인 요청입니다 (%s)", p.Status)
	}
	target := choice
	var picked store.Candidate
	if n, err := strconv.Atoi(choice); err == nil {
		if n < 1 || n > len(p.Candidates) {
			return p, nil, fmt.Errorf("후보 번호는 1부터 %d까지입니다", len(p.Candidates))
		}
		picked = p.Candidates[n-1]
		target = picked.Agent
	} else {
		for _, c := range p.Candidates {
			if c.Agent == target {
				picked = c
			}
		}
	}
	if p.ReplyTo != "" && target != p.Candidates[0].Agent {
		return p, nil, errors.New("질문에 대한 답은 그 작업의 에이전트에게만 보낼 수 있습니다")
	}
	if _, _, err := h.opts.DB.PeerAgent(ctx, target); err != nil {
		// A candidate found in the directory: add its hub to the catalog now, the user chose it.
		if picked.URL == "" {
			if hit, ok := h.directoryHit(target); ok {
				picked = store.Candidate{Agent: target, URL: hit.URL, HubID: hit.HubID}
			}
		}
		if picked.URL == "" || picked.HubID == "" {
			return p, nil, fmt.Errorf("%s: %w", target, err)
		}
		if err := h.adoptFromDirectory(ctx, target, picked.URL, picked.HubID); err != nil {
			return p, nil, err
		}
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(p.Text))
	for _, f := range p.Files {
		b, err := os.ReadFile(f)
		if err != nil {
			return p, nil, fmt.Errorf("첨부 파일: %w", err)
		}
		part := a2a.NewRawPart(b)
		part.Filename = filepath.Base(f)
		part.MediaType = mime.TypeByExtension(filepath.Ext(f))
		if part.MediaType == "" {
			part.MediaType = "application/octet-stream"
		}
		msg.Parts = append(msg.Parts, part)
	}
	if p.ReplyTo != "" {
		at, err := h.opts.DB.Get(ctx, a2a.TaskID(p.ReplyTo))
		if err != nil {
			return p, nil, err
		}
		if at.Task.Status.State != a2a.TaskStateInputRequired {
			return p, nil, fmt.Errorf("작업이 답을 기다리지 않습니다 (%s)", at.Task.Status.State)
		}
		msg.TaskID, msg.ContextID = at.Task.ID, at.Task.ContextID
	} else {
		msg.ContextID = p.ContextID
	}
	approvedPrice := picked.Price
	if picked.Agent == "" {
		approvedPrice = p.MaxSpend
	}
	var (
		declaredPrice int
		peer          store.Peer
		pa            store.PeerAgent
		peerCard      *a2a.AgentCard
		hasPeer       bool
	)
	if pPeer, pAgent, perr := h.opts.DB.PeerAgent(ctx, target); perr == nil && p.ReplyTo == "" {
		peer, pa, hasPeer = pPeer, pAgent, true
		if card, cerr := catalog.Card(pa); cerr == nil {
			peerCard = card
			declaredPrice = cardPrice(card)
		}
	}
	if p.ReplyTo == "" && declaredPrice > approvedPrice {
		return p, nil, fmt.Errorf("%s의 현재 가격(%d 크레딧)이 확인 당시 가격(%d 크레딧)보다 높아 보내지 않았습니다", target, declaredPrice, approvedPrice)
	}
	var holdID string
	if p.ReplyTo == "" && declaredPrice > 0 {
		if !hasPeer || !identity.ValidHubID(peer.HubID) {
			return p, nil, fmt.Errorf("%s는 유료 스페이스(%d 크레딧)지만 서명된 허브 ID가 없어 에스크로 홀드를 만들 수 없습니다", target, declaredPrice)
		}
		lc, lerr := h.ledgerClient()
		if lerr != nil {
			return p, nil, fmt.Errorf("유료 스페이스(%d 크레딧)에 요청하려면 중앙 원장을 설정하세요: %w", declaredPrice, lerr)
		}
		if peerLedger := cardLedgerURL(peerCard); peerLedger != "" && peerLedger != h.ledgerURL() {
			return p, nil, fmt.Errorf("%s의 크레딧 원장(%s)이 내 원장(%s)과 다릅니다", target, peerLedger, h.ledgerURL())
		}
		ttlSeconds := int64(24 * 3600)
		if cardApproval(peerCard) == config.ApproveManual {
			ttlSeconds = 72 * 3600
		}
		hold, herr := lc.CreateHold(ctx, ledger.CreateHoldRequest{
			ProviderHub: peer.HubID,
			Space:       pa.Name,
			Amount:      int64(declaredPrice),
			TTLSeconds:  ttlSeconds,
		})
		if herr != nil {
			return p, nil, herr
		}
		holdID = hold.HoldID
	}
	msg.SetMeta(executor.MetaProposal, p.ID)
	if declaredPrice > 0 {
		msg.SetMeta(executor.MetaCredits, declaredPrice)
		if holdID != "" {
			msg.SetMeta(executor.MetaHoldID, holdID)
		}
	}
	if p, err = h.opts.DB.ClaimProposal(ctx, id, target); err != nil {
		if holdID != "" {
			h.releaseHoldID(ctx, holdID, "proposal claim failed")
		}
		return nil, nil, err
	}

	as := Identity{Space: p.From, Context: p.FromContext}
	if _, ok := h.space(p.From); !ok {
		as = Identity{}
	}
	fail := func(err error) (*store.Proposal, *a2a.Task, error) {
		if holdID != "" {
			h.releaseHoldID(ctx, holdID, err.Error())
		}
		p.Status, p.Error = store.ProposalFailed, err.Error()
		_ = h.opts.DB.PutProposal(context.WithoutCancel(ctx), p)
		return p, nil, err
	}
	c, err := NewClient(ctx, h.opts.Socket, target, as)
	if err != nil {
		return fail(err)
	}
	defer c.Destroy()
	res, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return fail(err)
	}
	t, ok := res.(*a2a.Task)
	if !ok {
		return fail(fmt.Errorf("예상하지 못한 응답 %T", res))
	}
	p.TaskID = string(t.ID)
	if err := h.opts.DB.PutProposal(ctx, p); err != nil {
		return p, t, err
	}
	if peer, _, err := h.opts.DB.PeerAgent(ctx, target); err == nil && p.ReplyTo == "" {
		_ = h.opts.DB.Record(ctx, string(t.ID), store.LedgerOut, peer.HubID, target, declaredPrice)
	}
	h.log.Info("확인한 요청을 보냈습니다", "proposal", p.ID, "to", target, "task", t.ID)
	return p, t, nil
}

func (h *Hub) handlePropose(w http.ResponseWriter, r *http.Request) {
	var req ProposeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := h.Propose(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Hub) handleProposals(w http.ResponseWriter, r *http.Request) {
	ps, err := h.opts.DB.Proposals(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func (h *Hub) handleProposal(w http.ResponseWriter, r *http.Request) {
	p, err := h.opts.DB.Proposal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// ChooseResult is the answer of POST /axpace/api/proposals/{id}/choose.
type ChooseResult struct {
	Proposal *store.Proposal `json:"proposal"`
	Task     *a2a.Task       `json:"task,omitempty"`
}

func (h *Hub) handleChoose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Choice string `json:"choice"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, t, err := h.Choose(r.Context(), r.PathValue("id"), req.Choice)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, ChooseResult{Proposal: p, Task: t})
}

func (h *Hub) handleCancelProposal(w http.ResponseWriter, r *http.Request) {
	p, err := h.opts.DB.Proposal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if p.Status != store.ProposalPending {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("이미 처리된 확인 요청입니다 (%s)", p.Status))
		return
	}
	p.Status = store.ProposalCanceled
	if err := h.opts.DB.PutProposal(r.Context(), p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// --- incoming approvals ---

// PendingRequest is a request from another person waiting for approval.
type PendingRequest struct {
	store.Approval
	Text  string   `json:"text"`
	Files []string `json:"files,omitempty"`
}

func (h *Hub) handleApprovals(w http.ResponseWriter, r *http.Request) {
	list, err := h.opts.DB.PendingApprovals(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]PendingRequest, 0, len(list))
	for _, ap := range list {
		pr := PendingRequest{Approval: ap}
		if at, err := h.opts.DB.Get(r.Context(), a2a.TaskID(ap.TaskID)); err == nil && len(at.Task.History) > 0 {
			pr.Text = executor.TextOf(at.Task.History[0])
			for _, part := range at.Task.History[0].Parts {
				if part.Filename != "" {
					pr.Files = append(pr.Files, part.Filename)
				}
			}
		}
		out = append(out, pr)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleDecide(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var approve bool
	switch r.PathValue("action") {
	case "approve":
		approve = true
	case "reject":
	default:
		http.NotFound(w, r)
		return
	}
	if err := h.Decide(r.Context(), a2a.TaskID(r.PathValue("task")), approve, req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": r.PathValue("task"), "approved": approve})
}

func (h *Hub) handleRate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Task   string `json:"task"`
		Rating string `json:"rating"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Rating != "good" && req.Rating != "bad") {
		writeErr(w, http.StatusBadRequest, errors.New("rating은 good 또는 bad입니다"))
		return
	}
	at, err := h.opts.DB.Get(r.Context(), a2a.TaskID(req.Task))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err := h.opts.DB.Rate(r.Context(), req.Task, at.Agent, req.Rating); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	synced := false
	if IsPeerRef(at.Agent) && h.opts.Key != nil {
		if dirURL := h.dir.config().URL; dirURL != "" {
			if peer, pa, perr := h.opts.DB.PeerAgent(r.Context(), at.Agent); perr == nil && peer.HubID != "" {
				remoteID := req.Task
				if link, ok, _ := h.opts.DB.Link(r.Context(), req.Task); ok && link.RemoteTask != "" {
					remoteID = link.RemoteTask
				}
				if serr := h.dirClient(dirURL).SubmitRating(r.Context(), directory.RatingSubmission{
					TaskID:    remoteID,
					TargetHub: peer.HubID,
					Agent:     pa.Name,
					Rating:    req.Rating,
				}); serr == nil {
					synced = true
				} else {
					h.log.Warn("디렉터리 평판 반영 실패", "task", req.Task, "err", serr)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": req.Task, "agent": at.Agent, "rating": req.Rating, "synced": synced})
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
