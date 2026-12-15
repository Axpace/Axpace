// Package auth manages credentials for remote-a2a spaces (API keys, HTTP auth, OAuth2/OIDC tokens)
// and remote-bridge MCP connector tokens, persisting secrets in the OS keychain with a 0600 file fallback.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned when no credential exists for a space/scheme.
var ErrNotFound = errors.New("저장된 인증 정보가 없습니다")

// DefaultScheme is used when a space's card declares no named security scheme
// or when storing a manual fallback token.
const DefaultScheme = "default"

// BridgeScheme is the internal scheme name for a remote-bridge space's MCP connector token.
const BridgeScheme = "_bridge"

// ConnectorSpace is the reserved namespace in auth.Store for MCP connector Bearer tokens.
const ConnectorSpace = "_connector"

// Credential stores one authentication credential for a space and security scheme.
type Credential struct {
	Scheme       string    `json:"scheme"`
	Type         string    `json:"type"` // apiKey, http, oauth2, openIdConnect, bridge
	Secret       string    `json:"secret,omitempty"`
	AccessToken  string    `json:"accessToken,omitempty"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	TokenType    string    `json:"tokenType,omitempty"`
	TokenURL     string    `json:"tokenUrl,omitempty"`
	ClientID     string    `json:"clientId,omitempty"`
	ClientSecret string    `json:"clientSecret,omitempty"`
	Scopes       []string  `json:"scopes,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt,omitempty"`
}

// Value returns the active bearer/secret token string for use with a2aclient.AuthInterceptor.
func (c Credential) Value() string {
	if c.AccessToken != "" {
		return c.AccessToken
	}
	return c.Secret
}

// Expired reports whether an OAuth token with an expiry is expired (or within skew of expiring).
func (c Credential) Expired(now time.Time) bool {
	if c.ExpiresAt.IsZero() {
		return false
	}
	return now.Add(time.Minute).After(c.ExpiresAt)
}

// Store persists credentials keyed by (space, scheme).
type Store interface {
	Get(space, scheme string) (Credential, error)
	Set(space string, cred Credential) error
	Delete(space, scheme string) error
	List(space string) ([]Credential, error)
	Backend() string
}

// NewSecret generates a random 256-bit hex secret (for bridge tokens or push webhook tokens).
func NewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// DefaultStore returns the best credential store for the current OS and environment.
// Set AXPACE_CREDENTIAL_STORE=file to force the 0600 JSON file backend (useful for headless/tests).
func DefaultStore(home string) Store {
	filePath := filepath.Join(home, "credentials.json")
	if strings.EqualFold(os.Getenv("AXPACE_CREDENTIAL_STORE"), "file") {
		return NewFileStore(filePath)
	}
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("security"); err == nil {
			return &keychainStore{
				service:  keychainService(home),
				fallback: NewFileStore(filePath),
			}
		}
	case "linux":
		if _, err := exec.LookPath("secret-tool"); err == nil {
			return &secretToolStore{
				service:  keychainService(home),
				fallback: NewFileStore(filePath),
			}
		}
	}
	return NewFileStore(filePath)
}

func keychainService(home string) string {
	// Scope by home directory when a non-default AXPACE_HOME is used so test/alternate hubs don't collide.
	if os.Getenv("AXPACE_HOME") != "" {
		return "axpace:" + filepath.Clean(home)
	}
	return "axpace"
}

func accountKey(space, scheme string) string {
	if scheme == "" {
		scheme = DefaultScheme
	}
	return space + "/" + scheme
}

// --- 0600 file store (also stores the index of schemes for OS keychains) ---

// FileStore keeps credentials in a single 0600 JSON file.
type FileStore struct {
	path string
	mu   sync.Mutex
}

// NewFileStore creates a FileStore backed by path.
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

func (f *FileStore) Backend() string { return "file (" + f.path + ")" }

func (f *FileStore) loadLocked() (map[string]Credential, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Credential{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return map[string]Credential{}, nil
	}
	var m map[string]Credential
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("credentials.json 파싱 실패: %w", err)
	}
	if m == nil {
		m = map[string]Credential{}
	}
	return m, nil
}

func (f *FileStore) saveLocked(m map[string]Credential) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *FileStore) Get(space, scheme string) (Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.loadLocked()
	if err != nil {
		return Credential{}, err
	}
	c, ok := m[accountKey(space, scheme)]
	if !ok {
		return Credential{}, ErrNotFound
	}
	return c, nil
}

func (f *FileStore) Set(space string, cred Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cred.Scheme == "" {
		cred.Scheme = DefaultScheme
	}
	cred.UpdatedAt = time.Now().UTC()
	m, err := f.loadLocked()
	if err != nil {
		return err
	}
	m[accountKey(space, cred.Scheme)] = cred
	return f.saveLocked(m)
}

func (f *FileStore) Delete(space, scheme string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.loadLocked()
	if err != nil {
		return err
	}
	if scheme == "" {
		prefix := space + "/"
		deleted := false
		for k := range m {
			if strings.HasPrefix(k, prefix) && !strings.HasSuffix(k, "/"+BridgeScheme) {
				delete(m, k)
				deleted = true
			}
		}
		if !deleted {
			return ErrNotFound
		}
		return f.saveLocked(m)
	}
	k := accountKey(space, scheme)
	if _, ok := m[k]; !ok {
		return ErrNotFound
	}
	delete(m, k)
	return f.saveLocked(m)
}

func (f *FileStore) List(space string) ([]Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.loadLocked()
	if err != nil {
		return nil, err
	}
	prefix := space + "/"
	var out []Credential
	for k, c := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out, nil
}

// --- macOS Keychain backend (`security`) ---

type keychainStore struct {
	service  string
	fallback *FileStore
	mu       sync.Mutex
}

func (k *keychainStore) Backend() string { return "macOS Keychain" }

// indexPath records non-secret metadata (which scheme names exist per space) so List works cleanly
// without enumerating the entire login keychain.
func (k *keychainStore) indexPath() string {
	return filepath.Join(filepath.Dir(k.fallback.path), "credentials.index.json")
}

func (k *keychainStore) readIndexLocked() map[string][]string {
	b, err := os.ReadFile(k.indexPath())
	if err != nil {
		return map[string][]string{}
	}
	var idx map[string][]string
	if json.Unmarshal(b, &idx) != nil || idx == nil {
		return map[string][]string{}
	}
	return idx
}

func (k *keychainStore) writeIndexLocked(idx map[string][]string) {
	_ = os.MkdirAll(filepath.Dir(k.indexPath()), 0o700)
	if b, err := json.MarshalIndent(idx, "", "  "); err == nil {
		_ = os.WriteFile(k.indexPath(), b, 0o600)
	}
}

func (k *keychainStore) Get(space, scheme string) (Credential, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	acc := accountKey(space, scheme)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", k.service, "-a", acc, "-w").Output()
	if err != nil {
		// Fall back to file store if keychain is locked/unavailable or item was stored there.
		if c, ferr := k.fallback.Get(space, scheme); ferr == nil {
			return c, nil
		}
		return Credential{}, ErrNotFound
	}
	var c Credential
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &c); err != nil {
		return Credential{}, err
	}
	return c, nil
}

func (k *keychainStore) Set(space string, cred Credential) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if cred.Scheme == "" {
		cred.Scheme = DefaultScheme
	}
	cred.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	acc := accountKey(space, cred.Scheme)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// -U updates an existing item if present.
	cmd := exec.CommandContext(ctx, "security", "add-generic-password", "-U", "-s", k.service, "-a", acc, "-w", string(b))
	if err := cmd.Run(); err != nil {
		// Keychain unavailable (e.g., headless SSH session with locked keychain) -> fall back to 0600 file.
		return k.fallback.Set(space, cred)
	}
	idx := k.readIndexLocked()
	schemes := idx[space]
	found := false
	for _, s := range schemes {
		if s == cred.Scheme {
			found = true
			break
		}
	}
	if !found {
		idx[space] = append(schemes, cred.Scheme)
		sort.Strings(idx[space])
		k.writeIndexLocked(idx)
	}
	// Remove any stale copy in fallback file.
	_ = k.fallback.Delete(space, cred.Scheme)
	return nil
}

func (k *keychainStore) Delete(space, scheme string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if scheme == "" {
		idx := k.readIndexLocked()
		var deleted bool
		var keep []string
		for _, s := range idx[space] {
			if s == BridgeScheme {
				keep = append(keep, s)
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := exec.CommandContext(ctx, "security", "delete-generic-password", "-s", k.service, "-a", accountKey(space, s)).Run()
			cancel()
			if err == nil {
				deleted = true
			}
		}
		if len(keep) == 0 {
			delete(idx, space)
		} else {
			idx[space] = keep
		}
		k.writeIndexLocked(idx)
		if err := k.fallback.Delete(space, ""); err == nil {
			deleted = true
		}
		if !deleted {
			return ErrNotFound
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kerr := exec.CommandContext(ctx, "security", "delete-generic-password", "-s", k.service, "-a", accountKey(space, scheme)).Run()
	idx := k.readIndexLocked()
	var filtered []string
	for _, s := range idx[space] {
		if s != scheme {
			filtered = append(filtered, s)
		}
	}
	if len(filtered) == 0 {
		delete(idx, space)
	} else {
		idx[space] = filtered
	}
	k.writeIndexLocked(idx)
	ferr := k.fallback.Delete(space, scheme)
	if kerr != nil && ferr != nil {
		return ErrNotFound
	}
	return nil
}

func (k *keychainStore) List(space string) ([]Credential, error) {
	k.mu.Lock()
	idx := k.readIndexLocked()
	schemes := append([]string(nil), idx[space]...)
	k.mu.Unlock()

	byScheme := map[string]Credential{}
	if fallbackCreds, err := k.fallback.List(space); err == nil {
		for _, c := range fallbackCreds {
			byScheme[c.Scheme] = c
		}
	}
	for _, s := range schemes {
		if c, err := k.Get(space, s); err == nil {
			byScheme[c.Scheme] = c
		}
	}
	out := make([]Credential, 0, len(byScheme))
	for _, c := range byScheme {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out, nil
}

// --- Linux libsecret backend (`secret-tool`) ---

type secretToolStore struct {
	service  string
	fallback *FileStore
	mu       sync.Mutex
}

func (s *secretToolStore) Backend() string { return "Linux Secret Service (secret-tool)" }

func (s *secretToolStore) indexPath() string {
	return filepath.Join(filepath.Dir(s.fallback.path), "credentials.index.json")
}

func (s *secretToolStore) readIndexLocked() map[string][]string {
	b, err := os.ReadFile(s.indexPath())
	if err != nil {
		return map[string][]string{}
	}
	var idx map[string][]string
	if json.Unmarshal(b, &idx) != nil || idx == nil {
		return map[string][]string{}
	}
	return idx
}

func (s *secretToolStore) writeIndexLocked(idx map[string][]string) {
	_ = os.MkdirAll(filepath.Dir(s.indexPath()), 0o700)
	if b, err := json.MarshalIndent(idx, "", "  "); err == nil {
		_ = os.WriteFile(s.indexPath(), b, 0o600)
	}
}

func (s *secretToolStore) Get(space, scheme string) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "secret-tool", "lookup", "service", s.service, "account", accountKey(space, scheme)).Output()
	if err != nil {
		if c, ferr := s.fallback.Get(space, scheme); ferr == nil {
			return c, nil
		}
		return Credential{}, ErrNotFound
	}
	var c Credential
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &c); err != nil {
		return Credential{}, err
	}
	return c, nil
}

func (s *secretToolStore) Set(space string, cred Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cred.Scheme == "" {
		cred.Scheme = DefaultScheme
	}
	cred.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	acc := accountKey(space, cred.Scheme)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label", "Axpace "+acc, "service", s.service, "account", acc)
	cmd.Stdin = strings.NewReader(string(b))
	if err := cmd.Run(); err != nil {
		return s.fallback.Set(space, cred)
	}
	idx := s.readIndexLocked()
	found := false
	for _, sc := range idx[space] {
		if sc == cred.Scheme {
			found = true
			break
		}
	}
	if !found {
		idx[space] = append(idx[space], cred.Scheme)
		sort.Strings(idx[space])
		s.writeIndexLocked(idx)
	}
	_ = s.fallback.Delete(space, cred.Scheme)
	return nil
}

func (s *secretToolStore) Delete(space, scheme string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scheme == "" {
		idx := s.readIndexLocked()
		var deleted bool
		var keep []string
		for _, sc := range idx[space] {
			if sc == BridgeScheme {
				keep = append(keep, sc)
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := exec.CommandContext(ctx, "secret-tool", "clear", "service", s.service, "account", accountKey(space, sc)).Run()
			cancel()
			if err == nil {
				deleted = true
			}
		}
		if len(keep) == 0 {
			delete(idx, space)
		} else {
			idx[space] = keep
		}
		s.writeIndexLocked(idx)
		if err := s.fallback.Delete(space, ""); err == nil {
			deleted = true
		}
		if !deleted {
			return ErrNotFound
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	kerr := exec.CommandContext(ctx, "secret-tool", "clear", "service", s.service, "account", accountKey(space, scheme)).Run()
	idx := s.readIndexLocked()
	var filtered []string
	for _, sc := range idx[space] {
		if sc != scheme {
			filtered = append(filtered, sc)
		}
	}
	if len(filtered) == 0 {
		delete(idx, space)
	} else {
		idx[space] = filtered
	}
	s.writeIndexLocked(idx)
	ferr := s.fallback.Delete(space, scheme)
	if kerr != nil && ferr != nil {
		return ErrNotFound
	}
	return nil
}

func (s *secretToolStore) List(space string) ([]Credential, error) {
	s.mu.Lock()
	idx := s.readIndexLocked()
	schemes := append([]string(nil), idx[space]...)
	s.mu.Unlock()

	byScheme := map[string]Credential{}
	if fallbackCreds, err := s.fallback.List(space); err == nil {
		for _, c := range fallbackCreds {
			byScheme[c.Scheme] = c
		}
	}
	for _, sc := range schemes {
		if c, err := s.Get(space, sc); err == nil {
			byScheme[c.Scheme] = c
		}
	}
	out := make([]Credential, 0, len(byScheme))
	for _, c := range byScheme {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out, nil
}

// --- In-memory store for tests ---

// MemoryStore is an in-memory Store for unit tests.
type MemoryStore struct {
	mu    sync.Mutex
	items map[string]Credential
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]Credential{}}
}

func (m *MemoryStore) Backend() string { return "memory" }

func (m *MemoryStore) Get(space, scheme string) (Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.items[accountKey(space, scheme)]
	if !ok {
		return Credential{}, ErrNotFound
	}
	return c, nil
}

func (m *MemoryStore) Set(space string, cred Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cred.Scheme == "" {
		cred.Scheme = DefaultScheme
	}
	cred.UpdatedAt = time.Now().UTC()
	m.items[accountKey(space, cred.Scheme)] = cred
	return nil
}

func (m *MemoryStore) Delete(space, scheme string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if scheme == "" {
		prefix := space + "/"
		deleted := false
		for k := range m.items {
			if strings.HasPrefix(k, prefix) && !strings.HasSuffix(k, "/"+BridgeScheme) {
				delete(m.items, k)
				deleted = true
			}
		}
		if !deleted {
			return ErrNotFound
		}
		return nil
	}
	k := accountKey(space, scheme)
	if _, ok := m.items[k]; !ok {
		return ErrNotFound
	}
	delete(m.items, k)
	return nil
}

func (m *MemoryStore) List(space string) ([]Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := space + "/"
	var out []Credential
	for k, c := range m.items {
		if strings.HasPrefix(k, prefix) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out, nil
}
