package main

import (
	"context"
	"errors"
	"syscall"

	"github.com/spf13/cobra"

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

// loadEnvWithHub loads the env and starts the hub in the background if it isn't running.
func loadEnvWithHub(cmd *cobra.Command) (*env, error) {
	e, err := loadEnv()
	if err != nil {
		return nil, err
	}
	if err := e.ensureHub(cmd.Context(), cmd.ErrOrStderr()); err != nil {
		return nil, err
	}
	return e, nil
}

// admin calls the hub's admin API and decodes the JSON response into out.
func (e *env) admin(ctx context.Context, path string, out any) error {
	if err := hub.Admin(ctx, e.socket, path, out); err != nil {
		if errors.Is(err, hub.ErrNotFound) {
			return errors.New(tr("not found", "찾을 수 없습니다"))
		}
		return hubDown(err)
	}
	return nil
}

// adminDo calls the admin API with a method and JSON body.
func (e *env) adminDo(ctx context.Context, method, path string, body, out any) error {
	if err := hub.AdminDo(ctx, e.socket, method, path, body, out); err != nil {
		return hubDown(err)
	}
	return nil
}

// hubDown turns "no socket" / "connection refused" into a hint to start the hub.
func hubDown(err error) error {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return errors.New(tr("cannot connect to hub. Check that `axpace serve` is running", "허브에 연결할 수 없습니다. `axpace serve`가 실행 중인지 확인하세요"))
	}
	return err
}
