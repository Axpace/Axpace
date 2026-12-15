package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// ClientInterceptor attaches stored credentials for a remote-a2a space according to its Agent Card's
// security schemes (APIKey, HTTP Bearer/Basic, OAuth2, OpenIDConnect), automatically refreshing
// expired OAuth2 tokens when a refresh token or client credentials are available.
type ClientInterceptor struct {
	a2aclient.PassthroughInterceptor
	Space      string
	Store      Store
	HTTPClient *http.Client
	Now        func() time.Time
}

func (ci *ClientInterceptor) now() time.Time {
	if ci.Now != nil {
		return ci.Now()
	}
	return time.Now()
}

// Before implements a2aclient.CallInterceptor.
func (ci *ClientInterceptor) Before(ctx context.Context, req *a2aclient.Request) (context.Context, any, error) {
	if ci.Store == nil || ci.Space == "" {
		return ctx, nil, nil
	}
	// 1. Match declared SecurityRequirements + SecuritySchemes on the card.
	if req.Card != nil && len(req.Card.SecuritySchemes) > 0 {
		// Try SecurityRequirements in declared order first.
		var candidates []a2a.SecuritySchemeName
		seen := map[a2a.SecuritySchemeName]bool{}
		for _, requirement := range req.Card.SecurityRequirements {
			for name := range requirement {
				if !seen[name] {
					seen[name] = true
					candidates = append(candidates, name)
				}
			}
		}
		// If the card declared SecuritySchemes without SecurityRequirements, still check them.
		for name := range req.Card.SecuritySchemes {
			if !seen[name] {
				seen[name] = true
				candidates = append(candidates, name)
			}
		}
		for _, schemeName := range candidates {
			cred, err := ci.loadAndRefresh(ctx, string(schemeName))
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return ctx, nil, err
			}
			val := cred.Value()
			if val == "" {
				continue
			}
			scheme := req.Card.SecuritySchemes[schemeName]
			return applyScheme(ctx, req, scheme, val)
		}
	}

	// 2. Fallback: if a manual "default" credential was stored for this space, attach it as Bearer.
	if cred, err := ci.loadAndRefresh(ctx, DefaultScheme); err == nil {
		if val := cred.Value(); val != "" {
			tt := cred.TokenType
			if tt == "" {
				tt = "Bearer"
			}
			req.ServiceParams.Append("Authorization", tt+" "+val)
		}
	}
	return ctx, nil, nil
}

func (ci *ClientInterceptor) loadAndRefresh(ctx context.Context, scheme string) (Credential, error) {
	cred, err := ci.Store.Get(ci.Space, scheme)
	if err != nil {
		return Credential{}, err
	}
	if cred.Expired(ci.now()) && cred.TokenURL != "" {
		refreshed, rerr := Refresh(ctx, ci.HTTPClient, cred)
		if rerr != nil {
			return Credential{}, fmt.Errorf("%s 인증 토큰이 만료되었고 갱신에 실패했습니다 (%v). `axpace space login %s`로 다시 로그인하세요", ci.Space, rerr, ci.Space)
		}
		_ = ci.Store.Set(ci.Space, refreshed)
		return refreshed, nil
	}
	return cred, nil
}

func applyScheme(ctx context.Context, req *a2aclient.Request, scheme a2a.SecurityScheme, val string) (context.Context, any, error) {
	switch v := scheme.(type) {
	case a2a.HTTPAuthSecurityScheme:
		authScheme := strings.TrimSpace(v.Scheme)
		switch {
		case authScheme == "", strings.EqualFold(authScheme, "bearer"):
			authScheme = "Bearer"
		case strings.EqualFold(authScheme, "basic"):
			authScheme = "Basic"
		}
		req.ServiceParams.Append("Authorization", authScheme+" "+val)
	case a2a.OAuth2SecurityScheme, a2a.OpenIDConnectSecurityScheme:
		req.ServiceParams.Append("Authorization", "Bearer "+val)
	case a2a.APIKeySecurityScheme:
		switch v.Location {
		case a2a.APIKeySecuritySchemeLocationQuery:
			ctx = a2aclient.AttachHTTPQueryParams(ctx, url.Values{v.Name: {val}})
		case a2a.APIKeySecuritySchemeLocationCookie:
			req.ServiceParams.Append("Cookie", v.Name+"="+val)
		case a2a.APIKeySecuritySchemeLocationHeader, "":
			req.ServiceParams.Append(v.Name, val)
		}
	default:
		req.ServiceParams.Append("Authorization", "Bearer "+val)
	}
	return ctx, nil, nil
}
