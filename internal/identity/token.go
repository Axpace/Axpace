package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Hubs prove who they are to each other with short tokens signed by the hub key (design §7.2),
// like a stamped pass that is good for one door and five minutes.
//
// The token is a JWT (EdDSA). Its header carries the signer's public key, and the hub ID is the
// fingerprint of that key, so the receiver needs no lookup: a token whose key does not match its
// hub ID is rejected. A hub without a public URL can therefore still sign requests.

// TokenTTL is how long a request token stays valid.
const TokenTTL = 5 * time.Minute

// clockSkew tolerates clocks of two hubs that differ a little.
const clockSkew = time.Minute

// JWK is an Ed25519 public key in JSON Web Key form, as served at /axpace/jwks.json.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
}

// JWKS is a JSON Web Key Set.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// PublicJWK returns the hub's public key as a JWK whose kid is the hub ID.
func PublicJWK(pub ed25519.PublicKey) JWK {
	return JWK{Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub), Kid: HubID(pub), Alg: "EdDSA", Use: "sig"}
}

// Key decodes the JWK's public key.
func (k JWK) Key() (ed25519.PublicKey, error) {
	if k.Kty != "OKP" || k.Crv != "Ed25519" {
		return nil, fmt.Errorf("Ed25519 키가 아닙니다 (kty=%s crv=%s)", k.Kty, k.Crv)
	}
	b, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("잘못된 Ed25519 공개 키")
	}
	return ed25519.PublicKey(b), nil
}

// KeyFor returns the key of the set whose fingerprint is hubID.
func (s JWKS) KeyFor(hubID string) (ed25519.PublicKey, error) {
	for _, k := range s.Keys {
		pub, err := k.Key()
		if err != nil {
			continue
		}
		if HubID(pub) == hubID {
			return pub, nil
		}
	}
	return nil, fmt.Errorf("%s의 키가 없습니다", hubID)
}

// Claims are the contents of a request token.
type Claims struct {
	// Iss is the calling hub's ID.
	Iss string `json:"iss"`
	// Sub names the calling agent on that hub (informational).
	Sub string `json:"sub,omitempty"`
	// Aud is the URL of the agent the request is for.
	Aud string `json:"aud"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
	// Jti makes every token unique, so a copied token can't be used twice.
	Jti string `json:"jti"`
}

type tokenHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
	JWK JWK    `json:"jwk"`
}

// SignToken makes a request token for the agent at aud, valid for TokenTTL.
func SignToken(priv ed25519.PrivateKey, aud, sub string, now time.Time) (string, error) {
	pub := priv.Public().(ed25519.PublicKey)
	id := HubID(pub)
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	h, err := json.Marshal(tokenHeader{Alg: "EdDSA", Typ: "JWT", Kid: id, JWK: PublicJWK(pub)})
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(Claims{Iss: id, Sub: sub, Aud: aud, Iat: now.Unix(), Exp: now.Add(TokenTTL).Unix(), Jti: hex.EncodeToString(jti)})
	if err != nil {
		return "", err
	}
	input := b64(h) + "." + b64(c)
	return input + "." + b64(ed25519.Sign(priv, []byte(input))), nil
}

// ErrBadToken is wrapped by every token verification failure.
var ErrBadToken = errors.New("허브 서명 토큰이 올바르지 않습니다")

// VerifyToken checks a request token's signature and times and that it is meant for an agent
// accepted by audOK. It returns the claims; Iss is the verified hub ID.
func VerifyToken(tok string, audOK func(aud string) bool, now time.Time) (*Claims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: 형식", ErrBadToken)
	}
	var h tokenHeader
	if err := unb64JSON(parts[0], &h); err != nil {
		return nil, fmt.Errorf("%w: 헤더", ErrBadToken)
	}
	if h.Alg != "EdDSA" {
		return nil, fmt.Errorf("%w: 알고리즘 %q", ErrBadToken, h.Alg)
	}
	pub, err := h.JWK.Key()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadToken, err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return nil, fmt.Errorf("%w: 서명", ErrBadToken)
	}
	var c Claims
	if err := unb64JSON(parts[1], &c); err != nil {
		return nil, fmt.Errorf("%w: 내용", ErrBadToken)
	}
	id := HubID(pub)
	if c.Iss != id || (h.Kid != "" && h.Kid != id) {
		return nil, fmt.Errorf("%w: 허브 ID가 키와 맞지 않습니다", ErrBadToken)
	}
	iat, exp := time.Unix(c.Iat, 0), time.Unix(c.Exp, 0)
	switch {
	case now.After(exp.Add(clockSkew)):
		return nil, fmt.Errorf("%w: 만료됨", ErrBadToken)
	case iat.After(now.Add(clockSkew)):
		return nil, fmt.Errorf("%w: 발급 시각이 미래입니다", ErrBadToken)
	case exp.Sub(iat) > 2*TokenTTL:
		return nil, fmt.Errorf("%w: 유효 기간이 너무 깁니다", ErrBadToken)
	case c.Jti == "":
		return nil, fmt.Errorf("%w: jti 없음", ErrBadToken)
	case audOK == nil || !audOK(c.Aud):
		return nil, fmt.Errorf("%w: 다른 에이전트용 토큰입니다 (aud %s)", ErrBadToken, c.Aud)
	}
	return &c, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func unb64JSON(s string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// PrivateKey is a hub key.
type PrivateKey = ed25519.PrivateKey
