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

// Agent kinds. Only KindEcho runs in step 2; the others are reserved for later steps.
const (
	KindEcho         = "echo"
	KindLocalACP     = "local-acp"
	KindRemoteA2A    = "remote-a2a"
	KindRemoteBridge = "remote-bridge"
	KindHuman        = "human"
)

// SupportedKinds lists the kinds the hub can run now.
var SupportedKinds = []string{KindEcho}

// PlannedKinds lists kinds from the design that are not implemented yet, with the step that adds them.
var PlannedKinds = map[string]string{
	KindLocalACP:     "3단계",
	KindRemoteA2A:    "4단계",
	KindRemoteBridge: "5단계",
	KindHuman:        "3단계",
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
)

// Agent is one agent registered on this hub.
type Agent struct {
	Name        string `yaml:"name"`
	Kind        string `yaml:"kind"`
	Description string `yaml:"description,omitempty"`
	// Later steps: command for local-acp, URL for remote-a2a.
	Cmd string `yaml:"cmd,omitempty"`
	Cwd string `yaml:"cwd,omitempty"`
	URL string `yaml:"url,omitempty"`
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
