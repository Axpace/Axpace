// Package hub assembles the Axpace hub: one A2A endpoint per space under /a/{name},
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
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
	"github.com/axpace/axpace/internal/metrics"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

// Caller identities recorded in a2asrv.CallContext.User.
const (
	UserMe      = "local:me"
	spacePrefix = "space:"
)

// InternalBase is the host used in URLs of spaces on the local socket.
// Requests to it are dialed over the Unix socket, never over TCP.
const InternalBase = "http://axpace"

// SpaceHeader names the space making a call. Without it the caller is the user (local:me).
// It is self-declared: anyone who can open the 0600 socket is the user anyway.
const SpaceHeader = "X-Axpace-Space"

// AgentHeader is a legacy fallback for SpaceHeader.
const AgentHeader = "X-Axpace-Agent"

// ContextHeader names the conversation (A2A context) of the calling agent session. With it the hub
// knows which of the caller's tasks the call belongs to, and records it as the parent task (design §6.4).
const ContextHeader = "X-Axpace-Context"

// Options configures a Hub.
type Options struct {
	// Socket is the Unix socket path the hub serves on (used by agents calling other spaces).
	Socket string
	// AxpaceBin is the path to the axpace binary used to inject MCP into native CLI runners.
	AxpaceBin string
	HubID     string
	MaxHops   int
	// Spaces are the user's registered spaces.
	Spaces []config.Space
	// CustomRunners holds declarative YAML CLI runners loaded from <home>/runners/*.yaml.
	CustomRunners map[string]config.CustomRunner
	// DB stores tasks, CLI sessions, and catalog data. Required.
	DB *store.DB
	// OnShutdown is called when `axpace stop` asks the hub to stop. Nil disables the request.
	OnShutdown func()
	// Reload returns the current config.yaml when the CLI asks the hub to pick up added or removed
	// spaces (and directory changes). Nil disables the request.
	Reload func() (*config.Config, error)
	// SaveConfig persists updated config.yaml when spaces or publish settings are modified via the Admin API.
	SaveConfig func(*config.Config) error
	Logger     *slog.Logger

	// --- peer network (step 4) ---

	// Key is the hub key. It signs published cards and every request to other people's hubs.
	// Without it the hub can't talk to peers.
	Key ed25519.PrivateKey
	// Public configures the public entrance (tunnel URL, listen address, anonymous policy).
	Public config.Public
	// WorkDir holds published spaces' sandbox folders; FilesDir the files received from peers.
	WorkDir  string
	FilesDir string
	// HTTPClient reaches other people's hubs. Default: 30 s timeout per request.
	HTTPClient *http.Client
	// PollMin and PollMax bound how often a request to a peer is checked (default 1 s to 15 s).
	PollMin, PollMax time.Duration
	// RefreshEvery is how often the catalog is refreshed (default 6 h, negative: never).
	RefreshEvery time.Duration
	// Directory is the central directory to list published spaces in and to search (optional).
	Directory config.Directory
	// Ledger is the central credit ledger for settling dual-signed task receipts (optional).
	Ledger config.Ledger
	// RegisterEvery is how often the directory listing is renewed (default 6 h).
	RegisterEvery time.Duration
	// Credentials stores OAuth/API key tokens for remote-a2a spaces and bridge tokens for remote-bridge spaces.
	Credentials auth.Store
	// AllowLocalPush permits http:// and loopback/private push webhook targets (for local testing only).
	AllowLocalPush bool
	// Now is the clock (tests).
	Now func() time.Time
}

// Hub hosts the user's spaces.
type Hub struct {
	opts Options
	log  *slog.Logger
	mux  *http.ServeMux

	smu    sync.RWMutex
	spaces map[string]*space

	mu    sync.Mutex
	turns map[turnKey]turn // what each space's agent session is working on, per conversation

	pmu   sync.Mutex
	peers map[string]*space // other people's spaces in use, by peer/space

	gate       *gateState
	tokens     *replayCache
	usedMu     sync.Mutex
	used       map[string]bool // proposals already spent on a request
	dir        *dirState
	push       *pushBroker
	pushSender *push.HTTPPushSender

	bridgeMu sync.Mutex
	bridges  map[string]http.Handler

	ledgerMu  sync.RWMutex
	ledgerCfg config.Ledger
	settleWg  sync.WaitGroup

	relayMu     sync.RWMutex
	relayStatus relay.Status

	runnersMu     sync.RWMutex
	customRunners map[string]config.CustomRunner

	cfgMu  sync.Mutex
	events *eventBroker

	recMu          sync.Mutex
	recoveredPeers []recoveredPeer

	metrics       *metrics.Registry
	mGateRequests *metrics.CounterVec
	mGateDuration *metrics.HistogramVec
}

type space struct {
	cfg     config.Space
	card    *a2a.AgentCard
	store   taskstore.Store
	exec    a2asrv.AgentExecutor
	mailbox *executor.Mailbox // non-nil for RunnerMailbox spaces
	cardH   http.Handler      // the space's A2A card
	restH   http.Handler      // the space's A2A endpoint, under /a/{name}/, for callers on the socket
	rest    http.Handler      // the same endpoint without the socket's caller check
	// pubExec and pubRest serve other people's requests to a published space behind the approval gate.
	pubExec a2asrv.AgentExecutor
	pubRest http.Handler
	// pubCardH serves the signed public card of a published space; nil if not published.
	pubCardH http.Handler
	pubCard  *a2a.AgentCard
	// peer is set for another person's space (a proxy), e.g. kim/concept-artist.
	peer string
}

type turnKey struct{ space, contextID string }

type turn struct {
	task a2a.TaskID
	hops int
}

// New builds a hub with the given spaces.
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
		opts:       opts,
		log:        opts.Logger,
		spaces:     map[string]*space{},
		mux:        http.NewServeMux(),
		turns:      map[turnKey]turn{},
		peers:      map[string]*space{},
		gate:       newGateState(),
		tokens:     newReplayCache(),
		used:       map[string]bool{},
		dir:        newDirState(opts.Directory),
		pushSender: newPushSender(opts.AllowLocalPush),
		bridges:    map[string]http.Handler{},
		ledgerCfg:  opts.Ledger,
		events:     newEventBroker(),
	}
	h.push = newPushBroker(h)
	for _, sc := range opts.Spaces {
		if _, dup := h.spaces[sc.Name]; dup {
			h.Close(context.Background())
			return nil, fmt.Errorf("스페이스 %s: 이름이 중복됩니다", sc.Name)
		}
		s, err := h.build(sc)
		if err != nil {
			h.Close(context.Background())
			return nil, fmt.Errorf("스페이스 %s: %w", sc.Name, err)
		}
		h.spaces[sc.Name] = s
	}
	// Spaces come and go while the hub runs, so /a/ is routed by hand instead of per-space patterns.
	h.mux.HandleFunc("/a/", h.routeSpace)
	h.mux.HandleFunc("GET /axpace/api/hub", h.handleHub)
	h.mux.HandleFunc("GET /axpace/api/relay", h.handleRelayStatus)
	h.mux.HandleFunc("GET /axpace/api/spaces", h.handleSpaces)
	h.mux.HandleFunc("GET /axpace/api/spaces/{name}/bridge", h.handleBridgeInfo)
	h.mux.HandleFunc("POST /axpace/api/spaces/{name}/bridge/rotate", h.handleBridgeInfo)
	h.mux.HandleFunc("GET /axpace/api/tasks", h.handleTasks)
	h.mux.HandleFunc("GET /axpace/api/tasks/{id}", h.handleTask)
	h.mux.HandleFunc("POST /axpace/api/shutdown", h.handleShutdown)
	h.mux.HandleFunc("POST /axpace/api/reload", h.handleReload)
	h.mux.HandleFunc("/p/", h.routePeer)
	h.mux.HandleFunc(BridgePathPrefix, h.routeBridge)
	h.networkRoutes()
	h.creditRoutes()
	h.mailboxRoutes()
	h.adminCrudRoutes()
	h.eventRoutes()
	h.initMetrics()
	return h, nil
}

// Metrics returns the hub's Prometheus metric registry.
func (h *Hub) Metrics() *metrics.Registry {
	return h.metrics
}

func (h *Hub) initMetrics() {
	reg := metrics.NewRegistry()
	h.metrics = reg
	h.mGateRequests = reg.NewCounterVec("axpace_hub_gate_requests_total", "Total incoming remote requests evaluated by the approval gate.", "space", "decision")
	h.mGateDuration = reg.NewHistogramVec("axpace_hub_gate_duration_seconds", "Remote task execution duration in seconds through the approval gate.", []string{"space", "state"}, metrics.DefaultBuckets...)
	reg.NewFuncGaugeVec("axpace_hub_spaces_total", "Number of spaces configured on this hub.", []string{"published"}, func() []metrics.LabelSample {
		h.smu.RLock()
		defer h.smu.RUnlock()
		var pub, priv float64
		for _, s := range h.spaces {
			if s.cfg.Publish != nil {
				pub++
			} else {
				priv++
			}
		}
		return []metrics.LabelSample{
			{Labels: []string{"true"}, Value: pub},
			{Labels: []string{"false"}, Value: priv},
		}
	})
	reg.NewFuncGauge("axpace_hub_approvals_pending", "Number of incoming requests currently waiting for manual approval.", func() float64 {
		list, err := h.opts.DB.PendingApprovals(context.Background())
		if err != nil {
			return 0
		}
		return float64(len(list))
	})
	metrics.RegisterRuntime(reg, "hub", h.opts.Now())
	h.mux.Handle("GET /axpace/api/metrics", reg.Handler())
}

// build creates a space's executor, card and handlers.
func (h *Hub) build(sc config.Space) (*space, error) {
	if err := config.ValidateName(sc.Name); err != nil {
		return nil, err
	}
	var ws *executor.WorkSpace
	if sc.Publish != nil {
		if err := validatePublish(sc.Publish); err != nil {
			return nil, err
		}
		if sc.Runner != config.RunnerEcho && sc.Runner != config.RunnerRemoteA2A {
			if h.opts.WorkDir == "" {
				return nil, errors.New("공개 스페이스의 작업 폴더(WorkDir)가 정해지지 않았습니다")
			}
			ws = &executor.WorkSpace{Root: filepath.Join(h.opts.WorkDir, sc.Name)}
		}
	}
	ts := h.opts.DB.Tasks(sc.Name)
	customRunners := h.customRunnersSnapshot()
	deps := executor.Deps{
		Caller:        h,
		Socket:        h.opts.Socket,
		AxpaceBin:     h.opts.AxpaceBin,
		Sessions:      h.opts.DB.Sessions(sc.Name),
		Turn:          h.turnTracker(sc.Name),
		CustomRunners: customRunners,
		FilesDir:      h.opts.FilesDir,
		Links:         h.opts.DB,
		Push:          h.push,
		PollMin:       h.opts.PollMin,
		PollMax:       h.opts.PollMax,
		Persist: func(ctx context.Context, taskID a2a.TaskID, state a2a.TaskState, text string, artifacts []*a2a.Artifact) error {
			var meta map[string]any
			if state == a2a.TaskStateCompleted && sc.Publish != nil && h.opts.Key != nil {
				if dir, peerHub, credits, ok, lerr := h.opts.DB.LedgerEntry(ctx, string(taskID)); lerr == nil && ok && dir == store.LedgerIn && credits > 0 && identity.ValidHubID(peerHub) {
					rcpt := ledger.Receipt{
						Payload: ledger.ReceiptPayload{
							TaskID:       string(taskID),
							RequesterHub: peerHub,
							ProviderHub:  h.opts.HubID,
							Space:        sc.Name,
							Amount:       int64(credits),
							CompletedAt:  h.opts.Now().Unix(),
							LedgerURL:    h.ledgerURL(),
							HoldID:       h.taskHoldIDFromDB(ctx, taskID),
						},
					}
					if serr := rcpt.SignProvider(h.opts.Key); serr == nil {
						meta = map[string]any{ledger.MetaReceipt: rcpt}
					}
				}
			} else if sc.Publish != nil && (state == a2a.TaskStateFailed || state == a2a.TaskStateRejected || state == a2a.TaskStateCanceled) {
				h.releaseTaskHold(ctx, taskID, string(state))
			}
			err := h.opts.DB.SetTaskStatusWithMeta(ctx, sc.Name, taskID, state, text, meta, artifacts...)
			if err == nil {
				h.notifyRecoveredPush(ctx, sc.Name, taskID)
			}
			return err
		},
		Logger: h.log.With("space", sc.Name),
	}
	if sc.Runner == config.RunnerRemoteA2A {
		if strings.TrimSpace(sc.URL) == "" {
			return nil, errors.New("remote-a2a 스페이스는 --url이 필요합니다")
		}
		dial, canPush := h.remoteA2ADialer(sc)
		deps.RemoteDial = dial
		deps.CanPush = canPush
	}
	// Mailbox-backed spaces (mailbox, remote-bridge, human) share one Mailbox between owner and public entrance.
	// Native CLI spaces keep owner calls in sc.Cwd and isolate public calls in a separate CLI instance with ws.
	if config.UsesMailbox(sc.Runner) && ws != nil {
		deps.WorkSpace = ws
		deps.OutFiles = func(contextID string) []*a2a.Artifact {
			return h.collectOutFiles(sc.Name, ws, contextID)
		}
	}
	exec, err := executor.New(sc, deps)
	if err != nil {
		return nil, err
	}
	mb, _ := exec.(*executor.Mailbox)
	// Other people's requests (public entrance) pass through the approval gate.
	// Mailbox-backed and remote-a2a spaces share their executor behind the gate.
	// Native CLI and echo spaces get an isolated executor for public requests (no socket/MCP/caller access).
	var pubExec a2asrv.AgentExecutor
	if sc.Publish != nil {
		inner := exec
		if mb == nil && sc.Runner != config.RunnerRemoteA2A {
			pd := executor.Deps{
				Caller:        nil,
				Socket:        "",
				AxpaceBin:     "",
				Sessions:      h.opts.DB.Sessions(sc.Name + "#public"),
				WorkSpace:     ws,
				Isolation:     sc.Publish.Isolation.Clone(),
				CustomRunners: customRunners,
				FilesDir:      h.opts.FilesDir,
				Logger:        h.log.With("space", sc.Name, "for", "public"),
			}
			if inner, err = executor.New(sc, pd); err != nil {
				shutdownExec(context.Background(), exec)
				return nil, err
			}
		}
		pubExec = &gate{
			inner:     inner,
			hub:       h,
			space:     sc.Name,
			policy:    sc.Publish.Approval,
			price:     max(sc.Publish.Price, 0),
			workSpace: ws,
			isolation: sc.Publish.Isolation.Clone(),
		}
	}
	url := h.SpaceURL(sc.Name)
	desc := sc.Description
	if desc == "" {
		desc = fmt.Sprintf("Axpace %s space", sc.Runner)
	}
	card := &a2a.AgentCard{
		Name:                sc.Name,
		Description:         desc,
		Version:             "0.1.0",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(url, a2a.TransportProtocolHTTPJSON)},
		DefaultInputModes:   []string{"text/plain"},
		DefaultOutputModes:  []string{"text/plain"},
		Capabilities:        a2a.AgentCapabilities{Streaming: true},
		Skills: []a2a.AgentSkill{{
			ID:          sc.Runner,
			Name:        sc.Runner,
			Description: desc,
			Tags:        []string{"axpace", sc.Runner},
		}},
	}

	handler := func(e a2asrv.AgentExecutor, enablePush bool) http.Handler {
		opts := []a2asrv.RequestHandlerOption{
			a2asrv.WithTaskStore(ts),
			a2asrv.WithExtendedAgentCard(card),
			a2asrv.WithLogger(h.log.With("space", sc.Name)),
			a2asrv.WithCallInterceptors(&callerInterceptor{hub: h, space: sc.Name}),
		}
		if enablePush && h.pushSender != nil {
			opts = append(opts, a2asrv.WithPushNotifications(h.opts.DB.PushConfigs(sc.Name, h.validatePushConfig), h.pushSender))
		}
		rh := a2asrv.NewHandler(e, opts...)
		return http.StripPrefix("/a/"+sc.Name, a2asrv.NewRESTHandler(rh))
	}
	rest := handler(exec, false)
	// The card is served at the space URL itself (what agentcard.Resolver fetches for a URL with a path)
	// and at the usual well-known path under it.
	cardHandler := a2asrv.NewAgentCardHandler(cardForListener(card, sc.Name))
	s := &space{cfg: sc, card: card, store: ts, exec: exec, mailbox: mb, cardH: cardHandler, restH: h.authenticate(rest), rest: rest}
	if pubExec != nil {
		s.pubExec, s.pubRest = pubExec, handler(pubExec, true)
	}
	if sc.Publish != nil && h.opts.Key != nil && h.opts.Public.URL != "" {
		if s.pubCard, s.pubCardH, err = h.publicCard(sc); err != nil {
			shutdownExec(context.Background(), exec)
			if pubExec != nil && pubExec != exec {
				shutdownExec(context.Background(), pubExec)
			}
			return nil, err
		}
	}
	return s, nil
}

// routeSpace serves /a/{name} (card), /a/{name}/.well-known/agent-card.json (card) and /a/{name}/... (A2A).
func (h *Hub) routeSpace(w http.ResponseWriter, r *http.Request) {
	name, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/a/"), "/")
	s, ok := h.space(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch {
	case tail == "" && !strings.HasSuffix(r.URL.Path, "/"), "/"+tail == a2asrv.WellKnownAgentCardPath:
		s.cardH.ServeHTTP(w, r)
	default:
		s.restH.ServeHTTP(w, r)
	}
}

func (h *Hub) space(name string) (*space, bool) {
	h.smu.RLock()
	defer h.smu.RUnlock()
	s, ok := h.spaces[name]
	return s, ok
}

// Changes reports what SetSpaces did.
type Changes struct {
	Added   []string          `json:"added"`
	Removed []string          `json:"removed"`
	Updated []string          `json:"updated"`
	Failed  map[string]string `json:"failed,omitempty"`
}

// SetSpaces makes the hub serve exactly these spaces without restarting: new ones start serving,
// missing ones stop (their running tasks get a minute to finish), changed ones are rebuilt.
// A space that fails to build is reported in Failed and left as it was.
func (h *Hub) SetSpaces(list []config.Space) Changes {
	ch := Changes{Added: []string{}, Removed: []string{}, Updated: []string{}}
	want := map[string]config.Space{}
	for _, sc := range list {
		want[sc.Name] = sc
	}
	var retired []*space
	fail := func(name string, err error) {
		if ch.Failed == nil {
			ch.Failed = map[string]string{}
		}
		ch.Failed[name] = err.Error()
	}

	h.smu.Lock()
	for name, s := range h.spaces {
		if _, ok := want[name]; !ok {
			delete(h.spaces, name)
			retired = append(retired, s)
			ch.Removed = append(ch.Removed, name)
		}
	}
	for _, sc := range list {
		old, exists := h.spaces[sc.Name]
		if exists && reflect.DeepEqual(old.cfg, sc) {
			continue
		}
		s, err := h.build(sc)
		if err != nil {
			fail(sc.Name, err)
			continue
		}
		h.spaces[sc.Name] = s
		if exists {
			retired = append(retired, old)
			ch.Updated = append(ch.Updated, sc.Name)
		} else {
			ch.Added = append(ch.Added, sc.Name)
		}
	}
	h.smu.Unlock()

	for _, s := range retired {
		h.dropBridgeHandler(s.cfg.Name)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := errors.Join(shutdownExec(ctx, s.exec), shutdownExec(ctx, s.pubExec)); err != nil {
				h.log.Warn("스페이스 정리 실패", "space", s.cfg.Name, "err", err)
			}
		}()
	}
	sort.Strings(ch.Added)
	sort.Strings(ch.Removed)
	sort.Strings(ch.Updated)
	if len(ch.Added)+len(ch.Removed)+len(ch.Updated) > 0 {
		h.log.Info("스페이스 목록을 다시 읽었습니다", "added", ch.Added, "removed", ch.Removed, "updated", ch.Updated)
		h.kickDirectory()
		h.emitEvent("space.updated", ch)
	}
	return ch
}

func shutdownExec(ctx context.Context, e a2asrv.AgentExecutor) error {
	if e == nil {
		return nil
	}
	if s, ok := e.(interface{ Shutdown(context.Context) error }); ok {
		return s.Shutdown(ctx)
	}
	return nil
}

// turnTracker records which task an agent session inside a space is working on in each conversation,
// so that calls the agent makes through CLI or MCP can be linked to that task.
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

func (h *Hub) currentTurn(spaceName, contextID string) (turn, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if contextID != "" {
		t, ok := h.turns[turnKey{spaceName, contextID}]
		return t, ok
	}
	var found turn
	n := 0
	for k, t := range h.turns {
		if k.space == spaceName {
			found = t
			n++
		}
	}
	return found, n == 1
}

// Close stops active agent sessions across all spaces, waiting up to ctx for running tasks.
func (h *Hub) Close(ctx context.Context) error {
	h.smu.RLock()
	var errs []error
	for _, s := range h.spaces {
		errs = append(errs, shutdownExec(ctx, s.exec), shutdownExec(ctx, s.pubExec))
	}
	h.smu.RUnlock()
	done := make(chan struct{})
	go func() {
		h.settleWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return errors.Join(errs...)
}

// SpaceURL is the A2A base URL of a space on this hub.
func (h *Hub) SpaceURL(name string) string {
	return InternalBase + SpacePath(name)
}

// SpacePath is where a space is served on the socket: /a/<name> for the user's spaces,
// /p/<peer>/<space> for other people's spaces.
func SpacePath(name string) string {
	if strings.Contains(name, "/") {
		return "/p/" + name
	}
	return "/a/" + name
}

// IsPeerRef reports whether name refers to another person's space (peer/space).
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

// Send implements executor.Caller: space `from` sends msg to space `to` through the hub's A2A endpoint.
func (h *Hub) Send(ctx context.Context, from, to string, msg *a2a.Message) (a2a.SendMessageResult, error) {
	if _, ok := h.space(from); !ok {
		return nil, fmt.Errorf("알 수 없는 발신 스페이스 %q", from)
	}
	if _, ok := h.space(to); !ok {
		return nil, fmt.Errorf("이 허브에 %q 스페이스가 없습니다", to)
	}
	client, err := NewClient(ctx, h.opts.Socket, to, Identity{Space: from})
	if err != nil {
		return nil, err
	}
	defer client.Destroy()
	return client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
}

// Identity says who is calling the hub. The zero value is the user.
type Identity struct {
	// Space is the calling space's name.
	Space string
	// Context is the calling agent session's conversation, which links the call to the task it works on.
	Context string
}

// NewClient returns an A2A client for space `to` on the hub at socket. `to` is one of the user's
// spaces (review) or another person's space from the catalog (kim/concept-artist).
func NewClient(ctx context.Context, socket, to string, as Identity) (*a2aclient.Client, error) {
	return a2aclient.NewFromEndpoints(ctx,
		[]*a2a.AgentInterface{a2a.NewAgentInterface(InternalBase+SpacePath(to), a2a.TransportProtocolHTTPJSON)},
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
	if id.Space != "" {
		req.ServiceParams.Append(SpaceHeader, id.Space)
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
	who     string // local:me, space:<name>, hub:<id> or anonymous
	space   string // the space's name, if an agent in one of the user's spaces calls
	context string // the calling agent session's conversation, if it said
	// remote is set for callers on the public entrance (other people's hubs).
	remote bool
	sub    string // the calling space on the other hub, as its token says
}

func callerFrom(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c
}

// identify names the caller. Reaching the socket at all means the request comes from the
// hub owner's account (the socket is 0600), so the only question is which space, if any.
func (h *Hub) identify(r *http.Request) (caller, error) {
	name := r.Header.Get(SpaceHeader)
	if name == "" {
		name = r.Header.Get(AgentHeader)
	}
	if name == "" {
		return caller{who: UserMe}, nil
	}
	if _, ok := h.space(name); !ok {
		return caller{}, fmt.Errorf("알 수 없는 스페이스 %q", name)
	}
	return caller{who: spacePrefix + name, space: name, context: r.Header.Get(ContextHeader)}, nil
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
	space string // the space this handler serves (peer/space for another person's space)
	peer  bool
}

// remoteMethods are what another hub may call on a published space.
var remoteMethods = map[string]bool{
	"SendMessage":          true,
	"SendStreamingMessage": true,
	"GetTask":              true,
	"CancelTask":           true,
	"SubscribeToTask":      true,
	"CreateTaskPushConfig": true,
	"GetTaskPushConfig":    true,
	"ListTaskPushConfigs":  true,
	"DeleteTaskPushConfig": true,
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
			// Another hub can't speak for this hub: only its hop count, maxSpend, and escrow holdId are kept.
			if who.remote && strings.HasPrefix(k, "axpace/") && k != executor.MetaHops && k != executor.MetaCredits && k != executor.MetaHoldID {
				continue
			}
			m.Metadata[k] = v
		}
		m.Metadata[executor.MetaFrom] = who.who
		if who.sub != "" {
			m.Metadata[executor.MetaFromAgent] = who.sub
		}
		// An agent inside a local space calling through CLI (`axpace send --as`) or MCP may be working
		// on a task; the hub fills parentTask and hops from its active turn.
		if who.space != "" && send.Message.TaskID == "" {
			if t, ok := c.hub.currentTurn(who.space, who.context); ok {
				m.Metadata[executor.MetaParentTask] = string(t.task)
				m.Metadata[executor.MetaHops] = t.hops + 1
			}
		}
		if hops := executor.Hops(&m); hops > c.hub.opts.MaxHops {
			return ctx, nil, fmt.Errorf("연쇄 호출이 %d단계를 넘었습니다: %w", c.hub.opts.MaxHops, a2a.ErrInvalidRequest)
		}
		if c.peer {
			// Nothing goes to another person's space unless the user confirmed it (design §4.3).
			if err := c.hub.spendProposal(ctx, c.space, &m); err != nil {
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
// published space: those run in the separate sandboxed instance, so continuing or cancelling them
// here would reach the wrong one. The user decides on them with approve/reject.
func (c *callerInterceptor) checkOwnSide(ctx context.Context, payload any) error {
	db := c.hub.opts.DB
	remoteTask := func(id a2a.TaskID) error {
		if o, err := db.Owner(ctx, c.space, id); err == nil && isRemoteOwner(o) {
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
			owners, err := db.ContextOwners(ctx, c.space, id)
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
		o, err := db.Owner(ctx, c.space, id)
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
			owners, err := db.ContextOwners(ctx, c.space, id)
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
	case *a2a.PushConfig:
		return own(p.TaskID)
	case *a2a.GetTaskPushConfigRequest:
		return own(p.TaskID)
	case *a2a.ListTaskPushConfigRequest:
		return own(p.TaskID)
	case *a2a.DeleteTaskPushConfigRequest:
		return own(p.TaskID)
	}
	return nil
}

// remoteA2ADialer returns a lazy card-fetching dialer and push-capability probe for a remote-a2a space.
func (h *Hub) remoteA2ADialer(sc config.Space) (func(context.Context, string) (executor.RemoteClient, error), func() bool) {
	var (
		mu   sync.Mutex
		card *a2a.AgentCard
	)
	resolve := func(ctx context.Context) (*a2a.AgentCard, error) {
		mu.Lock()
		c := card
		mu.Unlock()
		if c != nil {
			return c, nil
		}
		fetched, err := catalog.FetchCard(ctx, h.opts.HTTPClient, sc.URL)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		card = fetched
		mu.Unlock()
		return fetched, nil
	}
	dial := func(ctx context.Context, _ string) (executor.RemoteClient, error) {
		c, err := resolve(ctx)
		if err != nil {
			return nil, err
		}
		opts := []a2aclient.FactoryOption{
			a2aclient.WithRESTTransport(h.opts.HTTPClient),
			a2aclient.WithJSONRPCTransport(h.opts.HTTPClient),
		}
		if h.opts.Credentials != nil {
			opts = append(opts, a2aclient.WithCallInterceptors(&auth.ClientInterceptor{
				Space:      sc.Name,
				Store:      h.opts.Credentials,
				HTTPClient: h.opts.HTTPClient,
				Now:        h.opts.Now,
			}))
		}
		return a2aclient.NewFromCard(ctx, c, opts...)
	}
	canPush := func() bool {
		mu.Lock()
		c := card
		mu.Unlock()
		if c == nil {
			// Card not fetched yet; allow Dial-time check (Proxy retries without push if unsupported).
			return true
		}
		return c.Capabilities.PushNotifications
	}
	return dial, canPush
}

// --- admin API (CLI only) ---

// SpaceInfo is returned by GET /axpace/api/spaces.
type SpaceInfo struct {
	Name        string   `json:"name"`
	Runner      string   `json:"runner"`
	Cwd         string   `json:"cwd,omitempty"`
	Model       string   `json:"model,omitempty"`
	Bin         string   `json:"bin,omitempty"`
	Args        []string `json:"args,omitempty"`
	RemoteURL   string   `json:"remoteUrl,omitempty"`
	Description string   `json:"description"`
	URL         string   `json:"url"`
	// PublicURL is set for a published space: the address other people use.
	PublicURL string          `json:"publicUrl,omitempty"`
	Publish   *config.Publish `json:"publish,omitempty"`
}

// TaskInfo is returned by the task endpoints.
type TaskInfo struct {
	Space string    `json:"space"`
	Task  *a2a.Task `json:"task"`
}

// HubInfo is returned by GET /axpace/api/hub.
type HubInfo struct {
	HubID  string   `json:"hubId"`
	Socket string   `json:"socket"`
	Spaces []string `json:"spaces"`
	// PublicURL is the tunnel address of the public entrance, if open.
	PublicURL        string   `json:"publicUrl,omitempty"`
	Name             string   `json:"name,omitempty"`
	Published        []string `json:"published,omitempty"`
	RelayURL         string   `json:"relayUrl,omitempty"`
	DirectoryURL     string   `json:"directoryUrl,omitempty"`
	LedgerURL        string   `json:"ledgerUrl,omitempty"`
	PendingApprovals int      `json:"pendingApprovals"`
}

func (h *Hub) names() []string {
	h.smu.RLock()
	defer h.smu.RUnlock()
	names := make([]string, 0, len(h.spaces))
	for n := range h.spaces {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// SetRelayStatus updates the latest outbound relay tunnel status reported by GET /axpace/api/relay.
func (h *Hub) SetRelayStatus(st relay.Status) {
	h.relayMu.Lock()
	was := h.relayStatus.Connected
	h.relayStatus = st
	h.relayMu.Unlock()
	if !was && st.Connected {
		h.kickDirectory()
	}
}

// RelayStatus returns the current outbound relay tunnel status.
func (h *Hub) RelayStatus() relay.Status {
	h.relayMu.RLock()
	defer h.relayMu.RUnlock()
	return h.relayStatus
}

func (h *Hub) handleRelayStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.RelayStatus())
}

func (h *Hub) handleHub(w http.ResponseWriter, r *http.Request) {
	info := HubInfo{
		HubID:        h.opts.HubID,
		Socket:       h.opts.Socket,
		Spaces:       h.names(),
		Name:         h.opts.Public.Name,
		RelayURL:     h.RelayStatus().RelayURL,
		DirectoryURL: h.dir.config().URL,
		LedgerURL:    h.ledgerURL(),
	}
	if list, err := h.opts.DB.PendingApprovals(r.Context()); err == nil {
		info.PendingApprovals = len(list)
	}
	if h.PublicEnabled() {
		info.PublicURL = strings.TrimRight(h.opts.Public.URL, "/")
		for _, s := range h.publishedSpaces() {
			info.Published = append(info.Published, s.cfg.Name)
		}
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Hub) spaceInfo(n string, s *space) SpaceInfo {
	info := SpaceInfo{
		Name:        n,
		Runner:      s.cfg.Runner,
		Cwd:         s.cfg.Cwd,
		Model:       s.cfg.Model,
		Bin:         s.cfg.Bin,
		Args:        s.cfg.Args,
		RemoteURL:   s.cfg.URL,
		Description: s.card.Description,
		URL:         h.SpaceURL(n),
		Publish:     s.cfg.Publish,
	}
	if s.pubCard != nil {
		info.PublicURL = s.pubCard.SupportedInterfaces[0].URL
	}
	return info
}

func (h *Hub) handleSpaces(w http.ResponseWriter, r *http.Request) {
	out := []SpaceInfo{}
	for _, n := range h.names() {
		s, ok := h.space(n)
		if !ok {
			continue
		}
		out = append(out, h.spaceInfo(n, s))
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
	h.SetCustomRunners(c.CustomRunners)
	ch := h.SetSpaces(c.Spaces)
	h.SetDirectory(c.Directory)
	h.SetLedger(c.Ledger)
	writeJSON(w, http.StatusOK, ch)
}

// SetCustomRunners updates the hub's declarative custom CLI runner registry.
func (h *Hub) SetCustomRunners(m map[string]config.CustomRunner) {
	h.runnersMu.Lock()
	defer h.runnersMu.Unlock()
	if m == nil {
		h.customRunners = nil
		return
	}
	cp := make(map[string]config.CustomRunner, len(m))
	for k, v := range m {
		cp[k] = v
	}
	h.customRunners = cp
}

func (h *Hub) customRunnersSnapshot() map[string]config.CustomRunner {
	h.runnersMu.RLock()
	defer h.runnersMu.RUnlock()
	src := h.customRunners
	if src == nil {
		src = h.opts.CustomRunners
	}
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]config.CustomRunner, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func (h *Hub) handleTasks(w http.ResponseWriter, r *http.Request) {
	spaceFilter := r.URL.Query().Get("space")
	if spaceFilter == "" {
		spaceFilter = r.URL.Query().Get("agent")
	}
	q := store.Query{Agent: spaceFilter, State: a2a.TaskState(r.URL.Query().Get("state"))}
	if lim := r.URL.Query().Get("limit"); lim != "" {
		if n, err := fmt.Sscanf(lim, "%d", &q.Limit); n != 1 || err != nil {
			q.Limit = 0
		}
	}
	found, err := h.opts.DB.Find(r.Context(), q)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := make([]TaskInfo, 0, len(found))
	for _, at := range found {
		out = append(out, TaskInfo{Space: at.Agent, Task: at.Task})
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
	writeJSON(w, http.StatusOK, TaskInfo{Space: at.Agent, Task: at.Task})
}
