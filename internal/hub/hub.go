// Package hub assembles the Axpace hub: one A2A endpoint per agent under /a/{name},
// owner-only Unix socket access, and a small admin API for the CLI.
package hub

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/store"
)

// Caller identities recorded in a2asrv.CallContext.User.
const (
	UserMe      = "local:me"
	agentPrefix = "agent:"
)

// InternalBase is the host used in URLs of agents on the local socket.
// Requests to it are dialed over the Unix socket, never over TCP.
const InternalBase = "http://axpace"

// AgentHeader names the agent making a call. Without it the caller is the user (local:me).
// Like herdr's HERDR_PANE_ID, it is self-declared: anyone who can open the socket is the user anyway.
const AgentHeader = "X-Axpace-Agent"

// ContextHeader names the conversation (A2A context) of the calling agent. With it the hub knows
// which of the caller's tasks the call belongs to, and records it as the parent task (design §6.4).
const ContextHeader = "X-Axpace-Context"

// Options configures a Hub.
type Options struct {
	// Socket is the Unix socket path the hub serves on (used by agents calling each other).
	Socket  string
	HubID   string
	MaxHops int
	Agents  []config.Agent
	// DB stores tasks and agent sessions. Required.
	DB *store.DB
	// AxpaceBin is the axpace executable local agents run as their MCP server.
	AxpaceBin string
	// LogDir receives local agent processes' stderr.
	LogDir string
	// OnShutdown is called when `axpace stop` asks the hub to stop. Nil disables the request.
	OnShutdown func()
	// Reload returns the current config.yaml when the CLI asks the hub to pick up added or removed
	// agents (and directory changes). Nil disables the request.
	Reload func() (*config.Config, error)
	Logger *slog.Logger

	// --- peer network (step 4) ---

	// Key is the hub key. It signs published cards and every request to other people's hubs.
	// Without it the hub can't talk to peers.
	Key ed25519.PrivateKey
	// Public configures the public entrance (tunnel URL, listen address, anonymous policy).
	Public config.Public
	// WorkDir holds published agents' sandbox folders; FilesDir the files received from peers.
	WorkDir  string
	FilesDir string
	// HTTPClient reaches other people's hubs. Default: 30 s timeout per request.
	HTTPClient *http.Client
	// PollMin and PollMax bound how often a request to a peer is checked (default 1 s to 15 s).
	PollMin, PollMax time.Duration
	// RefreshEvery is how often the catalog is refreshed (default 6 h, negative: never).
	RefreshEvery time.Duration
	// Directory is the central directory to list published agents in and to search (optional).
	Directory config.Directory
	// RegisterEvery is how often the directory listing is renewed (default 6 h).
	RegisterEvery time.Duration
	// Now is the clock (tests).
	Now func() time.Time
}

// Hub hosts the user's agents.
type Hub struct {
	opts Options
	log  *slog.Logger
	mux  *http.ServeMux

	amu    sync.RWMutex
	agents map[string]*agent

	mu    sync.Mutex
	turns map[turnKey]turn // what each agent is working on, per conversation

	pmu   sync.Mutex
	peers map[string]*agent // other people's agents in use, by peer/agent

	gate   *gateState
	tokens *replayCache
	usedMu sync.Mutex
	used   map[string]bool // proposals already spent on a request
	dir    *dirState
}

type agent struct {
	cfg   config.Agent
	card  *a2a.AgentCard
	store taskstore.Store
	exec  a2asrv.AgentExecutor
	cardH http.Handler // the agent's card
	restH http.Handler // the agent's A2A endpoint, under /a/{name}/, for callers on the socket
	rest  http.Handler // the same endpoint without the socket's caller check
	// pubExec and pubRest serve other people's requests to a published agent: a separate,
	// sandboxed instance behind the approval gate. The user's own calls use exec.
	pubExec a2asrv.AgentExecutor
	pubRest http.Handler
	// pubCardH serves the signed public card of a published agent; nil if not published.
	pubCardH http.Handler
	pubCard  *a2a.AgentCard
	// peer is set for another person's agent (a proxy), e.g. kim/concept-artist.
	peer string
}

type turnKey struct{ agent, contextID string }

type turn struct {
	task a2a.TaskID
	hops int
}

// New builds a hub with the given agents.
func New(opts Options) (*Hub, error) {
	if opts.Socket == "" {
		return nil, errors.New("hub: Socket이 필요합니다")
	}
	if opts.DB == nil {
		return nil, errors.New("hub: DB가 필요합니다")
	}
	if opts.MaxHops <= 0 {
		opts.MaxHops = config.DefaultMaxHops
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	h := &Hub{
		opts:   opts,
		log:    opts.Logger,
		agents: map[string]*agent{},
		mux:    http.NewServeMux(),
		turns:  map[turnKey]turn{},
		peers:  map[string]*agent{},
		gate:   newGateState(),
		tokens: newReplayCache(),
		used:   map[string]bool{},
		dir:    newDirState(opts.Directory),
	}
	for _, ac := range opts.Agents {
		if _, dup := h.agents[ac.Name]; dup {
			h.Close(context.Background())
			return nil, fmt.Errorf("에이전트 %s: 이름이 중복됩니다", ac.Name)
		}
		a, err := h.build(ac)
		if err != nil {
			h.Close(context.Background())
			return nil, fmt.Errorf("에이전트 %s: %w", ac.Name, err)
		}
		h.agents[ac.Name] = a
	}
	// Agents come and go while the hub runs, so /a/ is routed by hand instead of per-agent patterns.
	h.mux.HandleFunc("/a/", h.routeAgent)
	h.mux.HandleFunc("GET /axpace/api/hub", h.handleHub)
	h.mux.HandleFunc("GET /axpace/api/agents", h.handleAgents)
	h.mux.HandleFunc("GET /axpace/api/tasks", h.handleTasks)
	h.mux.HandleFunc("GET /axpace/api/tasks/{id}", h.handleTask)
	h.mux.HandleFunc("POST /axpace/api/shutdown", h.handleShutdown)
	h.mux.HandleFunc("POST /axpace/api/reload", h.handleReload)
	h.mux.HandleFunc("/p/", h.routePeer)
	h.networkRoutes()
	return h, nil
}

// build creates an agent's executor, card and handlers.
func (h *Hub) build(ac config.Agent) (*agent, error) {
	if err := config.ValidateName(ac.Name); err != nil {
		return nil, err
	}
	ts := h.opts.DB.Tasks(ac.Name)
	deps := executor.Deps{
		Caller:    h,
		Socket:    h.opts.Socket,
		AxpaceBin: h.opts.AxpaceBin,
		LogDir:    h.opts.LogDir,
		Sessions:  h.opts.DB.Sessions(ac.Name),
		Turn:      h.turnTracker(ac.Name),
		Abandoned: h.abandoned(ts),
		Logger:    h.log.With("agent", ac.Name),
	}
	// The user's own calls (on the socket) run the agent as usual: its own folder, Axpace tools,
	// the user's permission rules.
	exec, err := executor.New(ac, deps)
	if err != nil {
		return nil, err
	}
	// Other people's requests (public entrance) run a separate, sandboxed instance behind the gate.
	var pubExec a2asrv.AgentExecutor
	if ac.Publish != nil {
		if err := validatePublish(ac.Publish); err != nil {
			return nil, err
		}
		pd := deps
		// A published agent works for strangers: it must not reach the user's other agents.
		pd.Caller = nil
		pd.Sessions = h.opts.DB.Sessions(ac.Name + PublicSessionSuffix)
		pd.Logger = h.log.With("agent", ac.Name, "for", "public")
		var sandbox *executor.Sandbox
		if ac.Kind == config.KindLocalACP {
			if h.opts.WorkDir == "" {
				shutdownExec(context.Background(), exec)
				return nil, errors.New("공개 에이전트의 작업 폴더(WorkDir)가 정해지지 않았습니다")
			}
			sandbox = &executor.Sandbox{Root: filepath.Join(h.opts.WorkDir, ac.Name), AllowTools: ac.Publish.AllowTools}
			pd.Sandbox = sandbox
		}
		inner, err := executor.New(ac, pd)
		if err != nil {
			shutdownExec(context.Background(), exec)
			return nil, err
		}
		pubExec = &gate{inner: inner, hub: h, agent: ac.Name, policy: ac.Publish.Approval, sandbox: sandbox}
	}
	url := h.AgentURL(ac.Name)
	desc := ac.Description
	if desc == "" {
		desc = fmt.Sprintf("Axpace %s agent", ac.Kind)
	}
	card := &a2a.AgentCard{
		Name:                ac.Name,
		Description:         desc,
		Version:             "0.1.0",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(url, a2a.TransportProtocolHTTPJSON)},
		DefaultInputModes:   []string{"text/plain"},
		DefaultOutputModes:  []string{"text/plain"},
		Capabilities:        a2a.AgentCapabilities{Streaming: true},
		Skills: []a2a.AgentSkill{{
			ID:          ac.Kind,
			Name:        ac.Kind,
			Description: desc,
			Tags:        []string{"axpace", ac.Kind},
		}},
	}

	handler := func(e a2asrv.AgentExecutor) http.Handler {
		rh := a2asrv.NewHandler(e,
			a2asrv.WithTaskStore(ts),
			a2asrv.WithExtendedAgentCard(card),
			a2asrv.WithLogger(h.log.With("agent", ac.Name)),
			a2asrv.WithCallInterceptors(&callerInterceptor{hub: h, agent: ac.Name}),
		)
		return http.StripPrefix("/a/"+ac.Name, a2asrv.NewRESTHandler(rh))
	}
	rest := handler(exec)
	// The card is served at the agent URL itself (what agentcard.Resolver fetches for a URL with a path)
	// and at the usual well-known path under it.
	cardHandler := a2asrv.NewAgentCardHandler(cardForListener(card, ac.Name))
	a := &agent{cfg: ac, card: card, store: ts, exec: exec, cardH: cardHandler, restH: h.authenticate(rest), rest: rest}
	if pubExec != nil {
		a.pubExec, a.pubRest = pubExec, handler(pubExec)
	}
	if ac.Publish != nil && h.opts.Key != nil && h.opts.Public.URL != "" {
		if a.pubCard, a.pubCardH, err = h.publicCard(ac); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// routeAgent serves /a/{name} (card), /a/{name}/.well-known/agent-card.json (card) and /a/{name}/... (A2A).
func (h *Hub) routeAgent(w http.ResponseWriter, r *http.Request) {
	name, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/a/"), "/")
	a, ok := h.agent(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch {
	case tail == "" && !strings.HasSuffix(r.URL.Path, "/"), "/"+tail == a2asrv.WellKnownAgentCardPath:
		a.cardH.ServeHTTP(w, r)
	default:
		a.restH.ServeHTTP(w, r)
	}
}

func (h *Hub) agent(name string) (*agent, bool) {
	h.amu.RLock()
	defer h.amu.RUnlock()
	a, ok := h.agents[name]
	return a, ok
}

// Changes reports what SetAgents did.
type Changes struct {
	Added   []string          `json:"added"`
	Removed []string          `json:"removed"`
	Updated []string          `json:"updated"`
	Failed  map[string]string `json:"failed,omitempty"`
}

// SetAgents makes the hub serve exactly these agents without restarting: new ones start serving,
// missing ones stop (their running tasks get a minute to finish), changed ones are rebuilt.
// An agent that fails to build is reported in Failed and left as it was.
func (h *Hub) SetAgents(list []config.Agent) Changes {
	ch := Changes{Added: []string{}, Removed: []string{}, Updated: []string{}}
	want := map[string]config.Agent{}
	for _, ac := range list {
		want[ac.Name] = ac
	}
	var retired []*agent
	fail := func(name string, err error) {
		if ch.Failed == nil {
			ch.Failed = map[string]string{}
		}
		ch.Failed[name] = err.Error()
	}

	h.amu.Lock()
	for name, a := range h.agents {
		if _, ok := want[name]; !ok {
			delete(h.agents, name)
			retired = append(retired, a)
			ch.Removed = append(ch.Removed, name)
		}
	}
	for _, ac := range list {
		old, exists := h.agents[ac.Name]
		if exists && reflect.DeepEqual(old.cfg, ac) {
			continue
		}
		a, err := h.build(ac)
		if err != nil {
			fail(ac.Name, err)
			continue
		}
		h.agents[ac.Name] = a
		if exists {
			retired = append(retired, old)
			ch.Updated = append(ch.Updated, ac.Name)
		} else {
			ch.Added = append(ch.Added, ac.Name)
		}
	}
	h.amu.Unlock()

	for _, a := range retired {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := errors.Join(shutdownExec(ctx, a.exec), shutdownExec(ctx, a.pubExec)); err != nil {
				h.log.Warn("에이전트 정리 실패", "agent", a.cfg.Name, "err", err)
			}
		}()
	}
	sort.Strings(ch.Added)
	sort.Strings(ch.Removed)
	sort.Strings(ch.Updated)
	if len(ch.Added)+len(ch.Removed)+len(ch.Updated) > 0 {
		h.log.Info("에이전트 목록을 다시 읽었습니다", "added", ch.Added, "removed", ch.Removed, "updated", ch.Updated)
		h.kickDirectory()
	}
	return ch
}

// PublicSessionSuffix keeps the sessions of a published agent's public instance apart from the
// user's own sessions with it.
const PublicSessionSuffix = "#public"

func shutdownExec(ctx context.Context, e a2asrv.AgentExecutor) error {
	if e == nil {
		return nil
	}
	if s, ok := e.(interface{ Shutdown(context.Context) error }); ok {
		return s.Shutdown(ctx)
	}
	return nil
}

// turnTracker records which task an agent is working on in each conversation, so that calls the
// agent makes through its MCP tools can be linked to that task.
func (h *Hub) turnTracker(name string) func(context.Context, *a2asrv.ExecutorContext) func() {
	return func(_ context.Context, ec *a2asrv.ExecutorContext) func() {
		k := turnKey{name, ec.ContextID}
		h.mu.Lock()
		h.turns[k] = turn{task: ec.TaskID, hops: executor.Hops(ec.Message)}
		h.mu.Unlock()
		return func() {
			h.mu.Lock()
			if h.turns[k].task == ec.TaskID {
				delete(h.turns, k)
			}
			h.mu.Unlock()
		}
	}
}

func (h *Hub) currentTurn(agent, contextID string) (turn, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.turns[turnKey{agent, contextID}]
	return t, ok
}

// abandoned stores the final status of a task whose agent stopped while it waited for an answer.
func (h *Hub) abandoned(st taskstore.Store) func(context.Context, *a2a.TaskStatusUpdateEvent) {
	return func(ctx context.Context, ev *a2a.TaskStatusUpdateEvent) {
		ctx = context.WithoutCancel(ctx)
		for range 3 {
			cur, err := st.Get(ctx, ev.TaskID)
			if err != nil || cur.Task.Status.State.Terminal() {
				return
			}
			t := *cur.Task
			t.Status = ev.Status
			_, err = st.Update(ctx, &taskstore.UpdateRequest{Task: &t, Event: ev, PrevTask: cur.Task, PrevVersion: cur.Version})
			if !errors.Is(err, taskstore.ErrConcurrentModification) {
				if err != nil {
					h.log.Warn("중단된 작업 상태 저장 실패", "task", ev.TaskID, "err", err)
				}
				return
			}
		}
	}
}

// Close stops local agent processes, waiting up to ctx for running tasks.
func (h *Hub) Close(ctx context.Context) error {
	h.amu.RLock()
	defer h.amu.RUnlock()
	var errs []error
	for _, a := range h.agents {
		errs = append(errs, shutdownExec(ctx, a.exec), shutdownExec(ctx, a.pubExec))
	}
	return errors.Join(errs...)
}

// AgentURL is the A2A base URL of an agent on this hub.
func (h *Hub) AgentURL(name string) string {
	return InternalBase + AgentPath(name)
}

// AgentPath is where an agent is served on the socket: /a/<name> for the user's agents,
// /p/<peer>/<agent> for other people's agents.
func AgentPath(name string) string {
	if strings.Contains(name, "/") {
		return "/p/" + name
	}
	return "/a/" + name
}

// IsPeerRef reports whether name refers to another person's agent (peer/agent).
func IsPeerRef(name string) bool { return strings.Contains(name, "/") }

// Handler returns the hub's HTTP handler.
func (h *Hub) Handler() http.Handler { return h.mux }

// Serve runs the hub on the Unix socket listener ln until ctx is canceled.
func (h *Hub) Serve(ctx context.Context, ln net.Listener) error {
	return serve(ctx, ln, h.mux)
}

// ServeTCP runs the optional loopback TCP listener, which requires "Authorization: Bearer <token>".
func (h *Hub) ServeTCP(ctx context.Context, ln net.Listener, token string) error {
	return serve(ctx, ln, h.TCPHandler(token))
}

func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Send implements executor.Caller: agent `from` sends msg to agent `to` through the hub's A2A endpoint.
func (h *Hub) Send(ctx context.Context, from, to string, msg *a2a.Message) (a2a.SendMessageResult, error) {
	if _, ok := h.agent(from); !ok {
		return nil, fmt.Errorf("알 수 없는 발신 에이전트 %q", from)
	}
	if _, ok := h.agent(to); !ok {
		return nil, fmt.Errorf("이 허브에 %q 에이전트가 없습니다", to)
	}
	client, err := NewClient(ctx, h.opts.Socket, to, Identity{Agent: from})
	if err != nil {
		return nil, err
	}
	defer client.Destroy()
	return client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
}

// Identity says who is calling the hub. The zero value is the user.
type Identity struct {
	// Agent is the calling agent's name.
	Agent string
	// Context is the calling agent's conversation, which links the call to the task it works on.
	Context string
}

// NewClient returns an A2A client for agent `to` on the hub at socket. `to` is one of the user's
// agents (claude) or another person's agent from the catalog (kim/concept-artist).
func NewClient(ctx context.Context, socket, to string, as Identity) (*a2aclient.Client, error) {
	return a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{a2a.NewAgentInterface(InternalBase+AgentPath(to), a2a.TransportProtocolHTTPJSON)},
		a2aclient.WithRESTTransport(SocketHTTPClient(socket)),
		a2aclient.WithCallInterceptors(as),
	)
}

// SocketHTTPClient returns an http.Client that sends every request to the Unix socket.
// It has no overall timeout: callers bound waits with their context.
func SocketHTTPClient(socket string) *http.Client {
	var d net.Dialer
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "unix", socket)
		},
	}}
}

// Before implements a2aclient.CallInterceptor.
func (id Identity) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	if id.Agent != "" {
		req.ServiceParams.Append(AgentHeader, id.Agent)
		if id.Context != "" {
			req.ServiceParams.Append(ContextHeader, id.Context)
		}
	}
	return ctx, nil, nil
}

// After implements a2aclient.CallInterceptor.
func (Identity) After(context.Context, *a2aclient.Response) error { return nil }

// --- authentication ---

type callerKey struct{}

type caller struct {
	who     string // local:me, agent:<name>, hub:<id> or anonymous
	agent   string // the agent's name, if one of the user's agents calls
	context string // the calling agent's conversation, if it said
	// remote is set for callers on the public entrance (other people's hubs).
	remote bool
	sub    string // the calling agent on the other hub, as its token says
}

func callerFrom(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c
}

// identify names the caller. Reaching the socket at all means the request comes from the
// hub owner's account (the socket is 0600), so the only question is which agent, if any.
func (h *Hub) identify(r *http.Request) (caller, error) {
	name := r.Header.Get(AgentHeader)
	if name == "" {
		return caller{who: UserMe}, nil
	}
	if _, ok := h.agent(name); !ok {
		return caller{}, fmt.Errorf("알 수 없는 에이전트 %q", name)
	}
	return caller{who: agentPrefix + name, agent: name, context: r.Header.Get(ContextHeader)}, nil
}

func (h *Hub) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, err := h.identify(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, who)))
	})
}

// callerInterceptor puts the authenticated caller into the A2A CallContext,
// stamps it on incoming messages and enforces the hop limit. For callers from other hubs it also
// limits what they may do (design §7.2): only send, read, follow and cancel their own tasks.
type callerInterceptor struct {
	a2asrv.PassthroughCallInterceptor
	hub   *Hub
	agent string // the agent this handler serves (peer/agent for another person's agent)
	peer  bool
}

// remoteMethods are what another hub may call on a published agent.
var remoteMethods = map[string]bool{
	"SendMessage": true, "SendStreamingMessage": true, "GetTask": true, "CancelTask": true, "SubscribeToTask": true,
}

func (c *callerInterceptor) Before(ctx context.Context, callCtx *a2asrv.CallContext, req *a2asrv.Request) (context.Context, any, error) {
	who := callerFrom(ctx)
	if who.who == "" {
		return ctx, nil, a2a.ErrUnauthenticated
	}
	callCtx.User = a2asrv.NewAuthenticatedUser(who.who, nil)
	if who.remote {
		if !remoteMethods[callCtx.Method()] {
			return ctx, nil, fmt.Errorf("다른 허브는 쓸 수 없는 기능입니다: %w", a2a.ErrUnsupportedOperation)
		}
		if err := c.checkOwner(ctx, who, req.Payload); err != nil {
			return ctx, nil, err
		}
	} else if !c.peer {
		if err := c.checkOwnSide(ctx, req.Payload); err != nil {
			return ctx, nil, err
		}
	}
	if send, ok := req.Payload.(*a2a.SendMessageRequest); ok && send.Message != nil {
		// Copy before changing: interceptors must not modify the caller's payload.
		m := *send.Message
		m.Metadata = make(map[string]any, len(send.Message.Metadata)+3)
		for k, v := range send.Message.Metadata {
			// Another hub can't speak for this hub: only its hop count is kept.
			if who.remote && strings.HasPrefix(k, "axpace/") && k != executor.MetaHops {
				continue
			}
			m.Metadata[k] = v
		}
		m.Metadata[executor.MetaFrom] = who.who
		if who.sub != "" {
			m.Metadata[executor.MetaFromAgent] = who.sub
		}
		// A local agent calling through its MCP tools names its conversation; the hub knows which
		// task it works on there, so the parent task and depth come from the hub, not the caller.
		if who.agent != "" && who.context != "" && send.Message.TaskID == "" {
			if t, ok := c.hub.currentTurn(who.agent, who.context); ok {
				m.Metadata[executor.MetaParentTask] = string(t.task)
				m.Metadata[executor.MetaHops] = t.hops + 1
			}
		}
		if hops := executor.Hops(&m); hops > c.hub.opts.MaxHops {
			return ctx, nil, fmt.Errorf("연쇄 호출이 %d단계를 넘었습니다: %w", c.hub.opts.MaxHops, a2a.ErrInvalidRequest)
		}
		if c.peer {
			// Nothing goes to another person's agent unless the user confirmed it (design §4.3).
			if err := c.hub.spendProposal(ctx, c.agent, &m); err != nil {
				return ctx, nil, err
			}
		}
		cp := *send
		cp.Message = &m
		req.Payload = &cp
	}
	return ctx, nil, nil
}

// isRemoteOwner reports whether a task was started by another person (through the public entrance).
func isRemoteOwner(o string) bool { return strings.HasPrefix(o, "hub:") || o == Anonymous }

// checkOwnSide keeps the user's own calls (on the socket) out of other people's requests to a
// published agent: those run in the separate sandboxed instance, so continuing or cancelling them
// here would reach the wrong one. The user decides on them with approve/reject.
func (c *callerInterceptor) checkOwnSide(ctx context.Context, payload any) error {
	db := c.hub.opts.DB
	remoteTask := func(id a2a.TaskID) error {
		if o, err := db.Owner(ctx, c.agent, id); err == nil && isRemoteOwner(o) {
			return fmt.Errorf("다른 사람이 보낸 요청입니다 (axpace approve/reject로 처리하세요): %w", a2a.ErrInvalidParams)
		}
		return nil
	}
	switch p := payload.(type) {
	case *a2a.SendMessageRequest:
		if p.Message == nil {
			return nil
		}
		if p.Message.TaskID != "" {
			return remoteTask(p.Message.TaskID)
		}
		if id := p.Message.ContextID; id != "" {
			owners, err := db.ContextOwners(ctx, c.agent, id)
			if err != nil {
				return err
			}
			for _, o := range owners {
				if isRemoteOwner(o) {
					return fmt.Errorf("다른 사람의 대화입니다: %w", a2a.ErrInvalidParams)
				}
			}
		}
	case *a2a.CancelTaskRequest:
		return remoteTask(p.ID)
	}
	return nil
}

// checkOwner lets another hub touch only the tasks and conversations it started itself.
func (c *callerInterceptor) checkOwner(ctx context.Context, who caller, payload any) error {
	db := c.hub.opts.DB
	own := func(id a2a.TaskID) error {
		o, err := db.Owner(ctx, c.agent, id)
		if err != nil {
			return err
		}
		if o != who.who {
			return a2a.ErrTaskNotFound
		}
		return nil
	}
	switch p := payload.(type) {
	case *a2a.SendMessageRequest:
		if p.Message == nil {
			return nil
		}
		if p.Message.TaskID != "" {
			if err := own(p.Message.TaskID); err != nil {
				return err
			}
			// Another hub may only answer a question; a message to a task still waiting for the
			// provider's approval must not slip past the gate.
			at, err := db.Get(ctx, p.Message.TaskID)
			if err != nil {
				return err
			}
			if at.Task.Status.State != a2a.TaskStateInputRequired {
				return fmt.Errorf("이 작업은 답을 기다리지 않습니다: %w", a2a.ErrInvalidParams)
			}
			return nil
		}
		if id := p.Message.ContextID; id != "" {
			if executor.SafeName(id) != id {
				return fmt.Errorf("contextId에 쓸 수 없는 문자가 있습니다: %w", a2a.ErrInvalidParams)
			}
			owners, err := db.ContextOwners(ctx, c.agent, id)
			if err != nil {
				return err
			}
			for _, o := range owners {
				if o != who.who {
					return fmt.Errorf("다른 사람의 대화입니다: %w", a2a.ErrInvalidParams)
				}
			}
		}
	case *a2a.GetTaskRequest:
		return own(p.ID)
	case *a2a.CancelTaskRequest:
		return own(p.ID)
	case *a2a.SubscribeToTaskRequest:
		return own(p.ID)
	}
	return nil
}

// --- admin API (CLI only) ---

// AgentInfo is returned by GET /axpace/api/agents.
type AgentInfo struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	URL         string `json:"url"`
	// PublicURL is set for a published agent: the address other people use.
	PublicURL string `json:"publicUrl,omitempty"`
}

// TaskInfo is returned by the task endpoints.
type TaskInfo struct {
	Agent string    `json:"agent"`
	Task  *a2a.Task `json:"task"`
}

// HubInfo is returned by GET /axpace/api/hub.
type HubInfo struct {
	HubID  string   `json:"hubId"`
	Socket string   `json:"socket"`
	Agents []string `json:"agents"`
	// PublicURL is the tunnel address of the public entrance, if open.
	PublicURL string   `json:"publicUrl,omitempty"`
	Name      string   `json:"name,omitempty"`
	Published []string `json:"published,omitempty"`
}

func (h *Hub) names() []string {
	h.amu.RLock()
	defer h.amu.RUnlock()
	names := make([]string, 0, len(h.agents))
	for n := range h.agents {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (h *Hub) handleHub(w http.ResponseWriter, r *http.Request) {
	info := HubInfo{HubID: h.opts.HubID, Socket: h.opts.Socket, Agents: h.names(), Name: h.opts.Public.Name}
	if h.PublicEnabled() {
		info.PublicURL = strings.TrimRight(h.opts.Public.URL, "/")
		for _, a := range h.publishedAgents() {
			info.Published = append(info.Published, a.cfg.Name)
		}
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Hub) handleAgents(w http.ResponseWriter, r *http.Request) {
	out := []AgentInfo{}
	for _, n := range h.names() {
		a, ok := h.agent(n)
		if !ok {
			continue
		}
		info := AgentInfo{Name: n, Kind: a.cfg.Kind, Description: a.card.Description, URL: h.AgentURL(n)}
		if a.pubCard != nil {
			info.PublicURL = a.pubCard.SupportedInterfaces[0].URL
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if h.opts.OnShutdown == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "이 허브는 원격 종료를 지원하지 않습니다"})
		return
	}
	h.log.Info("종료 요청을 받았습니다")
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
	go h.opts.OnShutdown()
}

func (h *Hub) handleReload(w http.ResponseWriter, r *http.Request) {
	if h.opts.Reload == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "이 허브는 목록 다시 읽기를 지원하지 않습니다"})
		return
	}
	c, err := h.opts.Reload()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	ch := h.SetAgents(c.Agents)
	h.SetDirectory(c.Directory)
	writeJSON(w, http.StatusOK, ch)
}

func (h *Hub) handleTasks(w http.ResponseWriter, r *http.Request) {
	q := store.Query{Agent: r.URL.Query().Get("agent"), State: a2a.TaskState(r.URL.Query().Get("state"))}
	found, err := h.opts.DB.Find(r.Context(), q)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := make([]TaskInfo, 0, len(found))
	for _, at := range found {
		out = append(out, TaskInfo{Agent: at.Agent, Task: at.Task})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleTask(w http.ResponseWriter, r *http.Request) {
	at, err := h.opts.DB.Get(r.Context(), a2a.TaskID(r.PathValue("id")))
	if errors.Is(err, a2a.ErrTaskNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, TaskInfo{Agent: at.Agent, Task: at.Task})
}
