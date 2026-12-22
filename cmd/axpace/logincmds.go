package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

func newSpaceLoginCmd() *cobra.Command {
	var (
		schemeFlag   string
		tokenFlag    string
		apiKeyFlag   string
		username     string
		password     string
		clientID     string
		clientSecret string
		scopesFlag   []string
		noBrowser    bool
		timeout      time.Duration
	)
	cmd := &cobra.Command{
		Use:   tr("login <space>", "login <스페이스>"),
		Short: tr("Sign in to a remote-a2a Space and store credentials (OAuth / API key / HTTP auth) in OS keychain", "remote-a2a 스페이스에 로그인해 인증 정보(OAuth / API 키 / HTTP 인증)를 OS 키체인에 저장"),
		Example: `  axpace space login duet                          # interactive login using Agent Card schemes
  axpace space login duet --api-key sk-...         # store API key directly
  axpace space login duet --client-id my-app       # OAuth2 Authorization Code + PKCE
  axpace space login duet --client-id id --client-secret sec   # OAuth2 Client Credentials`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf(tr("Space not found: %s", "없는 스페이스입니다: %s"), args[0])
			}
			if sp.Runner != config.RunnerRemoteA2A {
				return fmt.Errorf(tr("%s is not a remote-a2a Space (runner: %s)", "%s는 remote-a2a 스페이스가 아닙니다 (러너: %s)"), sp.Name, sp.Runner)
			}
			if sp.URL == "" {
				return fmt.Errorf(tr("no URL configured for Space %s", "%s 스페이스에 URL이 설정되어 있지 않습니다"), sp.Name)
			}

			out := cmd.OutOrStdout()
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()

			httpClient := &http.Client{Timeout: 20 * time.Second}
			card, cardErr := catalog.FetchCard(ctx, httpClient, sp.URL)
			var schemes []auth.SchemeInfo
			if cardErr == nil {
				schemes = auth.InspectCard(card)
			} else if tokenFlag == "" && apiKeyFlag == "" {
				return fmt.Errorf(tr("failed to fetch Agent Card: %w (pass --token to set a token directly)", "Agent Card를 불러오지 못했습니다: %w (토큰을 직접 넣으려면 --token을 지정하세요)"), cardErr)
			}

			store := auth.DefaultStore(e.home)

			// If no schemes declared on card (or card unreachable with explicit --token/--api-key):
			if len(schemes) == 0 {
				secret := firstNonEmpty(tokenFlag, apiKeyFlag)
				if secret == "" {
					if cardErr == nil {
						fmt.Fprintf(out, tr("No auth schemes declared in %s's Agent Card.\n", "%s의 Agent Card에 선언된 인증 스킴이 없습니다.\n"), sp.Name)
						secret, err = promptSecret(cmd, tr("Enter a manual Bearer token to store (leave blank to cancel): ", "수동 Bearer 토큰을 저장하려면 입력하세요 (비워 두면 취소): "))
						if err != nil {
							return err
						}
						if secret == "" {
							return nil
						}
					}
				}
				name := orDefault(schemeFlag, auth.DefaultScheme)
				if err := store.Set(sp.Name, auth.Credential{
					Scheme:    name,
					Type:      "http",
					Secret:    secret,
					TokenType: "Bearer",
				}); err != nil {
					return err
				}
				fmt.Fprintf(out, tr("Saved: %s (scheme: %s, store: %s)\n", "저장했습니다: %s (스킴: %s, 저장소: %s)\n"), sp.Name, name, store.Backend())
				return e.reloadHub(cmd.Context(), out)
			}

			chosen, err := pickScheme(cmd, schemes, schemeFlag)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, tr("Signing in to Space %s (%s: %s)\n", "스페이스 %s 로그인 (%s: %s)\n"), sp.Name, chosen.Name, chosen.Details)

			scopes := chosen.Scopes
			if len(scopesFlag) > 0 {
				scopes = scopesFlag
			}

			var cred auth.Credential
			switch v := chosen.Scheme.(type) {
			case a2a.APIKeySecurityScheme:
				key := firstNonEmpty(apiKeyFlag, tokenFlag)
				if key == "" {
					key, err = promptSecret(cmd, fmt.Sprintf(tr("Enter API key (%s %s): ", "API 키 입력 (%s %s): "), v.Location, v.Name))
					if err != nil {
						return err
					}
				}
				if key == "" {
					return errors.New(tr("API key is empty", "API 키가 비어 있습니다"))
				}
				cred = auth.Credential{Scheme: chosen.Name, Type: "apiKey", Secret: key}

			case a2a.HTTPAuthSecurityScheme:
				if strings.EqualFold(v.Scheme, "basic") {
					if tokenFlag != "" {
						cred = auth.Credential{Scheme: chosen.Name, Type: "http", Secret: tokenFlag, TokenType: "Basic"}
					} else {
						u := username
						if u == "" {
							u, err = promptLine(cmd, tr("Username: ", "사용자 이름: "))
							if err != nil {
								return err
							}
						}
						p := password
						if p == "" {
							p, err = promptSecret(cmd, tr("Password: ", "비밀번호: "))
							if err != nil {
								return err
							}
						}
						encoded := base64.StdEncoding.EncodeToString([]byte(u + ":" + p))
						cred = auth.Credential{Scheme: chosen.Name, Type: "http", Secret: encoded, TokenType: "Basic"}
					}
				} else {
					tok := firstNonEmpty(tokenFlag, apiKeyFlag)
					if tok == "" {
						tok, err = promptSecret(cmd, fmt.Sprintf(tr("Enter %s token: ", "%s 토큰 입력: "), orDefault(v.Scheme, "Bearer")))
						if err != nil {
							return err
						}
					}
					if tok == "" {
						return errors.New(tr("token is empty", "토큰이 비어 있습니다"))
					}
					cred = auth.Credential{Scheme: chosen.Name, Type: "http", Secret: tok, TokenType: orDefault(v.Scheme, "Bearer")}
				}

			case a2a.OAuth2SecurityScheme:
				if tok := firstNonEmpty(tokenFlag, apiKeyFlag); tok != "" {
					cred = auth.Credential{Scheme: chosen.Name, Type: "oauth2", AccessToken: tok, TokenType: "Bearer", Scopes: scopes}
				} else {
					cred, err = runOAuth2Login(ctx, cmd, httpClient, chosen.Name, v, clientID, clientSecret, scopes, noBrowser)
					if err != nil {
						return err
					}
				}

			case a2a.OpenIDConnectSecurityScheme:
				if tok := firstNonEmpty(tokenFlag, apiKeyFlag); tok != "" {
					cred = auth.Credential{Scheme: chosen.Name, Type: "openIdConnect", AccessToken: tok, TokenType: "Bearer", Scopes: scopes}
				} else {
					meta, err := auth.DiscoverOIDC(ctx, httpClient, v.OpenIDConnectURL)
					if err != nil {
						return fmt.Errorf(tr("failed to discover OIDC metadata: %w", "OIDC 메타데이터 조회 실패: %w"), err)
					}
					cid := clientID
					if cid == "" {
						cid, err = promptLine(cmd, "OAuth Client ID: ")
						if err != nil {
							return err
						}
					}
					cred, err = auth.LoginAuthCode(ctx, auth.OAuthConfig{
						SchemeName:       chosen.Name,
						AuthorizationURL: meta.AuthorizationEndpoint,
						TokenURL:         meta.TokenEndpoint,
						ClientID:         cid,
						ClientSecret:     clientSecret,
						Scopes:           scopes,
						HTTPClient:       httpClient,
						OnPrompt:         promptBrowser(out, noBrowser),
					})
					if err != nil {
						return err
					}
					cred.Type = "openIdConnect"
				}

			default:
				return fmt.Errorf(tr("unsupported auth scheme: %s (%s)", "지원하지 않는 인증 스킴입니다: %s (%s)"), chosen.Name, chosen.Details)
			}

			if err := store.Set(sp.Name, cred); err != nil {
				return err
			}
			fmt.Fprintf(out, tr("Signed in: %s (scheme: %s, store: %s)\n", "로그인 완료: %s (스킴: %s, 저장소: %s)\n"), sp.Name, cred.Scheme, store.Backend())
			if !cred.ExpiresAt.IsZero() {
				fmt.Fprintf(out, tr("  Expires at: %s", "  만료 시각: %s"), cred.ExpiresAt.Local().Format("2006-01-02 15:04:05"))
				if cred.RefreshToken != "" {
					fmt.Fprint(out, tr(" (auto-refresh supported)", " (자동 갱신 지원)"))
				}
				fmt.Fprintln(out)
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&schemeFlag, "scheme", "", tr("Scheme name to choose when Agent Card declares multiple", "Agent Card에 여러 인증 스킴이 있을 때 선택할 스킴 이름"))
	f.StringVar(&tokenFlag, "token", "", tr("Bearer/OAuth token (non-interactive)", "Bearer/OAuth 토큰을 직접 지정 (비대화형)"))
	f.StringVar(&apiKeyFlag, "api-key", "", tr("API key (non-interactive)", "API 키를 직접 지정 (비대화형)"))
	f.StringVar(&username, "username", "", tr("HTTP Basic auth username", "HTTP Basic 인증 사용자 이름"))
	f.StringVar(&password, "password", "", tr("HTTP Basic auth password", "HTTP Basic 인증 비밀번호"))
	f.StringVar(&clientID, "client-id", "", "OAuth2 / OIDC Client ID")
	f.StringVar(&clientSecret, "client-secret", "", tr("OAuth2 / OIDC Client Secret (optional)", "OAuth2 / OIDC Client Secret (선택)"))
	f.StringSliceVar(&scopesFlag, "scope", nil, tr("OAuth2 scopes to request (default: declared in Agent Card)", "요청할 OAuth2 scope (기본: Agent Card 선언값)"))
	f.BoolVar(&noBrowser, "no-browser", false, tr("Print URL only without opening a browser", "브라우저를 자동으로 열지 않고 URL만 출력"))
	f.DurationVar(&timeout, "timeout", 5*time.Minute, tr("Login wait timeout", "로그인 대기 시간"))
	return cmd
}

func runOAuth2Login(ctx context.Context, cmd *cobra.Command, httpClient *http.Client, schemeName string, sc a2a.OAuth2SecurityScheme, clientID, clientSecret string, scopes []string, noBrowser bool) (auth.Credential, error) {
	out := cmd.OutOrStdout()
	switch f := sc.Flows.(type) {
	case a2a.AuthorizationCodeOAuthFlow:
		if clientID == "" {
			var err error
			clientID, err = promptLine(cmd, "OAuth2 Client ID: ")
			if err != nil {
				return auth.Credential{}, err
			}
		}
		return auth.LoginAuthCode(ctx, auth.OAuthConfig{
			SchemeName:       schemeName,
			AuthorizationURL: f.AuthorizationURL,
			TokenURL:         f.TokenURL,
			ClientID:         clientID,
			ClientSecret:     clientSecret,
			Scopes:           scopes,
			HTTPClient:       httpClient,
			OnPrompt:         promptBrowser(out, noBrowser),
		})
	case a2a.ClientCredentialsOAuthFlow:
		var err error
		if clientID == "" {
			clientID, err = promptLine(cmd, "OAuth2 Client ID: ")
			if err != nil {
				return auth.Credential{}, err
			}
		}
		if clientSecret == "" {
			clientSecret, err = promptSecret(cmd, "OAuth2 Client Secret: ")
			if err != nil {
				return auth.Credential{}, err
			}
		}
		return auth.LoginClientCredentials(ctx, auth.OAuthConfig{
			SchemeName:   schemeName,
			TokenURL:     f.TokenURL,
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Scopes:       scopes,
			HTTPClient:   httpClient,
		})
	case a2a.DeviceCodeOAuthFlow:
		if clientID == "" {
			var err error
			clientID, err = promptLine(cmd, "OAuth2 Client ID: ")
			if err != nil {
				return auth.Credential{}, err
			}
		}
		return auth.LoginDeviceCode(ctx, auth.OAuthConfig{
			SchemeName:    schemeName,
			DeviceAuthURL: f.DeviceAuthorizationURL,
			TokenURL:      f.TokenURL,
			ClientID:      clientID,
			ClientSecret:  clientSecret,
			Scopes:        scopes,
			HTTPClient:    httpClient,
			OnPrompt:      promptBrowser(out, noBrowser),
		})
	default:
		return auth.Credential{}, fmt.Errorf(tr("OAuth2 flow (%T) does not support interactive login; save with --token", "대화형 로그인을 지원하지 않는 OAuth2 흐름(%T)입니다. --token으로 직접 저장하세요"), sc.Flows)
	}
}

func newSpaceLogoutCmd() *cobra.Command {
	var scheme string
	cmd := &cobra.Command{
		Use:   tr("logout <space>", "logout <스페이스>"),
		Short: tr("Delete stored credentials for a remote Space", "저장된 원격 스페이스 인증 정보 삭제"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			store := auth.DefaultStore(e.home)
			if err := store.Delete(args[0], scheme); err != nil {
				if errors.Is(err, auth.ErrNotFound) {
					fmt.Fprintf(cmd.OutOrStdout(), tr("No stored credentials for %s.\n", "%s에 저장된 인증 정보가 없습니다.\n"), args[0])
					return nil
				}
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Removed credentials for %s (%s)\n", "삭제했습니다: %s 인증 정보 (%s)\n"), args[0], store.Backend())
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&scheme, "scheme", "", tr("Delete only this scheme (empty deletes all credentials for the Space)", "특정 스킴만 삭제 (비우면 해당 스페이스의 모든 로그인 정보 삭제)"))
	return cmd
}

func newSpaceAuthCmd() *cobra.Command {
	return &cobra.Command{
		Use:   tr("auth <space>", "auth <스페이스>"),
		Short: tr("Inspect Agent Card auth schemes and stored credentials for a remote-a2a Space", "remote-a2a 스페이스의 Agent Card 인증 스킴과 저장된 자격 증명 상태 확인"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf(tr("Space not found: %s", "없는 스페이스입니다: %s"), args[0])
			}
			store := auth.DefaultStore(e.home)
			creds, err := store.List(sp.Name)
			if err != nil {
				return err
			}
			byScheme := map[string]auth.Credential{}
			for _, c := range creds {
				if c.Scheme == auth.BridgeScheme {
					continue
				}
				byScheme[c.Scheme] = c
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Space: %s (%s)\nStore: %s\n", "스페이스: %s (%s)\n저장소:   %s\n"), sp.Name, sp.Runner, store.Backend())
			if sp.URL != "" {
				fmt.Fprintf(out, tr("URL:   %s\n", "주소:     %s\n"), sp.URL)
				if card, err := catalog.FetchCard(cmd.Context(), &http.Client{Timeout: 10 * time.Second}, sp.URL); err == nil {
					schemes := auth.InspectCard(card)
					if len(schemes) > 0 {
						fmt.Fprintln(out, tr("\nAgent Card auth schemes:", "\nAgent Card 인증 스킴:"))
						tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
						fmt.Fprintln(tw, tr("SCHEME\tMETHOD\tSTATUS", "스킴\t방식\t상태"))
						for _, sc := range schemes {
							st := tr("not signed in", "미로그인")
							if c, ok := byScheme[sc.Name]; ok {
								st = credStatus(c)
								delete(byScheme, sc.Name)
							}
							fmt.Fprintf(tw, "%s\t%s\t%s\n", sc.Name, sc.Details, st)
						}
						_ = tw.Flush()
					} else {
						fmt.Fprintln(out, tr("\nNo auth schemes declared in Agent Card", "\nAgent Card에 선언된 인증 스킴 없음"))
					}
				} else {
					fmt.Fprintf(out, tr("Warning: failed to fetch Agent Card (%v)\n", "주의: Agent Card 조회 실패 (%v)\n"), err)
				}
			}
			if len(byScheme) > 0 {
				fmt.Fprintln(out, tr("\nAdditional stored credentials:", "\n저장된 추가 자격 증명:"))
				for name, c := range byScheme {
					fmt.Fprintf(out, "  %-16s %s (%s)\n", name, c.Type, credStatus(c))
				}
			}
			return nil
		},
	}
}

func newSpaceBridgeCmd() *cobra.Command {
	var (
		rotate bool
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   tr("bridge <space>", "bridge <스페이스>"),
		Short: tr("Show MCP connector URL and token for a remote-bridge Space (or --rotate)", "remote-bridge 스페이스의 MCP 커넥터 URL과 토큰 확인 (또는 --rotate로 재발급)"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf(tr("Space not found: %s", "없는 스페이스입니다: %s"), args[0])
			}
			if sp.Runner != config.RunnerRemoteBridge {
				return fmt.Errorf(tr("%s is not a remote-bridge Space (runner: %s)", "%s는 remote-bridge 스페이스가 아닙니다 (러너: %s)"), sp.Name, sp.Runner)
			}
			store := auth.DefaultStore(e.home)
			tok := ""
			if !rotate {
				if c, err := store.Get(sp.Name, auth.BridgeScheme); err == nil {
					tok = c.Secret
				}
			}
			if tok == "" {
				tok, err = auth.NewSecret()
				if err != nil {
					return err
				}
				if err := store.Set(sp.Name, auth.Credential{
					Scheme: auth.BridgeScheme,
					Type:   "bridge",
					Secret: tok,
				}); err != nil {
					return err
				}
			}
			info := hub.BridgeInfo{Space: sp.Name, Token: tok}
			if pub := effectivePublicURL(e); pub != "" {
				info.PublicURL = pub + hub.BridgePathPrefix + sp.Name + "/mcp"
			}
			listen := e.cfg.Public.Listen
			if listen == "" && e.cfg.Public.URL != "" {
				listen = config.DefaultPublicListen
			}
			if listen != "" {
				info.LocalURL = "http://" + listen + hub.BridgePathPrefix + sp.Name + "/mcp"
			} else if e.cfg.TCP != "" {
				info.LocalURL = "http://" + e.cfg.TCP + hub.BridgePathPrefix + sp.Name + "/mcp"
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return printJSON(out, info)
			}
			if rotate {
				fmt.Fprintln(out, tr("Rotated bridge token.", "새 브리지 토큰을 발급했습니다."))
			}
			fmt.Fprintf(out, tr("Space:      %s (remote-bridge)\n", "스페이스:  %s (remote-bridge)\n"), info.Space)
			if info.PublicURL != "" {
				fmt.Fprintf(out, tr("Public MCP: %s\n", "공개 MCP:  %s\n"), info.PublicURL)
			} else {
				fmt.Fprintln(out, tr("Public MCP: (not set — open with `axpace serve -d --public https://...`)", "공개 MCP:  (미설정 — `axpace serve -d --public https://...`로 공개 입구를 여세요)"))
			}
			if info.LocalURL != "" {
				fmt.Fprintf(out, tr("Local MCP:  %s\n", "로컬 MCP:  %s\n"), info.LocalURL)
			}
			fmt.Fprintf(out, tr("Token:      %s\n", "토큰:      %s\n"), info.Token)
			fmt.Fprintf(out, tr("Header:     Authorization: Bearer %s\n", "헤더:      Authorization: Bearer %s\n"), info.Token)
			fmt.Fprintf(out, tr("Store:      %s\n", "저장소:    %s\n"), store.Backend())
			return nil
		},
	}
	cmd.Flags().BoolVar(&rotate, "rotate", false, tr("Generate a new bridge token (invalidates the old one)", "브리지 토큰 새로 발급 (기존 토큰 무효화)"))
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output as JSON", "JSON으로 출력"))
	return cmd
}

func credStatus(c auth.Credential) string {
	if c.ExpiresAt.IsZero() {
		return tr("stored", "저장됨")
	}
	if c.Expired(time.Now()) {
		if c.RefreshToken != "" || (c.ClientID != "" && c.ClientSecret != "") {
			return tr("expired (auto-refreshable)", "만료됨 (자동 갱신 가능)")
		}
		return tr("expired (sign in again)", "만료됨 (재로그인 필요)")
	}
	return fmt.Sprintf(tr("valid (~%s)", "유효 (~%s)"), c.ExpiresAt.Local().Format("01-02 15:04"))
}

func pickScheme(cmd *cobra.Command, schemes []auth.SchemeInfo, flag string) (auth.SchemeInfo, error) {
	if flag != "" {
		for _, s := range schemes {
			if s.Name == flag {
				return s, nil
			}
		}
		return auth.SchemeInfo{}, fmt.Errorf(tr("scheme not found in Agent Card: %s", "Agent Card에 없는 스킴입니다: %s"), flag)
	}
	if len(schemes) == 1 {
		return schemes[0], nil
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, tr("Auth schemes supported by Agent Card:", "Agent Card가 지원하는 인증 스킴:"))
	for i, s := range schemes {
		fmt.Fprintf(out, "  [%d] %s — %s\n", i+1, s.Name, s.Details)
	}
	ans, err := promptLine(cmd, tr("Choose number or scheme name [1]: ", "번호 또는 스킴 이름 선택 [1]: "))
	if err != nil {
		return auth.SchemeInfo{}, err
	}
	if ans == "" {
		return schemes[0], nil
	}
	for i, s := range schemes {
		if ans == s.Name || ans == fmt.Sprintf("%d", i+1) {
			return s, nil
		}
	}
	return auth.SchemeInfo{}, fmt.Errorf(tr("invalid selection: %s", "잘못된 선택입니다: %s"), ans)
}

func promptBrowser(out io.Writer, noBrowser bool) func(authURL, userCode string) {
	return func(authURL, userCode string) {
		if userCode != "" {
			fmt.Fprintf(out, tr("Verification code: %s\n", "인증 코드: %s\n"), userCode)
		}
		fmt.Fprintf(out, tr("Sign in in your browser:\n  %s\n", "브라우저에서 로그인하세요:\n  %s\n"), authURL)
		if noBrowser {
			return
		}
		openBrowser(authURL)
	}
}

func openBrowser(u string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", u)
	case "linux":
		c = exec.Command("xdg-open", u)
	default:
		return
	}
	_ = c.Start()
}

func promptLine(cmd *cobra.Command, label string) (string, error) {
	fmt.Fprint(cmd.OutOrStdout(), label)
	br := bufio.NewReader(cmd.InOrStdin())
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func promptSecret(cmd *cobra.Command, label string) (string, error) {
	fmt.Fprint(cmd.OutOrStdout(), label)
	if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(cmd.OutOrStdout())
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	br := bufio.NewReader(cmd.InOrStdin())
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
