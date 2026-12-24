// Package config loads and saves the hub's settings in ~/.axpace.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Space runners supported by Axpace.
const (
	RunnerClaude       = "claude"
	RunnerCodex        = "codex"
	RunnerAgy          = "agy"
	RunnerGemini       = "gemini"
	RunnerOpenCode     = "opencode"
	RunnerCursor       = "cursor"
	RunnerGoose        = "goose"
	RunnerAider        = "aider"
	RunnerExec         = "exec"
	RunnerMailbox      = "mailbox"
	RunnerEcho         = "echo"
	RunnerRemoteA2A    = "remote-a2a"
	RunnerRemoteBridge = "remote-bridge"
	RunnerHuman        = "human"
)

// BuiltinCLIRunners lists all built-in local CLI agent runners executed by the hub.
var BuiltinCLIRunners = []string{
	RunnerClaude,
	RunnerCodex,
	RunnerAgy,
	RunnerGemini,
	RunnerOpenCode,
	RunnerCursor,
	RunnerGoose,
	RunnerAider,
	RunnerExec,
}

// SupportedRunners lists all built-in runners the hub can execute.
var SupportedRunners = []string{
	RunnerClaude,
	RunnerCodex,
	RunnerAgy,
	RunnerGemini,
	RunnerOpenCode,
	RunnerCursor,
	RunnerGoose,
	RunnerAider,
	RunnerExec,
	RunnerMailbox,
	RunnerEcho,
	RunnerRemoteA2A,
	RunnerRemoteBridge,
	RunnerHuman,
}

// PlannedRunners lists runners reserved for future phases (currently empty; all step 5 runners are supported).
var PlannedRunners = map[string]string{}

// IsBuiltinCLIRunner reports whether runner is a built-in native CLI runner.
func IsBuiltinCLIRunner(runner string) bool {
	for _, r := range BuiltinCLIRunners {
		if r == runner {
			return true
		}
	}
	return false
}

// UsesMailbox reports whether a runner receives incoming tasks via a Mailbox queue.
func UsesMailbox(runner string) bool {
	return runner == RunnerMailbox || runner == RunnerRemoteBridge || runner == RunnerHuman
}

// File names inside the home directory.
const (
	ConfigFile = "config.yaml"
	KeyFile    = "hub.key"
	// SocketFile is the hub's Unix socket. Only the owner can open it (0600),
	// which is what keeps other users and web pages out; there is no token.
	SocketFile = "axpace.sock"
	// TCPTokenFile holds the bearer token for the optional loopback TCP listener.
	TCPTokenFile = "tcp.token"
	// DBFile is the SQLite database with tasks, CLI session mappings and catalog data.
	DBFile = "axpace.db"
	// LogDir holds the background hub log (hub.log).
	LogDir = "logs"
	// WorkDir holds the isolated folders for external requests to published spaces: work/<space>/<conversation>.
	WorkDir = "work"
	// FilesDir holds files received from peers or attached to incoming requests.
	FilesDir = "files"
	// RunnersDir holds user-defined YAML CLI runner definitions (<home>/runners/*.yaml).
	RunnersDir = "runners"
)

// Space is one dedicated workspace registered on this hub.
// Each request sent to a Space runs an Agent session inside it (using Runner).
type Space struct {
	Name        string `yaml:"name" json:"name"`
	Runner      string `yaml:"runner" json:"runner"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Cwd is the working folder of this Space. Agent sessions run here (owner calls).
	Cwd string `yaml:"cwd,omitempty" json:"cwd,omitempty"`
	// Model optionally overrides the model passed to the CLI runner.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// Bin optionally overrides the executable path for a CLI runner.
	Bin string `yaml:"bin,omitempty" json:"bin,omitempty"`
	// Args optionally passes extra CLI arguments to the runner (supports templates in exec/custom runners).
	Args []string `yaml:"args,omitempty" json:"args,omitempty"`
	// URL of a remote-a2a space (step 5).
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
	// Publish makes the space available to other people through the public entrance. Nil: private.
	Publish *Publish `yaml:"publish,omitempty" json:"publish,omitempty"`
}

// DefaultPublishPrice is the default mutual-exchange credit price per request
// when publishing a Space on a hub connected to a central credit ledger.
// Setting --price 0 keeps the Space completely free.
const DefaultPublishPrice = 10

// Publish describes how a space is offered to other people (design §5.1, §6.3).
type Publish struct {
	// Skill is what agents in this space do, in one line; it goes on the public card.
	Skill string `yaml:"skill,omitempty" json:"skill,omitempty"`
	// Tags help other people find it (e.g. art, character).
	Tags []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	// Output lists the MIME types the space can return (e.g. image/png). Default text/plain.
	Output []string `yaml:"output,omitempty" json:"output,omitempty"`
	// Input lists the MIME types it accepts. Default text/plain.
	Input []string `yaml:"input,omitempty" json:"input,omitempty"`
	// Examples of requests, shown on the card.
	Examples []string `yaml:"examples,omitempty" json:"examples,omitempty"`
	// Approval decides what happens to requests from other people.
	Approval Approval `yaml:"approval" json:"approval"`
	// Price is the credit price per request.
	Price int `yaml:"price,omitempty" json:"price,omitempty"`
	// Isolation configures OS or container isolation for external requests to published CLI spaces.
	Isolation *Isolation `yaml:"isolation,omitempty" json:"isolation,omitempty"`
}

// Isolation modes for external requests to published CLI spaces (claude/codex).
const (
	IsolationProcess   = "process"
	IsolationSandbox   = "sandbox"
	IsolationContainer = "container"
)

// Default isolation settings.
const (
	DefaultIsolationNetwork   = "none"
	DefaultIsolationMemory    = "2g"
	DefaultIsolationCPUs      = "2"
	DefaultIsolationPIDsLimit = 256
)

// Isolation controls how external requests to a published CLI space are sandboxed.
type Isolation struct {
	// Mode is process (default, CLI/folder restriction), sandbox (macOS sandbox-exec / Linux bwrap),
	// or container (Docker/Podman).
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
	// Runtime selects the container engine when Mode is container: "" (auto: docker then podman), docker, or podman.
	Runtime string `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	// Image is the container image used when Mode is container.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Network controls network access in sandbox and container modes: none (default) or bridge.
	Network string `yaml:"network,omitempty" json:"network,omitempty"`
	// Memory caps container memory (e.g. 2g). Default 2g.
	Memory string `yaml:"memory,omitempty" json:"memory,omitempty"`
	// CPUs caps container CPU quota (e.g. 2). Default 2.
	CPUs string `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	// PIDsLimit caps processes inside the container. Default 256.
	PIDsLimit int `yaml:"pidsLimit,omitempty" json:"pidsLimit,omitempty"`
	// ReadOnly mounts the container root filesystem read-only (default true).
	ReadOnly *bool `yaml:"readOnly,omitempty" json:"readOnly,omitempty"`
	// PassEnv lists host environment variable names explicitly forwarded into the container.
	PassEnv []string `yaml:"passEnv,omitempty" json:"passEnv,omitempty"`
}

// EffectiveMode returns the active isolation mode, defaulting to process.
func (iso *Isolation) EffectiveMode() string {
	if iso == nil || iso.Mode == "" {
		return IsolationProcess
	}
	return iso.Mode
}

// IsReadOnly reports whether the container root filesystem is mounted read-only.
func (iso Isolation) IsReadOnly() bool {
	if iso.ReadOnly == nil {
		return true
	}
	return *iso.ReadOnly
}

// Clone returns a deep copy of iso (or nil if iso is nil).
func (iso *Isolation) Clone() *Isolation {
	if iso == nil {
		return nil
	}
	cp := *iso
	if iso.ReadOnly != nil {
		v := *iso.ReadOnly
		cp.ReadOnly = &v
	}
	if iso.PassEnv != nil {
		cp.PassEnv = append([]string(nil), iso.PassEnv...)
	}
	return &cp
}

// WithDefaults fills unset isolation fields with safe defaults.
func (iso Isolation) WithDefaults() Isolation {
	if iso.Mode == "" {
		iso.Mode = IsolationProcess
	}
	if iso.Network == "" {
		iso.Network = DefaultIsolationNetwork
	}
	if iso.Memory == "" {
		iso.Memory = DefaultIsolationMemory
	}
	if iso.CPUs == "" {
		iso.CPUs = DefaultIsolationCPUs
	}
	if iso.PIDsLimit <= 0 {
		iso.PIDsLimit = DefaultIsolationPIDsLimit
	}
	if iso.ReadOnly == nil {
		ro := true
		iso.ReadOnly = &ro
	}
	return iso
}

var (
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	memoryRe  = regexp.MustCompile(`^[1-9][0-9]*[bBkKmMgG]?$`)
)

// ValidateIsolation checks an optional Isolation configuration.
func ValidateIsolation(iso *Isolation) error {
	if iso == nil {
		return nil
	}
	switch iso.Mode {
	case "", IsolationProcess, IsolationSandbox, IsolationContainer:
	default:
		return fmt.Errorf("격리 모드 %q: process, sandbox, container 중 하나여야 합니다", iso.Mode)
	}
	switch iso.Network {
	case "", "none", "bridge":
	default:
		return fmt.Errorf("격리 네트워크 %q: none 또는 bridge여야 합니다", iso.Network)
	}
	switch iso.Runtime {
	case "", "docker", "podman":
	default:
		return fmt.Errorf("컨테이너 런타임 %q: docker 또는 podman이어야 합니다", iso.Runtime)
	}
	if iso.PIDsLimit < 0 {
		return fmt.Errorf("컨테이너 PID 한도 %d: 0 이상이어야 합니다", iso.PIDsLimit)
	}
	if iso.Memory != "" && !memoryRe.MatchString(iso.Memory) {
		return fmt.Errorf("컨테이너 메모리 값 %q가 올바르지 않습니다 (예: 512m, 2g)", iso.Memory)
	}
	if iso.CPUs != "" {
		v, err := strconv.ParseFloat(iso.CPUs, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return fmt.Errorf("컨테이너 CPU 값 %q는 0보다 큰 수여야 합니다", iso.CPUs)
		}
	}
	if iso.Image != "" && (strings.HasPrefix(iso.Image, "-") || strings.ContainsAny(iso.Image, " \t\r\n")) {
		return fmt.Errorf("컨테이너 이미지 값 %q가 올바르지 않습니다", iso.Image)
	}
	for _, name := range iso.PassEnv {
		if !envNameRe.MatchString(name) {
			return fmt.Errorf("전달 환경 변수 이름 %q가 올바르지 않습니다", name)
		}
		if strings.HasPrefix(name, "AXPACE_") {
			return fmt.Errorf("Axpace 내부 환경 변수 %q는 컨테이너로 전달할 수 없습니다", name)
		}
	}
	if iso.Mode == IsolationContainer && strings.TrimSpace(iso.Image) == "" {
		return errors.New("컨테이너 격리 모드(container)에는 이미지(--container-image)가 필요합니다")
	}
	return nil
}

// Approval actions.
const (
	ApproveAuto   = "auto"
	ApproveManual = "manual"
	ApproveDeny   = "deny"
)

// Approval is the approval policy of a published space.
type Approval struct {
	// Default applies when no rule matches: auto, manual (default) or deny.
	Default string `yaml:"default,omitempty" json:"default,omitempty"`
	// Rules are checked in order; the first that matches decides.
	Rules  []ApprovalRule `yaml:"rules,omitempty" json:"rules,omitempty"`
	Limits Limits         `yaml:"limits,omitempty" json:"limits,omitempty"`
}

// ApprovalRule matches requests by sender: a hub ID (hub:7f3a...), "anonymous" or "*".
type ApprovalRule struct {
	From   string `yaml:"from" json:"from"`
	Action string `yaml:"action" json:"action"`
}

// Limits cap how much work other people can ask for.
type Limits struct {
	// PerPeerPerDay is how many requests one hub may send in 24 hours (default 20).
	PerPeerPerDay int `yaml:"perPeerPerDay,omitempty" json:"perPeerPerDay,omitempty"`
	// Concurrent is how many requests run at once (default 2).
	Concurrent int `yaml:"concurrent,omitempty" json:"concurrent,omitempty"`
	// MaxInputMB caps the size of one request (default 20).
	MaxInputMB int `yaml:"maxInputMB,omitempty" json:"maxInputMB,omitempty"`
	// PendingHours is how long a request waits for manual approval before it is rejected (default 72).
	PendingHours int `yaml:"pendingHours,omitempty" json:"pendingHours,omitempty"`
}

// Default limits.
const (
	DefaultPerPeerPerDay = 20
	DefaultConcurrent    = 2
	DefaultMaxInputMB    = 20
	DefaultPendingHours  = 72
)

// WithDefaults fills unset limits.
func (l Limits) WithDefaults() Limits {
	if l.PerPeerPerDay <= 0 {
		l.PerPeerPerDay = DefaultPerPeerPerDay
	}
	if l.Concurrent <= 0 {
		l.Concurrent = DefaultConcurrent
	}
	if l.MaxInputMB <= 0 {
		l.MaxInputMB = DefaultMaxInputMB
	}
	if l.PendingHours <= 0 {
		l.PendingHours = DefaultPendingHours
	}
	return l
}

// Decide returns the action for a request from sender (a hub ID or "anonymous").
func (a Approval) Decide(sender string) string {
	for _, r := range a.Rules {
		if r.From == sender || r.From == "*" {
			return r.Action
		}
	}
	if a.Default == "" {
		return ApproveManual
	}
	return a.Default
}

// ValidateAction checks an approval action.
func ValidateAction(s string) error {
	switch s {
	case ApproveAuto, ApproveManual, ApproveDeny:
		return nil
	}
	return fmt.Errorf("승인 방식 %q: auto, manual, deny 중 하나여야 합니다", s)
}

// Public configures the public entrance other people's hubs reach through the user's tunnel.
type Public struct {
	// URL is the address of the user's tunnel (e.g. https://my-hub.example.com). Without it the
	// public entrance stays closed.
	URL string `yaml:"url,omitempty"`
	// Listen is where the public entrance listens; point the tunnel at it. Default 127.0.0.1:7780.
	Listen string `yaml:"listen,omitempty"`
	// Name is how this hub introduces itself to peers (e.g. kim). Optional.
	Name string `yaml:"name,omitempty"`
	// Anonymous is the policy for requests without a hub signature: deny (default), manual or auto.
	Anonymous string `yaml:"anonymous,omitempty"`
}

// DefaultPublicListen is where the public entrance listens unless configured.
const DefaultPublicListen = "127.0.0.1:7780"

// Config is the content of config.yaml.
type Config struct {
	// Socket overrides the socket path (default: <home>/axpace.sock).
	Socket string `yaml:"socket,omitempty"`
	// TCP optionally opens a loopback TCP listener (e.g. 127.0.0.1:7777) for ordinary
	// A2A tools that cannot use a Unix socket. It requires the token in tcp.token. Off by default.
	TCP     string `yaml:"tcp,omitempty"`
	MaxHops int    `yaml:"maxHops,omitempty"`
	// Public is the public entrance for published spaces.
	Public Public `yaml:"public,omitempty"`
	// Relay configures an outbound-tunnel relay server (step 6).
	Relay Relay `yaml:"relay,omitempty"`
	// Platform configures the Axpace web platform pairing URL.
	Platform Platform `yaml:"platform,omitempty"`
	// Directory is the central directory of hubs (design §7.5).
	Directory Directory `yaml:"directory,omitempty"`
	// Ledger is the central credit ledger used to settle dual-signed task receipts (step 6).
	Ledger Ledger  `yaml:"ledger,omitempty"`
	Spaces []Space `yaml:"spaces"`
	// CustomRunners holds declarative CLI runners loaded from <home>/runners/*.yaml.
	CustomRunners map[string]CustomRunner `yaml:"-"`
}

// Platform configures the Axpace web platform endpoint used for `axpace login`.
type Platform struct {
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
}

// Ledger configures a central credit ledger server.
type Ledger struct {
	URL string `yaml:"url,omitempty" json:"url,omitempty"`
}

// Relay configures an Axpace relay server so the hub gets a public URL (https://relay/h/<hub-id>)
// using only an outbound WebSocket connection, without running a separate tunnel tool.
type Relay struct {
	URL     string `yaml:"url,omitempty" json:"url,omitempty"`
	Control bool   `yaml:"control,omitempty" json:"control,omitempty"`
}

// Directory configures the central directory: a phone book of hubs and their published spaces.
type Directory struct {
	// URL is the directory's address (e.g. https://directory.axpace.app). Empty: uses default unless Disabled.
	URL string `yaml:"url,omitempty"`
	// Disabled opts out of the default official directory (`axpace directory off`).
	Disabled bool `yaml:"disabled,omitempty"`
	// Unlisted keeps this hub out of the directory while still searching it.
	Unlisted bool `yaml:"unlisted,omitempty"`
}

// EffectiveURL resolves the active directory URL: AXPACE_DIRECTORY env ("off" disables),
// then Disabled flag, then explicit URL, then defaultURL.
func (d Directory) EffectiveURL(defaultURL string) string {
	if env := strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY")); env != "" {
		if strings.EqualFold(env, "off") || strings.EqualFold(env, "none") {
			return ""
		}
		return strings.TrimRight(env, "/")
	}
	if d.Disabled {
		return ""
	}
	if strings.TrimSpace(d.URL) != "" {
		return strings.TrimRight(strings.TrimSpace(d.URL), "/")
	}
	return strings.TrimRight(strings.TrimSpace(defaultURL), "/")
}

// DefaultMaxHops limits how deep space-to-space call chains can go.
const DefaultMaxHops = 5

// Home returns the hub's home directory: $AXPACE_HOME or ~/.axpace.
func Home() (string, error) {
	if h := os.Getenv("AXPACE_HOME"); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".axpace"), nil
}

// SocketPath returns where the hub listens: $AXPACE_SOCKET, then config, then <home>/axpace.sock.
func SocketPath(home string, c *Config) string {
	if s := os.Getenv("AXPACE_SOCKET"); s != "" {
		return s
	}
	if c != nil && c.Socket != "" {
		return c.Socket
	}
	return filepath.Join(home, SocketFile)
}

// ErrNotInitialized is returned when config.yaml does not exist.
var ErrNotInitialized = errors.New("axpace가 초기화되지 않았습니다. 먼저 `axpace init`을 실행하세요")

// Load reads config.yaml from home (migrating legacy `agents:` entries into `spaces:` in memory).
func Load(home string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(home, ConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotInitialized
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if len(c.Spaces) == 0 {
		var legacy struct {
			Agents []struct {
				Name        string   `yaml:"name"`
				Kind        string   `yaml:"kind"`
				Description string   `yaml:"description"`
				Cwd         string   `yaml:"cwd"`
				URL         string   `yaml:"url"`
				Publish     *Publish `yaml:"publish"`
			} `yaml:"agents"`
		}
		if yaml.Unmarshal(b, &legacy) == nil && len(legacy.Agents) > 0 {
			for _, a := range legacy.Agents {
				runner := a.Kind
				if runner == "local" {
					runner = RunnerMailbox
				}
				c.Spaces = append(c.Spaces, Space{
					Name: a.Name, Runner: runner, Description: a.Description,
					Cwd: a.Cwd, URL: a.URL, Publish: a.Publish,
				})
			}
		}
	}
	if c.MaxHops <= 0 {
		c.MaxHops = DefaultMaxHops
	}
	custom, err := LoadCustomRunners(home)
	if err != nil {
		return nil, err
	}
	c.CustomRunners = custom
	return &c, nil
}

// Save writes config.yaml to home.
func Save(home string, c *Config) error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(home, ConfigFile), b, 0o600)
}

// Find returns the space with the given name, or nil.
func (c *Config) Find(name string) *Space {
	for i := range c.Spaces {
		if c.Spaces[i].Name == name {
			return &c.Spaces[i]
		}
	}
	return nil
}

// Remove deletes the space with the given name and reports whether it existed.
func (c *Config) Remove(name string) bool {
	for i := range c.Spaces {
		if c.Spaces[i].Name == name {
			c.Spaces = append(c.Spaces[:i], c.Spaces[i+1:]...)
			return true
		}
	}
	return false
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidatePeerName checks a name for a peer (another person's hub) in the catalog.
func ValidatePeerName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("피어 이름 %q: 소문자, 숫자, '-'만 쓸 수 있습니다 (최대 63자)", name)
	}
	return nil
}

// reservedNames cannot be used for spaces.
var reservedNames = map[string]bool{"me": true, "axpace": true}

// ValidateName checks that name can be used in /s/{name} URLs.
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("스페이스 이름 %q: 소문자, 숫자, '-'만 쓸 수 있습니다 (최대 63자)", name)
	}
	if reservedNames[name] {
		return fmt.Errorf("스페이스 이름 %q는 예약되어 있습니다", name)
	}
	return nil
}

// IsCLIRunner reports whether runner is a built-in CLI runner or a configured custom YAML runner.
func (c *Config) IsCLIRunner(runner string) bool {
	if IsBuiltinCLIRunner(runner) {
		return true
	}
	if c != nil && c.CustomRunners != nil {
		_, ok := c.CustomRunners[runner]
		return ok
	}
	return false
}

// ValidateRunner checks that runner is known (built-in or configured custom runner).
func (c *Config) ValidateRunner(runner string) error {
	if ValidateRunner(runner) == nil {
		return nil
	}
	if c != nil && c.CustomRunners != nil {
		if _, ok := c.CustomRunners[runner]; ok {
			return nil
		}
	}
	return ValidateRunner(runner)
}

// ValidateRunner checks that runner is known and implemented.
func ValidateRunner(runner string) error {
	for _, r := range SupportedRunners {
		if r == runner {
			return nil
		}
	}
	if step, ok := PlannedRunners[runner]; ok {
		return fmt.Errorf("러너 %q는 %s에서 지원할 예정입니다", runner, step)
	}
	return fmt.Errorf("알 수 없는 러너 %q (지원: %v)", runner, SupportedRunners)
}
