package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/store"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "~/.axpace를 만들고 허브 키를 발급",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := config.Home()
			if err != nil {
				return err
			}
			if _, err := os.Stat(filepath.Join(home, config.ConfigFile)); err == nil {
				return fmt.Errorf("이미 초기화되어 있습니다: %s", home)
			}
			if err := os.MkdirAll(home, 0o700); err != nil {
				return err
			}
			priv, err := identity.GenerateKey(filepath.Join(home, config.KeyFile))
			if err != nil {
				return err
			}
			cfg := &config.Config{MaxHops: config.DefaultMaxHops, Agents: []config.Agent{}}
			if err := config.Save(home, cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "초기화했습니다: %s\n", home)
			fmt.Fprintf(out, "허브 ID: %s\n", identity.HubIDOf(priv))
			fmt.Fprintln(out, "다음: axpace agent add claude --preset claude, axpace agent add codex --preset codex, 그리고 axpace serve")
			return nil
		},
	}
}

func newServeCmd() *cobra.Command {
	var socket, tcp string
	var background bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "허브 실행 (-d: 백그라운드로 띄우고 터미널을 닫아도 계속)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if socket != "" {
				e.socket = socket
			}
			if background {
				if e.hubRunning(cmd.Context()) {
					fmt.Fprintf(cmd.OutOrStdout(), "허브가 이미 실행 중입니다: %s\n", e.socket)
					return nil
				}
				var extra []string
				if tcp != "" {
					extra = append(extra, "--tcp", tcp)
				}
				if err := e.startDaemon(cmd.Context(), extra...); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "허브를 백그라운드로 켰습니다: %s\n로그: %s\n끄기: axpace stop\n",
					e.socket, filepath.Join(e.home, config.LogDir, HubLogFile))
				return nil
			}
			if tcp != "" {
				e.cfg.TCP = tcp
			}
			var tcpToken string
			if e.cfg.TCP != "" {
				if err := hub.RequireLoopback(e.cfg.TCP); err != nil {
					return err
				}
				if tcpToken, err = identity.LoadOrCreateToken(filepath.Join(e.home, config.TCPTokenFile)); err != nil {
					return err
				}
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			hubID := identity.HubIDOf(priv)

			ln, err := hub.Listen(e.socket)
			if err != nil {
				return err
			}
			var tcpLn net.Listener
			if e.cfg.TCP != "" {
				if tcpLn, err = net.Listen("tcp", e.cfg.TCP); err != nil {
					ln.Close()
					return err
				}
			}
			closeListeners := func() {
				ln.Close()
				if tcpLn != nil {
					tcpLn.Close()
				}
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			db, err := store.Open(filepath.Join(e.home, config.DBFile))
			if err != nil {
				closeListeners()
				return err
			}
			defer db.Close()
			if n, err := db.FailUnfinished(cmd.Context(), "허브가 다시 시작되어 중단된 작업입니다"); err != nil {
				closeListeners()
				return err
			} else if n > 0 {
				logger.Info("지난 실행에서 끝나지 않은 작업을 실패로 표시했습니다", "count", n)
			}
			bin, err := os.Executable()
			if err != nil {
				closeListeners()
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			// The terminal closing (SIGHUP) doesn't stop a hub started with -d; it has no terminal.
			h, err := hub.New(hub.Options{
				OnShutdown: stop,
				Reload: func() ([]config.Agent, error) {
					c, err := config.Load(e.home)
					if err != nil {
						return nil, err
					}
					return c.Agents, nil
				},
				Socket: e.socket, HubID: hubID,
				MaxHops: e.cfg.MaxHops, Agents: e.cfg.Agents,
				DB: db, AxpaceBin: bin, LogDir: filepath.Join(e.home, config.LogDir),
				Logger: logger,
			})
			if err != nil {
				closeListeners()
				return err
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = h.Close(ctx)
			}()

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Axpace 허브 %s 실행 중: %s\n", hubID, e.socket)
			if tcpLn != nil {
				fmt.Fprintf(out, "TCP 입구:  http://%s (토큰 필요: axpace token)\n", tcpLn.Addr())
			}
			for _, a := range e.cfg.Agents {
				fmt.Fprintf(out, "  %-16s %-10s %s\n", a.Name, a.Kind, a.Cmd)
			}
			if len(e.cfg.Agents) == 0 {
				fmt.Fprintln(out, "  (등록된 에이전트 없음: axpace agent add claude --preset claude)")
			}

			if tcpLn == nil {
				return h.Serve(ctx, ln)
			}
			// If either listener fails, stop both.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			errc := make(chan error, 2)
			go func() { errc <- h.Serve(ctx, ln); cancel() }()
			go func() { errc <- h.ServeTCP(ctx, tcpLn, tcpToken); cancel() }()
			return errors.Join(<-errc, <-errc)
		},
	}
	cmd.Flags().BoolVarP(&background, "detach", "d", false, "백그라운드로 실행 (herdr처럼 터미널을 닫아도 계속 돎)")
	cmd.Flags().StringVar(&socket, "socket", "", "유닉스 소켓 경로 (기본: ~/.axpace/axpace.sock)")
	cmd.Flags().StringVar(&tcp, "tcp", "", "일반 A2A 도구용 TCP 입구도 열기, 예: 127.0.0.1:7777 (토큰 필요, 루프백만, 기본 꺼짐)")
	return cmd
}

func newWhoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "허브 ID와 주소",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "허브 ID:  %s\n", identity.HubIDOf(priv))
			fmt.Fprintf(out, "소켓:     %s\n", e.socket)
			if e.cfg.TCP != "" {
				fmt.Fprintf(out, "TCP 입구: http://%s (토큰: axpace token)\n", e.cfg.TCP)
			}
			fmt.Fprintf(out, "홈:       %s\n", e.home)
			var info hub.HubInfo
			if err := e.admin(cmd.Context(), "/axpace/api/hub", &info); err != nil {
				fmt.Fprintln(out, "상태:     중지됨")
				return nil
			}
			fmt.Fprintf(out, "상태:     실행 중 (에이전트 %d개)\n", len(info.Agents))
			return nil
		},
	}
}

func newTokenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "TCP 입구용 토큰 출력 (없으면 만듦)",
		Long:  "axpace serve --tcp로 연 TCP 입구에 일반 A2A 도구가 붙을 때 쓰는 토큰입니다.\n요청에 'Authorization: Bearer <토큰>' 헤더로 붙이세요. CLI는 소켓을 쓰므로 필요 없습니다.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			t, err := identity.LoadOrCreateToken(filepath.Join(e.home, config.TCPTokenFile))
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), t)
			return nil
		},
	}
}
