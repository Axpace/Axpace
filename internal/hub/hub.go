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
	"sort"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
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

// Options configures a Hub.
type Options struct {
	// Socket is the Unix socket path the hub serves on (used by agents calling each other).
	Socket  string
	HubID   string
	MaxHops int
	Agents  []config.Agent
	Logger  *slog.Logger
}

// Hub hosts the user's agents.
type Hub struct {
	opts   Options
	log    *slog.Logger
	agents map[string]*agent
	mux    *http.ServeMux
}

type agent struct {
	cfg   config.Agent
	card  *a2a.AgentCard
	store taskstore.Store
}

// New builds a hub with the given agents.
func New(opts Options) (*Hub, error) {
	if opts.Socket == "" {
		return nil, errors.New("hub: Socket이 필요합니다")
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
	}
	for _, ac := range opts.Agents {
		if err := h.mount(ac); err != nil {
			return nil, fmt.Errorf("에이전트 %s: %w", ac.Name, err)
		}
	}
	h.mux.HandleFunc("GET /axpace/api/hub", h.handleHub)
	h.mux.HandleFunc("GET /axpace/api/agents", h.handleAgents)
	h.mux.HandleFunc("GET /axpace/api/tasks", h.handleTasks)
	h.mux.HandleFunc("GET /axpace/api/tasks/{id}", h.handleTask)
	return h, nil
}

func (h *Hub) mount(ac config.Agent) error {
	if err := config.ValidateName(ac.Name); err != nil {
		return err
	}
	if _, dup := h.agents[ac.Name]; dup {
		return errors.New("이름이 중복됩니다")
	}
	exec, err := executor.New(ac, h)
	if err != nil {
		return err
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

	// Every task on this hub belongs to the hub's owner, so one owner name is used for the store.
	// Per-caller ownership comes with the public listener in step 4.
	store := taskstore.NewInMemory(&taskstore.InMemoryStoreConfig{
		Authenticator: func(context.Context) (string, error) { return "hub", nil },
	})
	rh := a2asrv.NewHandler(exec,
		a2asrv.WithTaskStore(store),
		a2asrv.WithExtendedAgentCard(card),
		a2asrv.WithLogger(h.log.With("agent", ac.Name)),
		a2asrv.WithCallInterceptors(&callerInterceptor{hub: h}),
	)

	prefix := "/a/" + ac.Name
	rest := http.StripPrefix(prefix, a2asrv.NewRESTHandler(rh))
	// The card is served at the agent URL itself (what agentcard.Resolver fetches for a URL with a path)
	// and at the usual well-known path under it.
	cardHandler := a2asrv.NewAgentCardHandler(cardForListener(card, ac.Name))
	h.mux.Handle(prefix, cardHandler)
	h.mux.Handle(prefix+a2asrv.WellKnownAgentCardPath, cardHandler)
	h.mux.Handle(prefix+"/", h.authenticate(rest))

	h.agents[ac.Name] = &agent{cfg: ac, card: card, store: store}
	return nil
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
	if _, ok := h.agents[from]; !ok {
		return nil, fmt.Errorf("알 수 없는 발신 에이전트 %q", from)
	}
	if _, ok := h.agents[to]; !ok {
		return nil, fmt.Errorf("이 허브에 %q 에이전트가 없습니다", to)
	}
	client, err := NewClient(ctx, h.opts.Socket, to, from)
	if err != nil {
		return nil, err
	}
	defer client.Destroy()
	return client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
}

// NewClient returns an A2A client for agent `to` on the hub at socket.
// asAgent names the calling agent; empty means the user.
func NewClient(ctx context.Context, socket, to, asAgent string) (*a2aclient.Client, error) {
	return a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{a2a.NewAgentInterface(InternalBase+"/a/"+to, a2a.TransportProtocolHTTPJSON)},
		a2aclient.WithRESTTransport(SocketHTTPClient(socket)),
		a2aclient.WithCallInterceptors(asCaller(asAgent)),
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

type asCaller string

func (a asCaller) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	if a != "" {
		req.ServiceParams.Append(AgentHeader, string(a))
	}
	return ctx, nil, nil
}

func (asCaller) After(context.Context, *a2aclient.Response) error { return nil }

// --- authentication ---

type callerKey struct{}

func callerFrom(ctx context.Context) string {
	s, _ := ctx.Value(callerKey{}).(string)
	return s
}

// identify names the caller. Reaching the socket at all means the request comes from the
// hub owner's account (the socket is 0600), so the only question is which agent, if any.
func (h *Hub) identify(r *http.Request) (string, error) {
	name := r.Header.Get(AgentHeader)
	if name == "" {
		return UserMe, nil
	}
	if _, ok := h.agents[name]; !ok {
		return "", fmt.Errorf("알 수 없는 에이전트 %q", name)
	}
	return agentPrefix + name, nil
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
	if who == "" {
		return ctx, nil, a2a.ErrUnauthenticated
	}
	callCtx.User = a2asrv.NewAuthenticatedUser(who, nil)
	if send, ok := req.Payload.(*a2a.SendMessageRequest); ok && send.Message != nil {
		if hops := executor.Hops(send.Message); hops > c.hub.opts.MaxHops {
			return ctx, nil, fmt.Errorf("연쇄 호출이 %d단계를 넘었습니다: %w", c.hub.opts.MaxHops, a2a.ErrInvalidRequest)
		}
		// Copy before changing: interceptors must not modify the caller's payload.
		m := *send.Message
		m.Metadata = make(map[string]any, len(send.Message.Metadata)+1)
		for k, v := range send.Message.Metadata {
			m.Metadata[k] = v
		}
		m.Metadata[executor.MetaFrom] = who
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
		a := h.agents[n]
		out = append(out, AgentInfo{Name: n, Kind: a.cfg.Kind, Description: a.card.Description, URL: h.AgentURL(n)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleTasks(w http.ResponseWriter, r *http.Request) {
	only := r.URL.Query().Get("agent")
	out := []TaskInfo{}
	for _, n := range h.names() {
		if only != "" && n != only {
			continue
		}
		resp, err := h.agents[n].store.List(r.Context(), &a2a.ListTasksRequest{PageSize: 100})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, t := range resp.Tasks {
			out = append(out, TaskInfo{Agent: n, Task: t})
		}
	}
	sort.Slice(out, func(i, j int) bool { return taskTime(out[i].Task).After(taskTime(out[j].Task)) })
	writeJSON(w, http.StatusOK, out)
}

func (h *Hub) handleTask(w http.ResponseWriter, r *http.Request) {
	id := a2a.TaskID(r.PathValue("id"))
	for _, n := range h.names() {
		st, err := h.agents[n].store.Get(r.Context(), id)
		if err == nil {
			writeJSON(w, http.StatusOK, TaskInfo{Agent: n, Task: st.Task})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
}

func taskTime(t *a2a.Task) time.Time {
	if t.Status.Timestamp != nil {
		return *t.Status.Timestamp
	}
	return time.Time{}
}
