package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/axpace/axpace/internal/auth"
)

func TestFileStoreCRUDAndBridgePreservation(t *testing.T) {
	st := auth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err := st.Set("duet", auth.Credential{Scheme: "apiKey", Type: "apiKey", Secret: "k1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Set("duet", auth.Credential{Scheme: auth.BridgeScheme, Type: "bridge", Secret: "b1"}); err != nil {
		t.Fatal(err)
	}
	c, err := st.Get("duet", "apiKey")
	if err != nil || c.Secret != "k1" {
		t.Fatalf("Get apiKey = %+v, %v", c, err)
	}
	list, err := st.List("duet")
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	// Delete with empty scheme clears login credentials while preserving bridge token.
	if err := st.Delete("duet", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get("duet", "apiKey"); err != auth.ErrNotFound {
		t.Fatalf("apiKey should be deleted, got %v", err)
	}
	if b, err := st.Get("duet", auth.BridgeScheme); err != nil || b.Secret != "b1" {
		t.Fatalf("bridge token should remain, got %+v, %v", b, err)
	}
}

func TestInspectCard(t *testing.T) {
	card := &a2a.AgentCard{
		Name: "test",
		SecuritySchemes: a2a.NamedSecuritySchemes{
			"key":  a2a.APIKeySecurityScheme{Location: a2a.APIKeySecuritySchemeLocationHeader, Name: "X-API-Key"},
			"http": a2a.HTTPAuthSecurityScheme{Scheme: "Bearer", BearerFormat: "JWT"},
			"oauth": a2a.OAuth2SecurityScheme{
				Flows: a2a.AuthorizationCodeOAuthFlow{
					AuthorizationURL: "https://idp.example.com/auth",
					TokenURL:         "https://idp.example.com/token",
					Scopes:           map[string]string{"read": "read data"},
				},
			},
			"oidc": a2a.OpenIDConnectSecurityScheme{OpenIDConnectURL: "https://idp.example.com/.well-known/openid-configuration"},
		},
		SecurityRequirements: a2a.SecurityRequirementsOptions{
			{"oauth": {"write", "read"}},
		},
	}
	infos := auth.InspectCard(card)
	if len(infos) != 4 {
		t.Fatalf("len(infos) = %d, want 4", len(infos))
	}
	byName := map[string]auth.SchemeInfo{}
	for _, info := range infos {
		byName[info.Name] = info
	}
	if byName["key"].Type != "apiKey" || !strings.Contains(byName["key"].Details, "X-API-Key") {
		t.Fatalf("key info = %+v", byName["key"])
	}
	if byName["http"].Type != "http" || !strings.Contains(byName["http"].Details, "Bearer") {
		t.Fatalf("http info = %+v", byName["http"])
	}
	if byName["oauth"].Type != "oauth2" || len(byName["oauth"].Scopes) != 2 {
		t.Fatalf("oauth info = %+v", byName["oauth"])
	}
	if byName["oidc"].Type != "openIdConnect" {
		t.Fatalf("oidc info = %+v", byName["oidc"])
	}
}

func TestLoginAuthCodePKCE(t *testing.T) {
	var savedChallenge string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/authorize":
			q := r.URL.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
				http.Error(w, "missing PKCE", http.StatusBadRequest)
				return
			}
			savedChallenge = q.Get("code_challenge")
			redir := q.Get("redirect_uri") + "?code=auth-code-123&state=" + url.QueryEscape(q.Get("state"))
			http.Redirect(w, r, redir, http.StatusFound)
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			verifier := r.Form.Get("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if gotChallenge != savedChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "acc-pkce-1",
				"refresh_token": "ref-pkce-1",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cred, err := auth.LoginAuthCode(ctx, auth.OAuthConfig{
		SchemeName:       "oauth",
		AuthorizationURL: idp.URL + "/authorize",
		TokenURL:         idp.URL + "/token",
		ClientID:         "axpace-cli",
		Scopes:           []string{"read"},
		HTTPClient:       idp.Client(),
		OnPrompt: func(authURL, _ string) {
			go func() {
				resp, err := idp.Client().Get(authURL)
				if err == nil {
					resp.Body.Close()
				}
			}()
		},
	})
	if err != nil {
		t.Fatalf("LoginAuthCode: %v", err)
	}
	if cred.AccessToken != "acc-pkce-1" || cred.RefreshToken != "ref-pkce-1" {
		t.Fatalf("cred = %+v", cred)
	}
}

func TestLoginClientCredentialsAndDeviceCode(t *testing.T) {
	var pollCount atomic.Int32
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/device":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-123",
				"user_code":        "ABCD-1234",
				"verification_uri": "https://example.com/device",
				"expires_in":       60,
				"interval":         1,
			})
		case "/token":
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "client_credentials":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "cc-token",
					"token_type":   "Bearer",
					"expires_in":   1800,
				})
			case "urn:ietf:params:oauth:grant-type:device_code":
				if pollCount.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "dev-token",
					"refresh_token": "dev-refresh",
					"token_type":    "Bearer",
					"expires_in":    1800,
				})
			default:
				http.Error(w, "bad grant", http.StatusBadRequest)
			}
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_endpoint": "https://idp.example.com/auth",
				"token_endpoint":         "https://idp.example.com/token",
			})
		}
	}))
	defer idp.Close()

	ctx := context.Background()
	cc, err := auth.LoginClientCredentials(ctx, auth.OAuthConfig{
		SchemeName:   "svc",
		TokenURL:     idp.URL + "/token",
		ClientID:     "cid",
		ClientSecret: "csec",
		HTTPClient:   idp.Client(),
	})
	if err != nil || cc.AccessToken != "cc-token" {
		t.Fatalf("LoginClientCredentials = %+v, %v", cc, err)
	}

	var gotUserCode string
	dc, err := auth.LoginDeviceCode(ctx, auth.OAuthConfig{
		SchemeName:    "dev",
		DeviceAuthURL: idp.URL + "/device",
		TokenURL:      idp.URL + "/token",
		ClientID:      "cid",
		HTTPClient:    idp.Client(),
		OnPrompt: func(_, code string) {
			gotUserCode = code
		},
	})
	if err != nil || dc.AccessToken != "dev-token" || gotUserCode != "ABCD-1234" {
		t.Fatalf("LoginDeviceCode = %+v, code=%q, err=%v", dc, gotUserCode, err)
	}

	meta, err := auth.DiscoverOIDC(ctx, idp.Client(), idp.URL+"/.well-known/openid-configuration")
	if err != nil || meta.TokenEndpoint != "https://idp.example.com/token" {
		t.Fatalf("DiscoverOIDC = %+v, %v", meta, err)
	}
}

func TestClientInterceptorAutoRefreshAndAPIKey(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "ref-old" {
			http.Error(w, "bad refresh", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "acc-fresh",
			"refresh_token": "ref-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer idp.Close()

	st := auth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	_ = st.Set("duet", auth.Credential{
		Scheme:       "oauth",
		Type:         "oauth2",
		AccessToken:  "acc-expired",
		RefreshToken: "ref-old",
		TokenURL:     idp.URL + "/token",
		ClientID:     "cid",
		ExpiresAt:    time.Now().Add(-5 * time.Minute),
	})

	ci := &auth.ClientInterceptor{Space: "duet", Store: st, HTTPClient: idp.Client()}
	req := &a2aclient.Request{
		Card: &a2a.AgentCard{
			SecuritySchemes: a2a.NamedSecuritySchemes{
				"oauth": a2a.OAuth2SecurityScheme{
					Flows: a2a.AuthorizationCodeOAuthFlow{AuthorizationURL: "https://x/a", TokenURL: idp.URL + "/token"},
				},
			},
			SecurityRequirements: a2a.SecurityRequirementsOptions{{"oauth": {}}},
		},
		ServiceParams: a2aclient.ServiceParams{},
	}
	if _, _, err := ci.Before(context.Background(), req); err != nil {
		t.Fatalf("Before: %v", err)
	}
	gotAuth := req.ServiceParams.Get("Authorization")
	if len(gotAuth) != 1 || gotAuth[0] != "Bearer acc-fresh" {
		t.Fatalf("Authorization = %v, want [Bearer acc-fresh]", gotAuth)
	}
	persisted, err := st.Get("duet", "oauth")
	if err != nil || persisted.AccessToken != "acc-fresh" || persisted.RefreshToken != "ref-new" {
		t.Fatalf("persisted cred = %+v, %v", persisted, err)
	}
}
