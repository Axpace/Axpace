package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// SchemeInfo summarizes one security scheme declared by an Agent Card.
type SchemeInfo struct {
	Name        string
	Type        string // apiKey, http, oauth2, openIdConnect, mutualTLS
	Description string
	Details     string
	Scopes      []string
	Scheme      a2a.SecurityScheme
}

// InspectCard returns the security schemes declared on card, sorted by name, with required scopes merged.
func InspectCard(card *a2a.AgentCard) []SchemeInfo {
	if card == nil || len(card.SecuritySchemes) == 0 {
		return nil
	}
	reqScopes := map[a2a.SecuritySchemeName][]string{}
	for _, req := range card.SecurityRequirements {
		for name, scopes := range req {
			reqScopes[name] = append(reqScopes[name], scopes...)
		}
	}
	names := make([]string, 0, len(card.SecuritySchemes))
	for name := range card.SecuritySchemes {
		names = append(names, string(name))
	}
	sort.Strings(names)
	out := make([]SchemeInfo, 0, len(names))
	for _, name := range names {
		sn := a2a.SecuritySchemeName(name)
		sc := card.SecuritySchemes[sn]
		info := SchemeInfo{
			Name:   name,
			Scopes: dedupeStrings(reqScopes[sn]),
			Scheme: sc,
		}
		switch v := sc.(type) {
		case a2a.APIKeySecurityScheme:
			info.Type = "apiKey"
			info.Description = v.Description
			loc := string(v.Location)
			if loc == "" {
				loc = "header"
			}
			info.Details = fmt.Sprintf("API Key (%s: %s)", loc, v.Name)
		case a2a.HTTPAuthSecurityScheme:
			info.Type = "http"
			info.Description = v.Description
			scheme := v.Scheme
			if scheme == "" {
				scheme = "Bearer"
			}
			info.Details = fmt.Sprintf("HTTP %s", scheme)
			if v.BearerFormat != "" {
				info.Details += " (" + v.BearerFormat + ")"
			}
		case a2a.OAuth2SecurityScheme:
			info.Type = "oauth2"
			info.Description = v.Description
			switch f := v.Flows.(type) {
			case a2a.AuthorizationCodeOAuthFlow:
				info.Details = "OAuth2 Authorization Code (PKCE)"
				if len(info.Scopes) == 0 {
					info.Scopes = mapKeys(f.Scopes)
				}
			case a2a.ClientCredentialsOAuthFlow:
				info.Details = "OAuth2 Client Credentials"
				if len(info.Scopes) == 0 {
					info.Scopes = mapKeys(f.Scopes)
				}
			case a2a.DeviceCodeOAuthFlow:
				info.Details = "OAuth2 Device Code"
				if len(info.Scopes) == 0 {
					info.Scopes = mapKeys(f.Scopes)
				}
			case a2a.PasswordOAuthFlow:
				info.Details = "OAuth2 Password"
				if len(info.Scopes) == 0 {
					info.Scopes = mapKeys(f.Scopes)
				}
			case a2a.ImplicitOAuthFlow:
				info.Details = "OAuth2 Implicit"
				if len(info.Scopes) == 0 {
					info.Scopes = mapKeys(f.Scopes)
				}
			default:
				info.Details = "OAuth2"
			}
		case a2a.OpenIDConnectSecurityScheme:
			info.Type = "openIdConnect"
			info.Description = v.Description
			info.Details = fmt.Sprintf("OpenID Connect (%s)", v.OpenIDConnectURL)
			if len(info.Scopes) == 0 {
				info.Scopes = []string{"openid"}
			}
		case a2a.MutualTLSSecurityScheme:
			info.Type = "mutualTLS"
			info.Description = v.Description
			info.Details = "Mutual TLS"
		default:
			info.Type = "unknown"
			info.Details = fmt.Sprintf("%T", sc)
		}
		out = append(out, info)
	}
	return out
}

// OAuthConfig configures an interactive or non-interactive OAuth2 login.
type OAuthConfig struct {
	SchemeName       string
	AuthorizationURL string
	TokenURL         string
	DeviceAuthURL    string
	ClientID         string
	ClientSecret     string
	Scopes           []string
	// RedirectAddr overrides the loopback callback bind address (default "127.0.0.1:0").
	RedirectAddr string
	HTTPClient   *http.Client
	// OnPrompt is called with the URL (and optional user code) for the user to visit.
	OnPrompt func(authURL, userCode string)
}

// OIDCMetadata is the subset of OpenID Connect / RFC 8414 discovery metadata we need.
type OIDCMetadata struct {
	AuthorizationEndpoint       string `json:"authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
}

// DiscoverOIDC fetches an OpenID Connect / OAuth2 authorization server discovery document.
func DiscoverOIDC(ctx context.Context, client *http.Client, metadataURL string) (OIDCMetadata, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return OIDCMetadata{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return OIDCMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OIDCMetadata{}, fmt.Errorf("OIDC 메타데이터 응답 %s", resp.Status)
	}
	var m OIDCMetadata
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return OIDCMetadata{}, err
	}
	return m, nil
}

// LoginAuthCode runs OAuth 2.0 Authorization Code flow with PKCE (S256) using a temporary loopback server.
func LoginAuthCode(ctx context.Context, cfg OAuthConfig) (Credential, error) {
	if cfg.AuthorizationURL == "" || cfg.TokenURL == "" {
		return Credential{}, errors.New("authorizationUrl과 tokenUrl이 필요합니다")
	}
	if cfg.ClientID == "" {
		return Credential{}, errors.New("OAuth2 로그인에는 --client-id가 필요합니다")
	}
	bind := cfg.RedirectAddr
	if bind == "" {
		bind = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return Credential{}, fmt.Errorf("콜백 서버를 열지 못했습니다: %w", err)
	}
	defer ln.Close()

	redirectURL := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	verifier, challenge, err := newPKCE()
	if err != nil {
		return Credential{}, err
	}
	state, err := randomHex(16)
	if err != nil {
		return Credential{}, err
	}

	oc := &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  cfg.AuthorizationURL,
			TokenURL: cfg.TokenURL,
		},
		RedirectURL: redirectURL,
		Scopes:      cfg.Scopes,
	}
	authURL := oc.AuthCodeURL(
		state,
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)

	type cbResult struct {
		code string
		err  error
	}
	ch := make(chan cbResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			desc := q.Get("error_description")
			if desc != "" {
				e += ": " + desc
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "<html><body><h2>Axpace 인증 실패</h2><p>%s</p></body></html>", e)
			select {
			case ch <- cbResult{err: errors.New(e)}:
			default:
			}
			return
		}
		if q.Get("state") != state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html><body><h2>Axpace 로그인 완료</h2><p>이 창을 닫고 터미널로 돌아가세요.</p></body></html>")
		select {
		case ch <- cbResult{code: code}:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if cfg.OnPrompt != nil {
		cfg.OnPrompt(authURL, "")
	}

	var res cbResult
	select {
	case <-ctx.Done():
		return Credential{}, ctx.Err()
	case res = <-ch:
	}
	if res.err != nil {
		return Credential{}, res.err
	}

	exCtx := ctx
	if cfg.HTTPClient != nil {
		exCtx = context.WithValue(ctx, oauth2.HTTPClient, cfg.HTTPClient)
	}
	tok, err := oc.Exchange(exCtx, res.code, oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		return Credential{}, fmt.Errorf("토큰 교환 실패: %w", err)
	}
	return tokenToCredential(cfg.SchemeName, "oauth2", cfg.TokenURL, cfg.ClientID, cfg.ClientSecret, cfg.Scopes, tok), nil
}

// LoginClientCredentials obtains an OAuth 2.0 token via client_credentials grant.
func LoginClientCredentials(ctx context.Context, cfg OAuthConfig) (Credential, error) {
	if cfg.TokenURL == "" {
		return Credential{}, errors.New("tokenUrl이 필요합니다")
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return Credential{}, errors.New("client_credentials 로그인에는 --client-id와 --client-secret이 필요합니다")
	}
	cc := &clientcredentials.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		TokenURL:     cfg.TokenURL,
		Scopes:       cfg.Scopes,
	}
	exCtx := ctx
	if cfg.HTTPClient != nil {
		exCtx = context.WithValue(ctx, oauth2.HTTPClient, cfg.HTTPClient)
	}
	tok, err := cc.Token(exCtx)
	if err != nil {
		return Credential{}, fmt.Errorf("client_credentials 토큰 발급 실패: %w", err)
	}
	return tokenToCredential(cfg.SchemeName, "oauth2", cfg.TokenURL, cfg.ClientID, cfg.ClientSecret, cfg.Scopes, tok), nil
}

// LoginDeviceCode runs the RFC 8628 OAuth 2.0 Device Authorization Grant.
func LoginDeviceCode(ctx context.Context, cfg OAuthConfig) (Credential, error) {
	if cfg.DeviceAuthURL == "" || cfg.TokenURL == "" {
		return Credential{}, errors.New("deviceAuthorizationUrl과 tokenUrl이 필요합니다")
	}
	if cfg.ClientID == "" {
		return Credential{}, errors.New("device_code 로그인에는 --client-id가 필요합니다")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	form := url.Values{"client_id": {cfg.ClientID}}
	if len(cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.DeviceAuthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Credential{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Credential{}, err
	}
	var da struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
		Error                   string `json:"error"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&da)
	resp.Body.Close()
	if err != nil {
		return Credential{}, err
	}
	if resp.StatusCode != http.StatusOK || da.Error != "" {
		return Credential{}, fmt.Errorf("디바이스 인증 시작 실패 (%s): %s", resp.Status, da.Error)
	}
	visitURL := da.VerificationURIComplete
	if visitURL == "" {
		visitURL = da.VerificationURI
	}
	if cfg.OnPrompt != nil {
		cfg.OnPrompt(visitURL, da.UserCode)
	}
	interval := time.Duration(da.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(max(da.ExpiresIn, 300)) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return Credential{}, ctx.Err()
		case <-time.After(interval):
		}
		pf := url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"device_code": {da.DeviceCode},
			"client_id":   {cfg.ClientID},
		}
		if cfg.ClientSecret != "" {
			pf.Set("client_secret", cfg.ClientSecret)
		}
		preq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(pf.Encode()))
		if err != nil {
			return Credential{}, err
		}
		preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		preq.Header.Set("Accept", "application/json")
		presp, err := client.Do(preq)
		if err != nil {
			return Credential{}, err
		}
		var tr struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			TokenType    string `json:"token_type"`
			ExpiresIn    int    `json:"expires_in"`
			Error        string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(presp.Body, 1<<20)).Decode(&tr)
		presp.Body.Close()
		switch tr.Error {
		case "":
			if tr.AccessToken == "" {
				return Credential{}, errors.New("토큰 응답에 access_token이 없습니다")
			}
			var exp time.Time
			if tr.ExpiresIn > 0 {
				exp = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
			}
			tok := &oauth2.Token{
				AccessToken:  tr.AccessToken,
				RefreshToken: tr.RefreshToken,
				TokenType:    tr.TokenType,
				Expiry:       exp,
			}
			return tokenToCredential(cfg.SchemeName, "oauth2", cfg.TokenURL, cfg.ClientID, cfg.ClientSecret, cfg.Scopes, tok), nil
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		default:
			return Credential{}, fmt.Errorf("디바이스 인증 실패: %s", tr.Error)
		}
	}
	return Credential{}, errors.New("디바이스 인증 시간이 초과되었습니다")
}

// Refresh refreshes an expired OAuth2 credential if possible, returning the updated credential.
func Refresh(ctx context.Context, client *http.Client, cred Credential) (Credential, error) {
	if cred.TokenURL == "" {
		return cred, errors.New("토큰 갱신 URL이 없어 자동 갱신할 수 없습니다")
	}
	exCtx := ctx
	if client != nil {
		exCtx = context.WithValue(ctx, oauth2.HTTPClient, client)
	}
	if cred.RefreshToken != "" {
		oc := &oauth2.Config{
			ClientID:     cred.ClientID,
			ClientSecret: cred.ClientSecret,
			Endpoint:     oauth2.Endpoint{TokenURL: cred.TokenURL},
			Scopes:       cred.Scopes,
		}
		src := oc.TokenSource(exCtx, &oauth2.Token{
			RefreshToken: cred.RefreshToken,
			Expiry:       time.Now().Add(-time.Minute),
		})
		tok, err := src.Token()
		if err != nil {
			return cred, err
		}
		if tok.RefreshToken == "" {
			tok.RefreshToken = cred.RefreshToken
		}
		return tokenToCredential(cred.Scheme, cred.Type, cred.TokenURL, cred.ClientID, cred.ClientSecret, cred.Scopes, tok), nil
	}
	if cred.ClientID != "" && cred.ClientSecret != "" {
		return LoginClientCredentials(ctx, OAuthConfig{
			SchemeName:   cred.Scheme,
			TokenURL:     cred.TokenURL,
			ClientID:     cred.ClientID,
			ClientSecret: cred.ClientSecret,
			Scopes:       cred.Scopes,
			HTTPClient:   client,
		})
	}
	return cred, errors.New("리프레시 토큰이 없습니다. 다시 로그인하세요")
}

func tokenToCredential(scheme, typ, tokenURL, clientID, clientSecret string, scopes []string, tok *oauth2.Token) Credential {
	tt := tok.TokenType
	if tt == "" {
		tt = "Bearer"
	}
	return Credential{
		Scheme:       scheme,
		Type:         typ,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tt,
		TokenURL:     tokenURL,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       scopes,
		ExpiresAt:    tok.Expiry,
	}
}

func newPKCE() (verifier, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func mapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
