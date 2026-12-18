// Package ledger implements Axpace credit settlement using dual-signed Ed25519 receipts
// and a SQLite-backed central ledger server/client (roadmap step 6, design §8).
package ledger

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/axpace/axpace/internal/identity"
)

// MetaReceipt is the A2A message metadata key carrying a provider-signed receipt on task completion.
const MetaReceipt = "axpace/credits/receipt"

const receiptDomain = "axpace/receipt/v1\x00"

// ReceiptPayload is the canonical settlement statement signed by both provider and requester hubs.
type ReceiptPayload struct {
	TaskID       string `json:"taskId"`
	RequesterHub string `json:"requesterHub"`
	ProviderHub  string `json:"providerHub"`
	Space        string `json:"space"`
	Amount       int64  `json:"amount"`
	CompletedAt  int64  `json:"completedAt"`
	LedgerURL    string `json:"ledgerUrl,omitempty"`
	HoldID       string `json:"holdId,omitempty"`
}

// Signature is a self-verifying Ed25519 signature over canonical ReceiptPayload JSON.
// The embedded JWK must hash to SignerHub (identity.HubID), so no external lookup is required.
type Signature struct {
	SignerHub string       `json:"signerHub"`
	JWK       identity.JWK `json:"jwk"`
	Sig       string       `json:"sig"`
}

// Receipt carries a settlement payload signed by the provider and co-signed by the requester.
type Receipt struct {
	Payload      ReceiptPayload `json:"payload"`
	ProviderSig  *Signature     `json:"providerSig,omitempty"`
	RequesterSig *Signature     `json:"requesterSig,omitempty"`
}

func (p ReceiptPayload) canonical() ([]byte, error) {
	if p.TaskID == "" || !identity.ValidHubID(p.RequesterHub) || !identity.ValidHubID(p.ProviderHub) {
		return nil, errors.New("영수증에 유효한 taskId, requesterHub, providerHub가 필요합니다")
	}
	if p.RequesterHub == p.ProviderHub {
		return nil, errors.New("요청자와 제공자 허브가 같을 수 없습니다")
	}
	if p.Amount <= 0 {
		return nil, errors.New("영수증 금액은 0보다 커야 합니다")
	}
	// Go's encoding/json serializes struct fields in deterministic declaration order with no spaces.
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(receiptDomain)+len(b))
	out = append(out, receiptDomain...)
	out = append(out, b...)
	return out, nil
}

// SignPayload creates an Ed25519 signature over p using priv.
func SignPayload(priv ed25519.PrivateKey, p ReceiptPayload) (*Signature, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("서명할 허브 키가 없습니다")
	}
	msg, err := p.canonical()
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	return &Signature{
		SignerHub: identity.HubID(pub),
		JWK:       identity.PublicJWK(pub),
		Sig:       base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg)),
	}, nil
}

// VerifySignature checks that sig is a valid Ed25519 signature by expectedHub over p.
func VerifySignature(p ReceiptPayload, expectedHub string, sig *Signature) error {
	if sig == nil {
		return fmt.Errorf("%s 서명이 없습니다", expectedHub)
	}
	msg, err := p.canonical()
	if err != nil {
		return err
	}
	pub, err := sig.JWK.Key()
	if err != nil {
		return fmt.Errorf("영수증 공개 키 오류: %w", err)
	}
	id := identity.HubID(pub)
	if id != expectedHub || sig.SignerHub != expectedHub {
		return fmt.Errorf("영수증 서명자 불일치: 기대=%s, 실제=%s", expectedHub, id)
	}
	rawSig, err := base64.RawURLEncoding.DecodeString(sig.Sig)
	if err != nil || !ed25519.Verify(pub, msg, rawSig) {
		return fmt.Errorf("%s 영수증 서명이 올바르지 않습니다", expectedHub)
	}
	return nil
}

// SignProvider signs the receipt as the provider hub.
func (r *Receipt) SignProvider(priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("서명할 허브 키가 없습니다")
	}
	if identity.HubIDOf(priv) != r.Payload.ProviderHub {
		return errors.New("제공자 허브 키가 영수증의 providerHub와 다릅니다")
	}
	sig, err := SignPayload(priv, r.Payload)
	if err != nil {
		return err
	}
	r.ProviderSig = sig
	return nil
}

// SignRequester co-signs the receipt as the requester hub.
func (r *Receipt) SignRequester(priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("서명할 허브 키가 없습니다")
	}
	if identity.HubIDOf(priv) != r.Payload.RequesterHub {
		return errors.New("요청자 허브 키가 영수증의 requesterHub와 다릅니다")
	}
	sig, err := SignPayload(priv, r.Payload)
	if err != nil {
		return err
	}
	r.RequesterSig = sig
	return nil
}

// VerifyProvider verifies the provider hub's signature.
func (r *Receipt) VerifyProvider() error {
	return VerifySignature(r.Payload, r.Payload.ProviderHub, r.ProviderSig)
}

// VerifyBoth verifies both provider and requester hub signatures.
func (r *Receipt) VerifyBoth() error {
	if err := r.VerifyProvider(); err != nil {
		return err
	}
	return VerifySignature(r.Payload, r.Payload.RequesterHub, r.RequesterSig)
}

// FromMetadata extracts a Receipt from an A2A message metadata map, if present.
func FromMetadata(meta map[string]any) (*Receipt, bool, error) {
	if meta == nil {
		return nil, false, nil
	}
	v, ok := meta[MetaReceipt]
	if !ok || v == nil {
		return nil, false, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, true, err
	}
	var r Receipt
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, true, err
	}
	return &r, true, nil
}
