package platform

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
)

const (
	sessionCookieName    = "axpace_session"
	oauthStateCookieName = "axpace_oauth_state"
	sessionTTL           = 14 * 24 * time.Hour
	deviceCodeTTL        = 10 * time.Minute
	pairDomain           = "axpace/pair/v1\x00"
)

// User represents an authenticated web platform user.
type User struct {
	ID         string `json:"id"`
	Provider   string `json:"provider"`
	Email      string `json:"email,omitempty"`
	Name       string `json:"name,omitempty"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
	BuyerHubID string `json:"buyerHubId"`
	buyerKey   ed25519.PrivateKey
}

// PairedHub represents a hub paired with a user account.
type PairedHub struct {
	HubID         string    `json:"hubId"`
	Name          string    `json:"name,omitempty"`
	PairedAt      time.Time `json:"pairedAt"`
	PublicOnline  bool      `json:"publicOnline"`
	ControlOnline bool      `json:"controlOnline"`
	PublicURL     string    `json:"publicUrl"`
}

var (
	githubOAuthEndpoint = oauth2.Endpoint{
		AuthURL:  "https://github.com/login/oauth/authorize",
		TokenURL: "https://github.com/login/oauth/access_token",
	}
	googleOAuthEndpoint = oauth2.Endpoint{
		AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL: "https://oauth2.googleapis.com/token",
	}
)

func (s *Server) githubOAuthConfig() *oauth2.Config {
	if s.cfg.GitHubClientID == "" || s.cfg.GitHubClientSecret == "" {
		return nil
	}
	return &oauth2.Config{
		ClientID:     s.cfg.GitHubClientID,
		ClientSecret: s.cfg.GitHubClientSecret,
		RedirectURL:  s.cfg.URL + "/api/auth/github/callback",
		Scopes:       []string{"read:user", "user:email"},
		Endpoint:     githubOAuthEndpoint,
	}
}

func (s *Server) googleOAuthConfig() *oauth2.Config {
	if s.cfg.GoogleClientID == "" || s.cfg.GoogleClientSecret == "" {
		return nil
	}
	return &oauth2.Config{
		ClientID:     s.cfg.GoogleClientID,
		ClientSecret: s.cfg.GoogleClientSecret,
		RedirectURL:  s.cfg.URL + "/api/auth/google/callback",
		Scopes:       []string{"openid", "email", "profile"},
		Endpoint:     googleOAuthEndpoint,
	}
}

func (s *Server) handleAuthProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"github": s.githubOAuthConfig() != nil,
		"google": s.googleOAuthConfig() != nil,
		"dev":    s.cfg.AllowDevAuth,
	})
}

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AllowDevAuth {
		writeErr(w, http.StatusForbidden, errors.New("개발용 로그인(AXPACE_ALLOW_DEV_AUTH)이 꺼져 있습니다"))
		return
	}
	var req struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	req.Name = strings.TrimSpace(req.Name)
	if req.Email == "" {
		writeErr(w, http.StatusBadRequest, errors.New("email이 필요합니다"))
		return
	}
	if req.Name == "" {
		req.Name = strings.Split(req.Email, "@")[0]
	}
	user, err := s.upsertUser(r.Context(), "dev", req.Email, req.Email, req.Name, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	tok, err := s.createSession(r.Context(), user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Ensure buyer ledger account exists and issue once-per-account initial free grant.
	if err := s.ensureUserInitialGrant(r.Context(), user); err != nil {
		s.Log.Warn("초기 무료 크레딧 지급 실패", "user", user.ID, "err", err)
	}
	_, _ = s.Ledger.BalanceDirect(r.Context(), user.BuyerHubID)
	s.setSessionCookie(w, tok)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
		"user":  user,
	})
}

func (s *Server) handleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	oc := s.githubOAuthConfig()
	if oc == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("GitHub OAuth가 설정되지 않았습니다"))
		return
	}
	s.startOAuthFlow(w, r, oc)
}

func (s *Server) handleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	oc := s.googleOAuthConfig()
	if oc == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("Google OAuth가 설정되지 않았습니다"))
		return
	}
	s.startOAuthFlow(w, r, oc)
}

func (s *Server) startOAuthFlow(w http.ResponseWriter, r *http.Request, oc *oauth2.Config) {
	state := randomHex(16)
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	payload := state + "|" + nextPath
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookieName,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(payload)),
		Path:     "/api/auth/",
		MaxAge:   600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.HasPrefix(s.cfg.URL, "https://"),
	})
	http.Redirect(w, r, oc.AuthCodeURL(state), http.StatusFound)
}

func (s *Server) verifyOAuthState(w http.ResponseWriter, r *http.Request) (string, error) {
	c, err := r.Cookie(oauthStateCookieName)
	if err != nil {
		return "", errors.New("OAuth state 쿠키가 없습니다")
	}
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName, Path: "/api/auth/", MaxAge: -1, HttpOnly: true})
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return "", errors.New("잘못된 OAuth state")
	}
	wantState, nextPath, _ := strings.Cut(string(raw), "|")
	if wantState == "" || r.URL.Query().Get("state") != wantState {
		return "", errors.New("OAuth state 불일치")
	}
	return sanitizeNextPath(nextPath), nil
}

func (s *Server) handleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	oc := s.githubOAuthConfig()
	if oc == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("GitHub OAuth가 설정되지 않았습니다"))
		return
	}
	nextPath, err := s.verifyOAuthState(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		writeErr(w, http.StatusBadRequest, errors.New("OAuth code가 없습니다"))
		return
	}
	ctx := context.WithValue(r.Context(), oauth2.HTTPClient, s.HTTPClient)
	tok, err := oc.Exchange(ctx, code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	client := oc.Client(ctx, tok)
	resp, err := client.Get("https://api.github.com/user")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("GitHub user error: %s", resp.Status))
		return
	}
	var ghUser struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&ghUser); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	name := ghUser.Name
	if name == "" {
		name = ghUser.Login
	}
	user, err := s.upsertUser(r.Context(), "github", fmt.Sprintf("%d", ghUser.ID), ghUser.Email, name, ghUser.AvatarURL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.finishOAuthRedirect(w, r, user, nextPath)
}

func (s *Server) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	oc := s.googleOAuthConfig()
	if oc == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("Google OAuth가 설정되지 않았습니다"))
		return
	}
	nextPath, err := s.verifyOAuthState(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		writeErr(w, http.StatusBadRequest, errors.New("OAuth code가 없습니다"))
		return
	}
	ctx := context.WithValue(r.Context(), oauth2.HTTPClient, s.HTTPClient)
	tok, err := oc.Exchange(ctx, code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	client := oc.Client(ctx, tok)
	resp, err := client.Get("https://openidconnect.googleapis.com/v1/userinfo")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Google userinfo error: %s", resp.Status))
		return
	}
	var gUser struct {
		Sub     string `json:"sub"`
		Email   string `json:"email"`
		Name    string `json:"name"`
		Picture string `json:"picture"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&gUser); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	user, err := s.upsertUser(r.Context(), "google", gUser.Sub, gUser.Email, gUser.Name, gUser.Picture)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.finishOAuthRedirect(w, r, user, nextPath)
}

func (s *Server) finishOAuthRedirect(w http.ResponseWriter, r *http.Request, user *User, nextPath string) {
	sessTok, err := s.createSession(r.Context(), user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.ensureUserInitialGrant(r.Context(), user); err != nil {
		s.Log.Warn("초기 무료 크레딧 지급 실패", "user", user.ID, "err", err)
	}
	_, _ = s.Ledger.BalanceDirect(r.Context(), user.BuyerHubID)
	s.setSessionCookie(w, sessTok)
	dest := strings.TrimRight(s.cfg.WebURL, "/") + "/login#"
	frag := url.Values{}
	frag.Set("token", sessTok)
	if nextPath != "" && nextPath != "/login" {
		frag.Set("next", nextPath)
	}
	dest += frag.Encode()
	http.Redirect(w, r, dest, http.StatusFound)
}

func sanitizeNextPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return "/dashboard"
	}
	return p
}

func (s *Server) upsertUser(ctx context.Context, provider, providerID, email, name, avatarURL string) (*User, error) {
	var u User
	var keyHex string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, provider, email, name, avatar_url, buyer_hub_id, buyer_key_hex FROM users WHERE provider = ? AND provider_id = ?`,
		provider, providerID,
	).Scan(&u.ID, &u.Provider, &u.Email, &u.Name, &u.AvatarURL, &u.BuyerHubID, &keyHex)
	now := s.Now().UnixNano()
	if err == nil {
		if email != "" {
			u.Email = email
		}
		if name != "" {
			u.Name = name
		}
		if avatarURL != "" {
			u.AvatarURL = avatarURL
		}
		_, _ = s.db.ExecContext(ctx,
			`UPDATE users SET email = ?, name = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
			u.Email, u.Name, u.AvatarURL, now, u.ID,
		)
		rawKey, kerr := hex.DecodeString(keyHex)
		if kerr == nil && len(rawKey) == ed25519.PrivateKeySize {
			u.buyerKey = ed25519.PrivateKey(rawKey)
		}
		return &u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	u = User{
		ID:         "usr_" + randomHex(12),
		Provider:   provider,
		Email:      email,
		Name:       name,
		AvatarURL:  avatarURL,
		BuyerHubID: identity.HubIDOf(priv),
		buyerKey:   priv,
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO users (id, provider, provider_id, email, name, avatar_url, buyer_hub_id, buyer_key_hex, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, provider, providerID, email, name, avatarURL, u.BuyerHubID, hex.EncodeToString(priv), now, now,
	); err != nil {
		return nil, err
	}
	return &u, nil
}

// ensureUserInitialGrant grants cfg.InitialGrant free credits at most once per user account
// (and blocks duplicate initial grants across accounts sharing the same normalized email).
func (s *Server) ensureUserInitialGrant(ctx context.Context, u *User) error {
	if u == nil || s.cfg.InitialGrant <= 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var grantAt int64
	if err := tx.QueryRowContext(ctx, `SELECT initial_grant_at FROM users WHERE id = ?`, u.ID).Scan(&grantAt); err != nil {
		return err
	}
	if grantAt != 0 {
		return nil
	}

	normEmail := strings.TrimSpace(strings.ToLower(u.Email))
	now := s.Now().UnixNano()
	if normEmail != "" {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM initial_grant_claims WHERE claim_key = ?`, "email:"+normEmail).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET initial_grant_at = -1, updated_at = ? WHERE id = ? AND initial_grant_at = 0`, now, u.ID); err != nil {
				return err
			}
			return tx.Commit()
		}
	}

	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO initial_grant_claims (claim_key, user_id, amount, granted_at) VALUES (?, ?, ?, ?)`,
		"user:"+u.ID, u.ID, s.cfg.InitialGrant, now)
	if err != nil {
		return err
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n == 0 {
		return tx.Commit()
	}
	if normEmail != "" {
		eres, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO initial_grant_claims (claim_key, user_id, amount, granted_at) VALUES (?, ?, ?, ?)`,
			"email:"+normEmail, u.ID, s.cfg.InitialGrant, now)
		if err != nil {
			return err
		}
		if n, rerr := eres.RowsAffected(); rerr != nil || n == 0 {
			// Concurrent email claim won the race: skip granting and mark skipped.
			_, _ = tx.ExecContext(ctx, `DELETE FROM initial_grant_claims WHERE claim_key = ?`, "user:"+u.ID)
			_, _ = tx.ExecContext(ctx, `UPDATE users SET initial_grant_at = -1, updated_at = ? WHERE id = ? AND initial_grant_at = 0`, now, u.ID)
			return tx.Commit()
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET initial_grant_at = ?, updated_at = ? WHERE id = ? AND initial_grant_at = 0`, now, now, u.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	if _, err := s.Ledger.GrantSystemFreeDirect(ctx, u.BuyerHubID, s.cfg.InitialGrant, "초기 지급"); err != nil {
		// Roll back claim so a transient ledger error can be retried on next sign-in.
		_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM initial_grant_claims WHERE user_id = ?`, u.ID)
		_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE users SET initial_grant_at = 0 WHERE id = ?`, u.ID)
		return err
	}
	return nil
}

func (s *Server) createSession(ctx context.Context, userID string) (string, error) {
	tok := "axps_" + randomHex(24)
	now := s.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (token, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		tok, userID, now.Add(sessionTTL).UnixNano(), now.UnixNano(),
	)
	return tok, err
}

func (s *Server) setSessionCookie(w http.ResponseWriter, tok string) {
	sameSite := http.SameSiteLaxMode
	secure := strings.HasPrefix(s.cfg.URL, "https://")
	if secure {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: sameSite,
		Secure:   secure,
	})
}

func (s *Server) sessionTokenFromRequest(r *http.Request) string {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && strings.TrimSpace(tok) != "" {
		return strings.TrimSpace(tok)
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (s *Server) authenticateSession(r *http.Request) (*User, error) {
	tok := s.sessionTokenFromRequest(r)
	if tok == "" {
		return nil, errors.New("로그인이 필요합니다")
	}
	var userID string
	var exp int64
	err := s.db.QueryRowContext(r.Context(),
		`SELECT user_id, expires_at FROM sessions WHERE token = ?`, tok,
	).Scan(&userID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("유효하지 않은 세션입니다")
	}
	if err != nil {
		return nil, err
	}
	if s.Now().UnixNano() > exp {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token = ?`, tok)
		return nil, errors.New("세션이 만료되었습니다")
	}
	var u User
	var keyHex string
	err = s.db.QueryRowContext(r.Context(),
		`SELECT id, provider, email, name, avatar_url, buyer_hub_id, buyer_key_hex FROM users WHERE id = ?`,
		userID,
	).Scan(&u.ID, &u.Provider, &u.Email, &u.Name, &u.AvatarURL, &u.BuyerHubID, &keyHex)
	if err != nil {
		return nil, errors.New("사용자를 찾을 수 없습니다")
	}
	rawKey, err := hex.DecodeString(keyHex)
	if err != nil || len(rawKey) != ed25519.PrivateKeySize {
		return nil, errors.New("사용자 서명 키 오류")
	}
	u.buyerKey = ed25519.PrivateKey(rawKey)
	return &u, nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	acc, _ := s.Ledger.BalanceDirect(r.Context(), u.BuyerHubID)
	hubs, _ := s.listUserHubs(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":        u,
		"balance":     acc.Balance,
		"freeBalance": acc.FreeBalance,
		"paidBalance": acc.PaidBalance,
		"pairedHubs":  hubs,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if tok := s.sessionTokenFromRequest(r); tok != "" {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token = ?`, tok)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Device Pairing (`axpace login`) ---

func (s *Server) handleDeviceStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubID   string `json:"hubId"`
		HubName string `json:"hubName"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !identity.ValidHubID(req.HubID) {
		writeErr(w, http.StatusBadRequest, errors.New("유효한 hubId(hub:...)가 필요합니다"))
		return
	}
	deviceCode := randomHex(24)
	userCode := formatUserCode()
	challenge := randomHex(24)
	now := s.Now()
	exp := now.Add(deviceCodeTTL)

	if _, err := s.db.ExecContext(r.Context(),
		`INSERT INTO device_codes (device_code, user_code, hub_id, hub_name, challenge, status, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)`,
		deviceCode, userCode, req.HubID, strings.TrimSpace(req.HubName), challenge, exp.UnixNano(), now.UnixNano(),
	); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deviceCode":      deviceCode,
		"userCode":        userCode,
		"challenge":       challenge,
		"verificationUrl": s.cfg.WebURL + "/activate?code=" + url.QueryEscape(userCode),
		"expiresIn":       int(deviceCodeTTL.Seconds()),
	})
}

func (s *Server) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	var req struct {
		UserCode string `json:"userCode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	code := normalizeUserCode(req.UserCode)
	if code == "" {
		writeErr(w, http.StatusBadRequest, errors.New("userCode가 필요합니다"))
		return
	}
	var deviceCode, hubID, hubName, status string
	var exp int64
	err = s.db.QueryRowContext(r.Context(),
		`SELECT device_code, hub_id, hub_name, status, expires_at FROM device_codes WHERE user_code = ?`,
		code,
	).Scan(&deviceCode, &hubID, &hubName, &status, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("코드가 존재하지 않습니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Now().UnixNano() > exp {
		writeErr(w, http.StatusGone, errors.New("만료된 코드입니다"))
		return
	}
	if status != "pending" {
		writeErr(w, http.StatusConflict, fmt.Errorf("이미 사용된 코드입니다 (%s)", status))
		return
	}
	res, err := s.db.ExecContext(r.Context(),
		`UPDATE device_codes SET status = 'approved', user_id = ? WHERE device_code = ? AND status = 'pending'`,
		u.ID, deviceCode,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
		writeErr(w, http.StatusConflict, errors.New("이미 처리된 코드입니다"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"approved": true,
		"hubId":    hubID,
		"hubName":  hubName,
	})
}

func (s *Server) handleDevicePoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceCode string       `json:"deviceCode"`
		JWK        identity.JWK `json:"jwk"`
		Signature  string       `json:"signature"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var hubID, hubName, challenge, userID, status string
	var exp int64
	err := s.db.QueryRowContext(r.Context(),
		`SELECT hub_id, hub_name, challenge, user_id, status, expires_at FROM device_codes WHERE device_code = ?`,
		req.DeviceCode,
	).Scan(&hubID, &hubName, &challenge, &userID, &status, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("잘못된 deviceCode입니다"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Now().UnixNano() > exp {
		writeErr(w, http.StatusGone, errors.New("페어링 시간이 만료되었습니다"))
		return
	}
	if status == "pending" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		return
	}
	if status != "approved" || userID == "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("페어링 상태 오류 (%s)", status))
		return
	}

	pub, err := req.JWK.Key()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if identity.HubID(pub) != hubID {
		writeErr(w, http.StatusForbidden, errors.New("공개키가 hubId와 일치하지 않습니다"))
		return
	}
	sig, err := base64.RawURLEncoding.DecodeString(req.Signature)
	if err != nil || !ed25519.Verify(pub, []byte(pairDomain+req.DeviceCode+":"+challenge), sig) {
		writeErr(w, http.StatusForbidden, errors.New("허브 서명 검증에 실패했습니다"))
		return
	}

	now := s.Now().UnixNano()
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM user_hubs WHERE hub_id = ? AND user_id != ?`, hubID, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := s.db.ExecContext(r.Context(),
		`INSERT INTO user_hubs (user_id, hub_id, name, paired_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(user_id, hub_id) DO UPDATE SET name = CASE WHEN excluded.name != '' THEN excluded.name ELSE user_hubs.name END, paired_at = excluded.paired_at`,
		userID, hubID, hubName, now,
	); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Merge any pre-existing unpaired hub balance into the user's shared account wallet.
	var buyerHubID string
	if berr := s.db.QueryRowContext(r.Context(), `SELECT buyer_hub_id FROM users WHERE id = ?`, userID).Scan(&buyerHubID); berr == nil && buyerHubID != "" {
		if merr := s.Ledger.MergeAccountDirect(r.Context(), hubID, buyerHubID, "hub paired"); merr != nil {
			s.Log.Warn("페어링 허브 기존 잔액 병합 실패", "hub", hubID, "account", buyerHubID, "err", merr)
		}
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE device_codes SET status = 'consumed' WHERE device_code = ?`, req.DeviceCode)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "approved",
		"hubId":        hubID,
		"platformUrl":  s.cfg.URL,
		"relayUrl":     s.cfg.URL,
		"directoryUrl": s.cfg.URL,
		"ledgerUrl":    s.cfg.URL,
	})
}

func formatUserCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var b [8]byte
	_, _ = rand.Read(b[:])
	var out [9]byte
	for i := range 4 {
		out[i] = alphabet[int(b[i])%len(alphabet)]
	}
	out[4] = '-'
	for i := range 4 {
		out[5+i] = alphabet[int(b[4+i])%len(alphabet)]
	}
	return string(out[:])
}

func normalizeUserCode(raw string) string {
	clean := strings.ToUpper(strings.TrimSpace(raw))
	clean = strings.ReplaceAll(clean, " ", "")
	if len(clean) == 8 && !strings.Contains(clean, "-") {
		clean = clean[:4] + "-" + clean[4:]
	}
	return clean
}

// --- Paired Hubs & Control Proxy ---

func (s *Server) listUserHubs(ctx context.Context, userID string) ([]PairedHub, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT hub_id, name, paired_at FROM user_hubs WHERE user_id = ? ORDER BY paired_at DESC`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PairedHub{}
	for rows.Next() {
		var h PairedHub
		var at int64
		if err := rows.Scan(&h.HubID, &h.Name, &at); err != nil {
			return nil, err
		}
		h.PairedAt = time.Unix(0, at)
		h.PublicOnline = s.Relay.HasPublicHub(h.HubID)
		h.ControlOnline = s.Relay.HasControlHub(h.HubID)
		h.PublicURL = relay.HubURL(s.cfg.URL, h.HubID)
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Server) userOwnsHub(ctx context.Context, userID, hubID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_hubs WHERE user_id = ? AND hub_id = ?`, userID, hubID).Scan(&n)
	return n > 0, err
}

func (s *Server) authorizeControlRequest(r *http.Request, hubID string) error {
	u, err := s.authenticateSession(r)
	if err != nil {
		return err
	}
	ok, err := s.userOwnsHub(r.Context(), u.ID, hubID)
	if err != nil || !ok {
		return errors.New("이 허브를 제어할 권한이 없습니다")
	}
	return nil
}

func (s *Server) handleListHubs(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	hubs, err := s.listUserHubs(r.Context(), u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, hubs)
}

func (s *Server) handleUnpairHub(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	hubID := r.PathValue("hubId")
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM user_hubs WHERE user_id = ? AND hub_id = ?`, u.ID, hubID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": hubID})
}

func (s *Server) handleControlProxy(w http.ResponseWriter, r *http.Request) {
	u, err := s.authenticateSession(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	hubID := r.PathValue("hubId")
	ok, err := s.userOwnsHub(r.Context(), u.ID, hubID)
	if err != nil || !ok {
		writeErr(w, http.StatusForbidden, errors.New("이 허브를 제어할 권한이 없습니다"))
		return
	}
	prefix := "/api/hubs/" + hubID + "/control"
	targetPath := strings.TrimPrefix(r.URL.Path, prefix)
	if targetPath == "" {
		targetPath = "/"
	}
	cleanTarget := path.Clean(targetPath)
	if cleanTarget != targetPath || !strings.HasPrefix(cleanTarget, "/axpace/api/") {
		writeErr(w, http.StatusForbidden, errors.New("허용되지 않은 제어 경로입니다"))
		return
	}
	outReq := r.Clone(r.Context())
	outReq.Header = r.Header.Clone()
	outReq.Header.Del("Authorization")
	outReq.Header.Del("Cookie")
	s.Relay.ProxyControl(w, outReq, hubID, cleanTarget)
}
