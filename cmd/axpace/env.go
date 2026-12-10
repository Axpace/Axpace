package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"syscall"
	"time"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/identity"
)

// env is what most commands need: the home dir, config and local token.
type env struct {
	home  string
	cfg   *config.Config
	token string
}

func loadEnv() (*env, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	token, err := identity.ReadToken(filepath.Join(home, config.TokenFile))
	if err != nil {
		return nil, err
	}
	return &env{home: home, cfg: cfg, token: token}, nil
}

func (e *env) hubURL() string { return "http://" + e.cfg.Listen }

func (e *env) agentURL(name string) string { return e.hubURL() + "/a/" + name }

// admin calls the hub's admin API and decodes the JSON response into out.
func (e *env) admin(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.hubURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return hubDown(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("허브 응답 %s", resp.Status)
	}
	return json.Unmarshal(body, out)
}

// hubDown turns "connection refused" into a hint to start the hub.
func hubDown(err error) error {
	var op *net.OpError
	if errors.As(err, &op) && errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("허브에 연결할 수 없습니다. `axpace serve`가 실행 중인지 확인하세요")
	}
	return err
}
