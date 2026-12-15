package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
)

func newRelayCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "relay",
		Short: "중계 서버: 터널 없이 아웃바운드 연결만으로 공개 주소 확보",
		Long: "사용자가 cloudflared/ngrok 같은 별도 터널을 열지 않아도 허브의 아웃바운드 WebSocket 연결만으로\n" +
			"공개 주소(https://relay.../h/<허브 ID>)를 확보합니다. 허브 간 통신은 표준 A2A를 그대로 유지합니다.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return showRelay(cmd) },
	}
	cmd.AddCommand(newRelayUseCmd(), newRelayOffCmd(), newRelayStatusCmd(), newRelayServeCmd())
	return cmd
}

func newRelayStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "중계 서버 설정 및 연결 상태 확인",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return showRelay(cmd) },
	}
}

func showRelay(cmd *cobra.Command) error {
	e, err := loadEnv()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if e.cfg.Relay.URL == "" {
		fmt.Fprintln(out, "중계 서버: 쓰지 않음 (axpace relay use https://relay.example.com)")
		return nil
	}
	fmt.Fprintf(out, "중계 서버: %s\n", e.cfg.Relay.URL)
	if priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile)); err == nil {
		fmt.Fprintf(out, "할당 주소: %s\n", relay.HubURL(e.cfg.Relay.URL, identity.HubIDOf(priv)))
	}
	if e.cfg.Public.URL != "" {
		fmt.Fprintf(out, "참고:      public.url(%s)이 설정되어 있어 중계 대신 직접 공개 입구를 씁니다\n", e.cfg.Public.URL)
	}
	var st relay.Status
	if err := e.admin(cmd.Context(), "/axpace/api/relay", &st); err != nil {
		fmt.Fprintln(out, "연결:      허브가 꺼져 있습니다 (axpace serve -d로 켜면 자동 연결됩니다)")
		return nil
	}
	switch {
	case st.Connected:
		fmt.Fprintf(out, "연결:      연결됨 (%s부터)\n", st.ConnectedAt.Local().Format("01-02 15:04:05"))
	case st.Error != "":
		fmt.Fprintf(out, "연결:      끊김 (재연결 대기 중: %s)\n", st.Error)
	default:
		fmt.Fprintln(out, "연결:      미연결 (설정 반영: axpace restart)")
	}
	return nil
}

func newRelayUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "use <중계 서버 주소>",
		Short:   "중계 서버 사용 설정 (허브 시작 시 아웃바운드 연결)",
		Example: `  axpace relay use https://relay.example.com`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			u := strings.TrimRight(strings.TrimSpace(args[0]), "/")
			if err := checkBaseURL(u); err != nil {
				return err
			}
			e.cfg.Relay = config.Relay{URL: u}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "중계 서버를 %s로 정했습니다.\n", u)
			if priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile)); err == nil {
				fmt.Fprintf(out, "공개 주소: %s\n", relay.HubURL(u, identity.HubIDOf(priv)))
			}
			if e.hubRunning(cmd.Context()) {
				fmt.Fprintln(out, "적용하려면 허브를 다시 켜세요: axpace restart")
			} else {
				fmt.Fprintln(out, "허브를 켜면 자동 연결됩니다: axpace serve -d")
			}
			return nil
		},
	}
}

func newRelayOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "중계 서버 사용 해제",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			e.cfg.Relay = config.Relay{}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "중계 서버 사용을 해제했습니다. 실행 중인 허브에 반영하려면 `axpace restart`.")
			return nil
		},
	}
}

func newRelayServeCmd() *cobra.Command {
	var listen, selfURL string
	var maxHubs int
	cmd := &cobra.Command{
		Use:     "serve",
		Short:   "Axpace 중계 서버 실행",
		Example: `  axpace relay serve --url https://relay.example.com --listen 0.0.0.0:7795`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				return errors.New("--url이 필요합니다 (이 중계 서버의 공개 주소)")
			}
			if err := checkBaseURL(selfURL); err != nil {
				return err
			}
			rs := relay.NewServer(selfURL)
			rs.MaxHubs = maxHubs
			rs.Log = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			defer rs.Close()

			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			srv := &http.Server{Handler: rs.Handler(), ReadHeaderTimeout: 10 * time.Second}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			go func() {
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
				_ = rs.Close()
			}()
			fmt.Fprintf(cmd.OutOrStdout(), "Axpace 중계 서버 실행 중: %s → %s\n허브에서 쓰기: axpace relay use %s\n",
				strings.TrimRight(selfURL, "/"), ln.Addr(), strings.TrimRight(selfURL, "/"))
			if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7795", "듣는 주소")
	cmd.Flags().StringVar(&selfURL, "url", "", "이 중계 서버의 공개 주소 (필수)")
	cmd.Flags().IntVar(&maxHubs, "max-hubs", 0, "최대 동시 연결 허브 수 (0: 무제한)")
	return cmd
}
