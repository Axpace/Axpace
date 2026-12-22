package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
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
		Short: tr("Relay server: get a public URL using outbound connection only (no tunnel needed)", "중계 서버: 터널 없이 아웃바운드 연결만으로 공개 주소 확보"),
		Long: tr(
			"Exposes your hub at a public URL (https://relay.../h/<hub-id>) over an outbound WebSocket connection without cloudflared/ngrok.\nStandard A2A communication between hubs remains unchanged.",
			"사용자가 cloudflared/ngrok 같은 별도 터널을 열지 않아도 허브의 아웃바운드 WebSocket 연결만으로\n공개 주소(https://relay.../h/<허브 ID>)를 확보합니다. 허브 간 통신은 표준 A2A를 그대로 유지합니다.",
		),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return showRelay(cmd) },
	}
	cmd.AddCommand(newRelayUseCmd(), newRelayOffCmd(), newRelayStatusCmd(), newRelayServeCmd())
	return cmd
}

func newRelayStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: tr("Check relay configuration and connection status", "중계 서버 설정 및 연결 상태 확인"),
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
	var st relay.Status
	liveErr := e.admin(cmd.Context(), "/axpace/api/relay", &st)
	if liveErr == nil && st.RelayURL != "" {
		fmt.Fprintf(out, tr("Relay:      %s\n", "중계 서버: %s\n"), st.RelayURL)
		if st.PublicURL != "" {
			fmt.Fprintf(out, tr("Public URL: %s\n", "할당 주소: %s\n"), st.PublicURL)
		}
		if e.cfg.Relay.URL == "" {
			fmt.Fprintln(out, tr("Note:       connected via `--relay` at startup (config.yaml is empty)", "참고:      실행 중 `--relay`로 연결됨 (config.yaml은 비어 있음)"))
		} else if e.cfg.Relay.URL != st.RelayURL {
			fmt.Fprintf(out, tr("Note:       differs from config.yaml (%s). Apply with: axpace restart\n", "참고:      config.yaml(%s)과 다릅니다. 적용: axpace restart\n"), e.cfg.Relay.URL)
		}
		switch {
		case st.Connected:
			fmt.Fprintf(out, tr("Status:     connected (since %s)\n", "연결:      연결됨 (%s부터)\n"), st.ConnectedAt.Local().Format("01-02 15:04:05"))
		case st.Error != "":
			fmt.Fprintf(out, tr("Status:     disconnected (retrying: %s)\n", "연결:      끊김 (재연결 대기 중: %s)\n"), st.Error)
		default:
			fmt.Fprintln(out, tr("Status:     connecting", "연결:      연결 중"))
		}
		return nil
	}
	if e.cfg.Relay.URL == "" {
		fmt.Fprintln(out, tr("Relay:      disabled (axpace relay use https://relay.example.com)", "중계 서버: 쓰지 않음 (axpace relay use https://relay.example.com)"))
		return nil
	}
	fmt.Fprintf(out, tr("Relay:      %s\n", "중계 서버: %s\n"), e.cfg.Relay.URL)
	if priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile)); err == nil {
		fmt.Fprintf(out, tr("Public URL: %s\n", "할당 주소: %s\n"), relay.HubURL(e.cfg.Relay.URL, identity.HubIDOf(priv)))
	}
	if e.cfg.Public.URL != "" {
		fmt.Fprintf(out, tr("Note:       public.url (%s) is set, so direct public listener is used instead of relay\n", "참고:      public.url(%s)이 설정되어 있어 중계 대신 직접 공개 입구를 씁니다\n"), e.cfg.Public.URL)
	}
	if liveErr != nil {
		fmt.Fprintln(out, tr("Status:     hub is stopped (auto-connects when started with `axpace serve -d`)", "연결:      허브가 꺼져 있습니다 (axpace serve -d로 켜면 자동 연결됩니다)"))
		return nil
	}
	fmt.Fprintln(out, tr("Status:     not connected (apply with: axpace restart)", "연결:      미연결 (설정 반영: axpace restart)"))
	return nil
}

func newRelayUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:     tr("use <relay-url>", "use <중계 서버 주소>"),
		Short:   tr("Configure a relay server (connects outbound when hub starts)", "중계 서버 사용 설정 (허브 시작 시 아웃바운드 연결)"),
		Example: `  axpace relay use https://relay.example.com`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			u := strings.TrimRight(strings.TrimSpace(args[0]), "/")
			if err := checkPublicURL(u); err != nil {
				return err
			}
			e.cfg.Relay = config.Relay{URL: u}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Relay server set to %s.\n", "중계 서버를 %s로 정했습니다.\n"), u)
			if priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile)); err == nil {
				fmt.Fprintf(out, tr("Public URL: %s\n", "공개 주소: %s\n"), relay.HubURL(u, identity.HubIDOf(priv)))
			}
			if e.cfg.Public.URL != "" {
				fmt.Fprintf(out, tr("Note: public.url (%s) is set, so direct public listener takes precedence over relay.\n", "주의: public.url(%s)이 설정되어 있어 중계 대신 직접 공개 입구가 우선 사용됩니다.\n"), e.cfg.Public.URL)
			}
			if e.hubRunning(cmd.Context()) {
				fmt.Fprintln(out, tr("Restart hub to apply: axpace restart", "적용하려면 허브를 다시 켜세요: axpace restart"))
			} else {
				fmt.Fprintln(out, tr("Auto-connects when hub starts: axpace serve -d", "허브를 켜면 자동 연결됩니다: axpace serve -d"))
			}
			return nil
		},
	}
}

func newRelayOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: tr("Disable relay server", "중계 서버 사용 해제"),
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
			fmt.Fprintln(cmd.OutOrStdout(), tr("Disabled relay server. Run `axpace restart` to apply to a running hub.", "중계 서버 사용을 해제했습니다. 실행 중인 허브에 반영하려면 `axpace restart`."))
			return nil
		},
	}
}

func newRelayServeCmd() *cobra.Command {
	var listen, selfURL, metricsToken string
	var maxHubs int
	cmd := &cobra.Command{
		Use:     "serve",
		Short:   tr("Run an Axpace relay server", "Axpace 중계 서버 실행"),
		Example: `  axpace relay serve --url https://relay.example.com --listen 0.0.0.0:7795`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				return errors.New(tr("--url is required (public URL of this relay server)", "--url이 필요합니다 (이 중계 서버의 공개 주소)"))
			}
			if maxHubs < 0 {
				return errors.New(tr("--max-hubs must be >= 0", "--max-hubs는 0 이상이어야 합니다"))
			}
			if err := checkPublicURL(selfURL); err != nil {
				return err
			}
			if metricsToken == "" {
				metricsToken = strings.TrimSpace(os.Getenv("AXPACE_METRICS_TOKEN"))
			}
			rs := relay.NewServer(selfURL)
			rs.MaxHubs = maxHubs
			rs.MetricsToken = metricsToken
			rs.Log = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			defer rs.Close()

			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			srv := &http.Server{
				Handler:           rs.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       120 * time.Second,
				BaseContext:       func(net.Listener) context.Context { return ctx },
			}
			shutdownDone := make(chan struct{})
			go func() {
				defer close(shutdownDone)
				<-ctx.Done()
				_ = rs.Close()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			fmt.Fprintf(cmd.OutOrStdout(), tr("Axpace relay server listening: %s -> %s\nUse from a hub: axpace relay use %s\n", "Axpace 중계 서버 실행 중: %s → %s\n허브에서 쓰기: axpace relay use %s\n"),
				strings.TrimRight(selfURL, "/"), ln.Addr(), strings.TrimRight(selfURL, "/"))
			err = srv.Serve(ln)
			stop()
			<-shutdownDone
			if !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7795", tr("Listen address", "듣는 주소"))
	cmd.Flags().StringVar(&selfURL, "url", "", tr("Public URL of this relay server (required)", "이 중계 서버의 공개 주소 (필수)"))
	cmd.Flags().IntVar(&maxHubs, "max-hubs", 0, tr("Max concurrent connected hubs (0: unlimited)", "최대 동시 연결 허브 수 (0: 무제한)"))
	cmd.Flags().StringVar(&metricsToken, "metrics-token", "", tr("Prometheus /metrics bearer token (or AXPACE_METRICS_TOKEN)", "/metrics Prometheus 인증 토큰 (또는 AXPACE_METRICS_TOKEN)"))
	return cmd
}
