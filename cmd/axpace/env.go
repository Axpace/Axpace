package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"
	"time"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

// env is what most commands need: the home dir, config and the hub's socket.
type env struct {
	home   string
	cfg    *config.Config
	socket string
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
	return &env{home: home, cfg: cfg, socket: config.SocketPath(home, cfg)}, nil
}

// admin calls the hub's admin API and decodes the JSON response into out.
func (e *env) admin(ctx context.Context, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hub.InternalBase+path, nil)
	if err != nil {
		return err
	}
	resp, err := hub.SocketHTTPClient(e.socket).Do(req)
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

// hubDown turns "no socket" / "connection refused" into a hint to start the hub.
func hubDown(err error) error {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return errors.New("허브에 연결할 수 없습니다. `axpace serve`가 실행 중인지 확인하세요")
	}
	return err
}
