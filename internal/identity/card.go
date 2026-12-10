package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
)

// Published agent cards carry a JWS signature by the hub key (A2A card signing, design §7.1),
// like a business card with the issuer's seal. kid is the hub ID, so whoever has the hub's
// public key can check that the card came from that hub and was not changed on the way.

// CardSigner signs agent cards with the hub key. jwksURL goes into the signature header as jku.
func CardSigner(priv ed25519.PrivateKey, jwksURL string) (*a2acrypto.Signer, error) {
	return a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: priv, KeyID: HubIDOf(priv), JWKSURL: jwksURL})
}

// ErrUnsigned is returned for a card without a signature.
var ErrUnsigned = errors.New("서명이 없는 카드입니다")

// VerifyCard checks that raw (a card as received) has a valid signature by the hub whose key is
// pub. The key comes from the caller (pinned or fetched from the URL the user gave), never from
// the card itself.
func VerifyCard(ctx context.Context, raw json.RawMessage, pub ed25519.PublicKey) error {
	var card a2a.AgentCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return fmt.Errorf("카드를 읽을 수 없습니다: %w", err)
	}
	if len(card.Signatures) == 0 {
		return ErrUnsigned
	}
	want := HubID(pub)
	v := a2acrypto.NewVerifier(a2acrypto.VerifierConfig{KeyResolver: a2acrypto.KeyResolverFunc(
		func(_ context.Context, kid string) (crypto.PublicKey, error) {
			if kid != want {
				return nil, fmt.Errorf("다른 허브(%s)의 서명입니다", kid)
			}
			return pub, nil
		})})
	var errs []error
	for i := range card.Signatures {
		err := v.Verify(ctx, raw, &card.Signatures[i])
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return fmt.Errorf("카드 서명 확인 실패: %w", errors.Join(errs...))
}
