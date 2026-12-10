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
var PlannedKinds = map[string]string{
	KindRemoteA2A:    "4단계",
	KindRemoteBridge: "5단계",
	KindHuman:        "4단계",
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
	// URL of a remote-a2a agent (step 4).
	URL string `yaml:"url,omitempty"`
}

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
	TCP     string  `yaml:"tcp,omitempty"`
	MaxHops int     `yaml:"maxHops,omitempty"`
	Agents  []Agent `yaml:"agents"`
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
