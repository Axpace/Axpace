// Package config loads and saves the hub's settings in ~/.axpace.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"
)

// Agent kinds. KindEcho and KindLocalACP run now; the others are reserved for later steps.
const (
	KindEcho         = "echo"
	KindLocalACP     = "local-acp"
	KindRemoteA2A    = "remote-a2a"
	KindRemoteBridge = "remote-bridge"
	KindHuman        = "human"
)

// SupportedKinds lists the kinds the hub can run now.
var SupportedKinds = []string{KindEcho, KindLocalACP}

// PlannedKinds lists kinds from the design that are not implemented yet, with the step that adds them.
// Other people's A2A agents are added with `axpace peer add`, not as a kind.
var PlannedKinds = map[string]string{
	KindRemoteA2A:    "5단계 (다른 사람의 에이전트는 axpace peer add로 추가하세요)",
	KindRemoteBridge: "5단계",
	KindHuman:        "이후 단계",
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
	// DBFile is the SQLite database with tasks and agent sessions.
	DBFile = "axpace.db"
	// LogDir holds the stderr of local agent processes, one file per agent.
	LogDir = "logs"
	// WorkDir holds the sandbox folders of published agents: work/<agent>/<conversation>.
	WorkDir = "work"
	// FilesDir holds files received from other people's agents: files/<task>/<name>.
	FilesDir = "files"
)

// Agent is one agent registered on this hub.
type Agent struct {
	Name        string `yaml:"name"`
	Kind        string `yaml:"kind"`
	Description string `yaml:"description,omitempty"`
	// Cmd starts a local-acp agent's ACP adapter, e.g. "claude-agent-acp" or "codex-acp".
	// Arguments are split on spaces; quote an argument with ' or " to keep spaces in it.
	Cmd string `yaml:"cmd,omitempty"`
	// Cwd is the folder a local-acp agent works in.
	Cwd string `yaml:"cwd,omitempty"`
	// Allow and Deny answer a local-acp agent's permission requests by tool kind
	// (read, edit, delete, move, search, execute, think, fetch, other; * matches anything).
	// Deny wins. Requests matching neither wait in the inbox for the user.
	Allow []string `yaml:"allow,omitempty"`
	Deny  []string `yaml:"deny,omitempty"`
	// URL of a remote-a2a agent (step 5).
	URL string `yaml:"url,omitempty"`
	// Publish makes the agent available to other people through the public entrance. Nil: private.
	Publish *Publish `yaml:"publish,omitempty"`
}

// Publish describes how an agent is offered to other people (design §5.1, §6.3).
type Publish struct {
	// Skill is what the agent does, in one line; it goes on the public card.
	Skill string `yaml:"skill,omitempty"`
	// Tags help other people's agents find it (e.g. art, character).
	Tags []string `yaml:"tags,omitempty"`
	// Output lists the MIME types the agent can return (e.g. image/png). Default text/plain.
	Output []string `yaml:"output,omitempty"`
	// Input lists the MIME types it accepts. Default text/plain.
	Input []string `yaml:"input,omitempty"`
	// Examples of requests, shown on the card.
	Examples []string `yaml:"examples,omitempty"`
	// Approval decides what happens to requests from other people.
	Approval Approval `yaml:"approval"`
	// AllowTools adds tool kinds a published local-acp agent may use without asking. By default
	// it may only read, edit, search and think inside its work folder; shell (execute) and
	// network (fetch) stay blocked unless listed here.
	AllowTools []string `yaml:"allowTools,omitempty"`
	// Price is the credit price per request. Credits are not charged yet (always 0).
	Price int `yaml:"price,omitempty"`
}

// Approval actions.
const (
	ApproveAuto   = "auto"
	ApproveManual = "manual"
	ApproveDeny   = "deny"
)

// Approval is the approval policy of a published agent.
type Approval struct {
	// Default applies when no rule matches: auto, manual (default) or deny.
	Default string `yaml:"default,omitempty"`
	// Rules are checked in order; the first that matches decides.
	Rules  []ApprovalRule `yaml:"rules,omitempty"`
	Limits Limits         `yaml:"limits,omitempty"`
}

// ApprovalRule matches requests by sender: a hub ID (hub:7f3a...), "anonymous" or "*".
type ApprovalRule struct {
	From   string `yaml:"from"`
	Action string `yaml:"action"`
}

// Limits cap how much work other people can ask for.
type Limits struct {
	// PerPeerPerDay is how many requests one hub may send in 24 hours (default 20).
	PerPeerPerDay int `yaml:"perPeerPerDay,omitempty"`
	// Concurrent is how many requests run at once (default 2).
	Concurrent int `yaml:"concurrent,omitempty"`
	// MaxInputMB caps the size of one request (default 20).
	MaxInputMB int `yaml:"maxInputMB,omitempty"`
	// PendingHours is how long a request waits for manual approval before it is rejected (default 72).
	PendingHours int `yaml:"pendingHours,omitempty"`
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

// Preset is a ready-made local-acp agent.
type Preset struct {
	Description string
	// Cmd is used when Bin is on PATH; otherwise NpxCmd runs the adapter through npx.
	Bin    string
	Cmd    string
	NpxCmd string
	// Install tells the user how to install the adapter.
	Install string
}

// Presets are the local agents Axpace knows how to start.
var Presets = map[string]Preset{
	"claude": {
		Description: "Claude Code (ACP 어댑터 claude-agent-acp)",
		Bin:         "claude-agent-acp",
		Cmd:         "claude-agent-acp",
		NpxCmd:      "npx -y @agentclientprotocol/claude-agent-acp",
		Install:     "npm i -g @agentclientprotocol/claude-agent-acp",
	},
	"codex": {
		Description: "OpenAI Codex (ACP 어댑터 codex-acp)",
		Bin:         "codex-acp",
		Cmd:         "codex-acp",
		NpxCmd:      "npx -y @zed-industries/codex-acp",
		Install:     "npm i -g @zed-industries/codex-acp (또는 brew install codex-acp)",
	},
}

// SplitCmd splits a command line on spaces, keeping quoted parts ('...' or "...") together.
func SplitCmd(s string) ([]string, error) {
	var out []string
	var cur []rune
	inArg := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur = append(cur, r)
			}
		case r == '\'' || r == '"':
			quote, inArg = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inArg {
				out = append(out, string(cur))
				cur, inArg = cur[:0], false
			}
		default:
			cur, inArg = append(cur, r), true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("명령의 따옴표가 닫히지 않았습니다: %s", s)
	}
	if inArg {
		out = append(out, string(cur))
	}
	return out, nil
}

// Config is the content of config.yaml.
type Config struct {
	// Socket overrides the socket path (default: <home>/axpace.sock).
	Socket string `yaml:"socket,omitempty"`
	// TCP optionally opens a loopback TCP listener (e.g. 127.0.0.1:7777) for ordinary
	// A2A tools that cannot use a Unix socket. It requires the token in tcp.token. Off by default.
	TCP     string `yaml:"tcp,omitempty"`
	MaxHops int    `yaml:"maxHops,omitempty"`
	// Public is the public entrance for published agents (step 4).
	Public Public `yaml:"public,omitempty"`
	// Directory is the central directory of hubs (design §7.5).
	Directory Directory `yaml:"directory,omitempty"`
	Agents    []Agent   `yaml:"agents"`
}

// Directory configures the central directory: a phone book of hubs and their published agents,
// so finding other people's agents needs no link. The hub registers its published agents there
// (when the public entrance is open) and find also searches it.
type Directory struct {
	// URL is the directory's address (e.g. https://directory.example.com). Empty: not used.
	URL string `yaml:"url,omitempty"`
	// Unlisted keeps this hub out of the directory while still searching it.
	Unlisted bool `yaml:"unlisted,omitempty"`
}

// DefaultMaxHops limits how deep agent-to-agent call chains can go.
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
// Agent processes started by the hub get AXPACE_SOCKET in their environment.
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

// Load reads config.yaml from home.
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
	if c.MaxHops <= 0 {
		c.MaxHops = DefaultMaxHops
	}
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

// Find returns the agent with the given name, or nil.
func (c *Config) Find(name string) *Agent {
	for i := range c.Agents {
		if c.Agents[i].Name == name {
			return &c.Agents[i]
		}
	}
	return nil
}

// Remove deletes the agent with the given name and reports whether it existed.
func (c *Config) Remove(name string) bool {
	for i := range c.Agents {
		if c.Agents[i].Name == name {
			c.Agents = append(c.Agents[:i], c.Agents[i+1:]...)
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

// reservedNames cannot be used for agents.
var reservedNames = map[string]bool{"me": true, "axpace": true}

// ValidateName checks that name can be used in /a/{name} URLs.
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("에이전트 이름 %q: 소문자, 숫자, '-'만 쓸 수 있습니다 (최대 63자)", name)
	}
	if reservedNames[name] {
		return fmt.Errorf("에이전트 이름 %q는 예약되어 있습니다", name)
	}
	return nil
}

// ValidateKind checks that kind is known and implemented.
func ValidateKind(kind string) error {
	for _, k := range SupportedKinds {
		if k == kind {
			return nil
		}
	}
	if step, ok := PlannedKinds[kind]; ok {
		return fmt.Errorf("kind %q는 %s에서 지원할 예정입니다", kind, step)
	}
	return fmt.Errorf("알 수 없는 kind %q (지원: %v)", kind, SupportedKinds)
}
