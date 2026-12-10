package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTokenRoundTripAndRejects(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now()
	aud := "https://kim.example.com/a/artist"
	exact := func(a string) bool { return a == aud }

	tok, err := SignToken(priv, aud, "claude", now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := VerifyToken(tok, exact, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Iss != HubIDOf(priv) || c.Sub != "claude" {
		t.Fatalf("claims = %+v", c)
	}

	cases := map[string]func() (string, time.Time){
		"expired":     func() (string, time.Time) { return tok, now.Add(10 * time.Minute) },
		"future":      func() (string, time.Time) { return tok, now.Add(-10 * time.Minute) },
		"other aud":   func() (string, time.Time) { t2, _ := SignToken(priv, aud+"x", "", now); return t2, now },
		"bad sig":     func() (string, time.Time) { return tok[:len(tok)-4] + "AAAA", now },
		"garbage":     func() (string, time.Time) { return "a.b", now },
		"swapped key": func() (string, time.Time) { return swapKey(t, tok, other), now },
		"claims of B": func() (string, time.Time) { return forgeIss(t, tok, HubIDOf(other)), now },
	}
	for name, mk := range cases {
		tk, at := mk()
		if _, err := VerifyToken(tk, exact, at); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// swapKey puts another key in the header without re-signing.
func swapKey(t *testing.T, tok string, k ed25519.PrivateKey) string {
	parts := strings.Split(tok, ".")
	var h tokenHeader
	b, _ := base64.RawURLEncoding.DecodeString(parts[0])
	_ = json.Unmarshal(b, &h)
	h.JWK = PublicJWK(k.Public().(ed25519.PublicKey))
	nb, _ := json.Marshal(h)
	return base64.RawURLEncoding.EncodeToString(nb) + "." + parts[1] + "." + parts[2]
}

// forgeIss claims another hub ID without its key.
func forgeIss(t *testing.T, tok, iss string) string {
	parts := strings.Split(tok, ".")
	var c Claims
	b, _ := base64.RawURLEncoding.DecodeString(parts[1])
	_ = json.Unmarshal(b, &c)
	c.Iss = iss
	nb, _ := json.Marshal(c)
	return parts[0] + "." + base64.RawURLEncoding.EncodeToString(nb) + "." + parts[2]
}
