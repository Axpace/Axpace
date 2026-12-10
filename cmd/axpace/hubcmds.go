package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "~/.axpace를 만들고 허브 키와 로컬 토큰을 발급",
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
			token, err := identity.NewToken()
			if err != nil {
				return err
			}
			if err := identity.WriteToken(filepath.Join(home, config.TokenFile), token); err != nil {
				return err
			}
			cfg := &config.Config{Listen: config.DefaultListen, MaxHops: config.DefaultMaxHops, Agents: []config.Agent{}}
			if err := config.Save(home, cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "초기화했습니다: %s\n", home)
			fmt.Fprintf(out, "허브 ID: %s\n", identity.HubIDOf(priv))
			fmt.Fprintln(out, "다음: axpace agent add <이름> --kind echo, 그리고 axpace serve")
			return nil
		},
	}
}

func newServeCmd() *cobra.Command {
	var listen string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "허브 실행",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if listen != "" {
				e.cfg.Listen = listen
			}
			if err := requireLoopback(e.cfg.Listen); err != nil {
				return err
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			hubID := identity.HubIDOf(priv)

			ln, err := net.Listen("tcp", e.cfg.Listen)
			if err != nil {
				return err
			}
			base := "http://" + ln.Addr().String()
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			h, err := hub.New(hub.Options{
				BaseURL: base, LocalToken: e.token, HubID: hubID,
				MaxHops: e.cfg.MaxHops, Agents: e.cfg.Agents, Logger: logger,
			})
			if err != nil {
				ln.Close()
				return err
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Axpace 허브 %s 실행 중: %s\n", hubID, base)
			for _, a := range e.cfg.Agents {
				fmt.Fprintf(out, "  %-16s %-10s %s\n", a.Name, a.Kind, h.AgentURL(a.Name))
			}
			if len(e.cfg.Agents) == 0 {
				fmt.Fprintln(out, "  (등록된 에이전트 없음: axpace agent add <이름> --kind echo)")
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return h.Serve(ctx, ln)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "내부 리스너 주소 (기본: config.yaml의 listen, 127.0.0.1만 허용)")
	return cmd
}

// requireLoopback keeps the internal listener off the network (design §7.3).
// Public exposure gets its own listener in step 4.
func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("내부 리스너는 루프백 주소에만 열 수 있습니다: %s", addr)
	}
	return nil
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
			fmt.Fprintf(out, "내부 주소: %s\n", e.hubURL())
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
