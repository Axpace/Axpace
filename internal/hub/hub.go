// Package hub assembles the Axpace hub: one A2A endpoint per agent under /a/{name},
// owner-only Unix socket access, and a small admin API for the CLI.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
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
	// Reload returns the current agent list (from config.yaml) when the CLI asks the hub to pick up
	// added or removed agents. Nil disables the request.
	Reload func() ([]config.Agent, error)
	Logger     *slog.Logger
}

// Hub hosts the user's agents.
type Hub struct {
	opts   Options
	log    *slog.Logger
	mux *http.ServeMux

	amu    sync.RWMutex
	agents map[string]*agent

	mu    sync.Mutex
	turns map[turnKey]turn // what each agent is working on, per conversation
}

type agent struct {
	cfg   config.Agent
	card  *a2a.AgentCard
	store taskstore.Store
	exec  a2asrv.AgentExecutor
	cardH http.Handler // the agent's card
	restH http.Handler // the agent's A2A endpoint, under /a/{name}/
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
	h := &Hub{
		opts:   opts,
		log:    opts.Logger,
		agents: map[string]*agent{},
		mux:    http.NewServeMux(),
		turns:  map[turnKey]turn{},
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
	return h, nil
}

// build creates an agent's executor, card and handlers.
func (h *Hub) build(ac config.Agent) (*agent, error) {
	if err := config.ValidateName(ac.Name); err != nil {
		return nil, err
	}
	ts := h.opts.DB.Tasks(ac.Name)
	exec, err := executor.New(ac, executor.Deps{
		Caller:    h,
		Socket:    h.opts.Socket,
		AxpaceBin: h.opts.AxpaceBin,
		LogDir:    h.opts.LogDir,
		Sessions:  h.opts.DB.Sessions(ac.Name),
		Turn:      h.turnTracker(ac.Name),
		Abandoned: h.abandoned(ts),
		Logger:    h.log.With("agent", ac.Name),
	})
	if err != nil {
		return nil, err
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

	rh := a2asrv.NewHandler(exec,
		a2asrv.WithTaskStore(ts),
		a2asrv.WithExtendedAgentCard(card),
		a2asrv.WithLogger(h.log.With("agent", ac.Name)),
		a2asrv.WithCallInterceptors(&callerInterceptor{hub: h}),
	)

	prefix := "/a/" + ac.Name
	rest := http.StripPrefix(prefix, a2asrv.NewRESTHandler(rh))
	// The card is served at the agent URL itself (what agentcard.Resolver fetches for a URL with a path)
	// and at the usual well-known path under it.
	cardHandler := a2asrv.NewAgentCardHandler(cardForListener(card, ac.Name))
	return &agent{cfg: ac, card: card, store: ts, exec: exec, cardH: cardHandler, restH: h.authenticate(rest)}, nil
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
			if err := shutdownExec(ctx, a.exec); err != nil {
				h.log.Warn("에이전트 정리 실패", "agent", a.cfg.Name, "err", err)
			}
		}()
	}
	sort.Strings(ch.Added)
	sort.Strings(ch.Removed)
	sort.Strings(ch.Updated)
	if len(ch.Added)+len(ch.Removed)+len(ch.Updated) > 0 {
		h.log.Info("에이전트 목록을 다시 읽었습니다", "added", ch.Added, "removed", ch.Removed, "updated", ch.Updated)
	}
	return ch
}

func shutdownExec(ctx context.Context, e a2asrv.AgentExecutor) error {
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
		errs = append(errs, shutdownExec(ctx, a.exec))
	}
	return errors.Join(errs...)
}

// AgentURL is the A2A base URL of an agent on this hub.
func (h *Hub) AgentURL(name string) string {
	return InternalBase + "/a/" + name
}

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

// NewClient returns an A2A client for agent `to` on the hub at socket.
func NewClient(ctx context.Context, socket, to string, as Identity) (*a2aclient.Client, error) {
	return a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{a2a.NewAgentInterface(InternalBase+"/a/"+to, a2a.TransportProtocolHTTPJSON)},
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
	who     string // local:me or agent:<name>
	agent   string // the agent's name, if an agent calls
	context string // the calling agent's conversation, if it said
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
// stamps it on incoming messages and enforces the hop limit.
type callerInterceptor struct {
	a2asrv.PassthroughCallInterceptor
	hub *Hub
}

func (c *callerInterceptor) Before(ctx context.Context, callCtx *a2asrv.CallContext, req *a2asrv.Request) (context.Context, any, error) {
	who := callerFrom(ctx)
	if who.who == "" {
		return ctx, nil, a2a.ErrUnauthenticated
	}
	callCtx.User = a2asrv.NewAuthenticatedUser(who.who, nil)
	if send, ok := req.Payload.(*a2a.SendMessageRequest); ok && send.Message != nil {
		// Copy before changing: interceptors must not modify the caller's payload.
		m := *send.Message
		m.Metadata = make(map[string]any, len(send.Message.Metadata)+3)
		for k, v := range send.Message.Metadata {
			m.Metadata[k] = v
		}
		m.Metadata[executor.MetaFrom] = who.who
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
		cp := *send
		cp.Message = &m
		req.Payload = &cp
	}
	return ctx, nil, nil
}

// --- admin API (CLI only) ---

// AgentInfo is returned by GET /axpace/api/agents.
type AgentInfo struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	URL         string `json:"url"`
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
	writeJSON(w, http.StatusOK, HubInfo{HubID: h.opts.HubID, Socket: h.opts.Socket, Agents: h.names()})
}

func (h *Hub) handleAgents(w http.ResponseWriter, r *http.Request) {
	out := []AgentInfo{}
	for _, n := range h.names() {
		a, ok := h.agent(n)
		if !ok {
			continue
		}
		out = append(out, AgentInfo{Name: n, Kind: a.cfg.Kind, Description: a.card.Description, URL: h.AgentURL(n)})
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
	list, err := h.opts.Reload()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h.SetAgents(list))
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
