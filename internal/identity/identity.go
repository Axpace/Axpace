// Package identity manages the hub's Ed25519 key and the local access token.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
)

// GenerateKey creates a new hub key and writes it to path as PKCS#8 PEM (0600).
// It refuses to overwrite an existing file.
func GenerateKey(path string) (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		return nil, err
	}
	return priv, nil
}

// LoadKey reads the hub key from path.
func LoadKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("hub.key: PEM 블록이 없습니다")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("hub.key: Ed25519 키가 아닙니다 (%T)", k)
	}
	return priv, nil
}

// HubID is the stable identifier of a hub: "hub:" + the first 16 hex digits of SHA-256(public key).
func HubID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "hub:" + hex.EncodeToString(sum[:8])
}

// NewToken returns a random 256-bit token as hex.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// WriteToken writes a token file (0600), refusing to overwrite.
func WriteToken(path, token string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(token + "\n")
	return err
}

// ReadToken reads a token file.
func ReadToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", fmt.Errorf("%s가 비어 있습니다", path)
	}
	return t, nil
}

// HubIDOf returns the hub ID for a private key.
func HubIDOf(priv ed25519.PrivateKey) string {
	return HubID(priv.Public().(ed25519.PublicKey))
}
