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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/metrics"
	"github.com/axpace/axpace/internal/platform"
)

const defaultPlatformURL = "https://api.axpace.app"

func newPlatformCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "platform",
		Short: tr("Axpace unified platform server (Directory + Relay + Ledger + Web Auth/Orders)", "Axpace 통합 플랫폼 서버 (Directory + Relay + Ledger + 웹 로그인/외주 게이트웨이)"),
	}
	cmd.AddCommand(newPlatformServeCmd())
	return cmd
}

func newPlatformServeCmd() *cobra.Command {
	var (
		listen       string
		selfURL      string
		webURL       string
		dataDir      string
		corsOrigins  string
		adminToken    string
		metricsToken  string
		metricsListen string
		initialGrant  int64
		allowHTTP    bool
		allowDevAuth    bool
		demoHub         bool
		trustProxy      bool
		clientIPHdr     string
		extraDirAuds    string
		authRatePerMin  int
		orderRatePerMin int
		apiRatePerMin   int
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: tr("Run the unified platform server (Directory + Relay + Ledger + Auth + Web Orders + /metrics)", "통합 플랫폼 서버 실행 (Directory + Relay + Ledger + Auth + Web Orders + /metrics)"),
		Example: `  axpace platform serve --url https://api.axpace.app --web-url https://axpace.app --listen 0.0.0.0:7800
  axpace platform serve --url http://127.0.0.1:7800 --web-url http://127.0.0.1:5173 --allow-http --allow-dev-auth --initial-grant 100`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				selfURL = strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_URL"))
			}
			if selfURL == "" {
				return errors.New(tr("--url (or AXPACE_PLATFORM_URL) is required", "--url(또는 AXPACE_PLATFORM_URL)이 필요합니다"))
			}
			if err := checkPublicURL(selfURL); err != nil {
				return err
			}
			if webURL == "" {
				webURL = strings.TrimSpace(os.Getenv("AXPACE_WEB_URL"))
			}
			if webURL == "" {
				webURL = "https://axpace.app"
			}
			if !cmd.Flags().Changed("listen") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_LISTEN")); v != "" {
					listen = v
				} else if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
					listen = "0.0.0.0:" + port
				}
			}
			if dataDir == "" {
				dataDir = strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_DATA"))
			}
			if dataDir == "" {
				home, err := config.Home()
				if err != nil {
					return err
				}
				dataDir = filepath.Join(home, "platform")
			}
			if !cmd.Flags().Changed("initial-grant") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_LEDGER_INITIAL_GRANT")); v != "" {
					if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
						initialGrant = n
					}
				}
			}
			if adminToken == "" {
				adminToken = strings.TrimSpace(os.Getenv("AXPACE_LEDGER_ADMIN_TOKEN"))
			}
			if metricsToken == "" {
				metricsToken = strings.TrimSpace(os.Getenv("AXPACE_METRICS_TOKEN"))
			}
			if metricsListen == "" {
				metricsListen = strings.TrimSpace(os.Getenv("AXPACE_METRICS_LISTEN"))
			}
			if !cmd.Flags().Changed("allow-http") {
				allowHTTP = envTruthy("AXPACE_ALLOW_HTTP")
			}
			if !cmd.Flags().Changed("allow-dev-auth") {
				allowDevAuth = envTruthy("AXPACE_ALLOW_DEV_AUTH")
			}
			if !cmd.Flags().Changed("demo-hub") {
				demoHub = envTruthy("AXPACE_DEMO_HUB")
			}
			if !cmd.Flags().Changed("trust-proxy") {
				trustProxy = envTruthy("AXPACE_DIRECTORY_TRUST_PROXY")
			}
			if !cmd.Flags().Changed("client-ip-header") {
				clientIPHdr = strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_CLIENT_IP_HEADER"))
			}
			if !cmd.Flags().Changed("directory-extra-audiences") {
				extraDirAuds = strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_EXTRA_AUDIENCES"))
			}
			if !cmd.Flags().Changed("auth-rpm") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_AUTH_RPM")); v != "" {
					if n, err := strconv.Atoi(v); err == nil {
						authRatePerMin = n
					}
				}
			}
			if !cmd.Flags().Changed("order-rpm") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_ORDER_RPM")); v != "" {
					if n, err := strconv.Atoi(v); err == nil {
						orderRatePerMin = n
					}
				}
			}
			if !cmd.Flags().Changed("api-rpm") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_PLATFORM_API_RPM")); v != "" {
					if n, err := strconv.Atoi(v); err == nil {
						apiRatePerMin = n
					}
				}
			}
			var extraAudiences []string
			for _, part := range strings.Split(extraDirAuds, ",") {
				if a := strings.TrimSpace(part); a != "" {
					extraAudiences = append(extraAudiences, a)
				}
			}
			if corsOrigins == "" {
				corsOrigins = strings.TrimSpace(os.Getenv("AXPACE_CORS_ORIGINS"))
			}
			var allowedOrigins []string
			for _, part := range strings.Split(corsOrigins, ",") {
				if o := strings.TrimSpace(part); o != "" {
					allowedOrigins = append(allowedOrigins, o)
				}
			}

			ps, err := platform.Open(platform.Config{
				URL:                selfURL,
				WebURL:             webURL,
				DataDir:            dataDir,
				AllowedOrigins:     allowedOrigins,
				InitialGrant:       initialGrant,
				AdminToken:         adminToken,
				MetricsToken:       metricsToken,
				AllowHTTP:          allowHTTP,
				AllowDevAuth:       allowDevAuth,
				DemoHub:            demoHub,
				TrustProxy:              trustProxy,
				ClientIPHeader:          clientIPHdr,
				ExtraDirectoryAudiences: extraAudiences,
				AuthRatePerMin:          authRatePerMin,
				OrderRatePerMin:         orderRatePerMin,
				APIRatePerMin:           apiRatePerMin,
				GitHubClientID:     strings.TrimSpace(os.Getenv("AXPACE_GITHUB_CLIENT_ID")),
				GitHubClientSecret: strings.TrimSpace(os.Getenv("AXPACE_GITHUB_CLIENT_SECRET")),
				GoogleClientID:     strings.TrimSpace(os.Getenv("AXPACE_GOOGLE_CLIENT_ID")),
				GoogleClientSecret: strings.TrimSpace(os.Getenv("AXPACE_GOOGLE_CLIENT_SECRET")),
				Log:                slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo})),
			})
			if err != nil {
				return err
			}
			defer ps.Close()

			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			var metricsLn net.Listener
			if metricsListen != "" {
				metricsLn, err = net.Listen("tcp", metricsListen)
				if err != nil {
					_ = ln.Close()
					return fmt.Errorf("listen internal metrics (%s): %w", metricsListen, err)
				}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			if demoHub {
				if err := ps.StartDemoHub(ctx); err != nil {
					if metricsLn != nil {
						_ = metricsLn.Close()
					}
					_ = ln.Close()
					return err
				}
			}

			srv := &http.Server{
				Handler:           ps.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       120 * time.Second,
				BaseContext:       func(net.Listener) context.Context { return ctx },
			}
			var metricsSrv *http.Server
			var metricsErrCh chan error
			if metricsLn != nil {
				mmux := http.NewServeMux()
				mmux.Handle("GET /metrics", metrics.ProtectPrivateHandler(ps.Metrics.Handler()))
				metricsSrv = &http.Server{
					Handler:           mmux,
					ReadHeaderTimeout: 5 * time.Second,
					IdleTimeout:       60 * time.Second,
					BaseContext:       func(net.Listener) context.Context { return ctx },
				}
				metricsErrCh = make(chan error, 1)
				go func() {
					err := metricsSrv.Serve(metricsLn)
					if errors.Is(err, http.ErrServerClosed) {
						err = nil
					}
					metricsErrCh <- err
				}()
			}
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				ps.Directory.PruneLoop(ctx)
			}()
			go func() {
				defer wg.Done()
				ps.Ledger.ExpireLoop(ctx)
			}()
			shutdownDone := make(chan struct{})
			go func() {
				defer close(shutdownDone)
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
				if metricsSrv != nil {
					_ = metricsSrv.Shutdown(sctx)
				}
			}()

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Axpace unified platform server listening: %s -> %s\n", "Axpace 통합 플랫폼 서버 실행 중: %s → %s\n"), strings.TrimRight(selfURL, "/"), ln.Addr())
			if metricsLn != nil {
				fmt.Fprintf(out, tr("Internal metrics endpoint (private/loopback only): http://%s/metrics\n", "내부 메트릭 엔드포인트 (사설/루프백 네트워크 전용): http://%s/metrics\n"), metricsLn.Addr())
			}
			fmt.Fprintf(out, tr("Web frontend: %s   Data: %s   Initial credits: %d\n", "웹 프론트엔드: %s   데이터: %s   초기 크레딧: %d\n"), strings.TrimRight(webURL, "/"), dataDir, initialGrant)
			fmt.Fprintf(out, tr("Pair hub: axpace login --platform %s\n", "허브 연결: axpace login --platform %s\n"), strings.TrimRight(selfURL, "/"))

			serveErr := srv.Serve(ln)
			stop()
			<-shutdownDone
			wg.Wait()
			var metricsServeErr error
			if metricsErrCh != nil {
				metricsServeErr = <-metricsErrCh
			}
			if !errors.Is(serveErr, http.ErrServerClosed) {
				return serveErr
			}
			return metricsServeErr
		},
	}

	f := cmd.Flags()
	f.StringVar(&listen, "listen", "127.0.0.1:7800", tr("Listen address", "듣는 주소"))
	f.StringVar(&selfURL, "url", "", tr("Public platform server URL (required, or AXPACE_PLATFORM_URL)", "플랫폼 서버 공개 주소 (필수, 또는 AXPACE_PLATFORM_URL)"))
	f.StringVar(&webURL, "web-url", "", tr("Connected web frontend URL (default https://axpace.app)", "연결된 Axpace-web 프론트엔드 주소 (기본 https://axpace.app)"))
	f.StringVar(&dataDir, "data-dir", "", tr("SQLite data directory (default ~/.axpace/platform)", "SQLite 데이터 저장 폴더 (기본 ~/.axpace/platform)"))
	f.StringVar(&corsOrigins, "cors-origins", "", tr("Extra allowed CORS origins (comma-separated)", "추가 CORS 허용 Origin (쉼표 구분)"))
	f.Int64Var(&initialGrant, "initial-grant", 100, tr("Initial free credit grant per signed-in account (once per user)", "로그인 계정당 1회 초기 지급 무료 크레딧"))
	f.StringVar(&adminToken, "admin-token", "", tr("Ledger admin token (or AXPACE_LEDGER_ADMIN_TOKEN)", "원장 관리자 토큰 (또는 AXPACE_LEDGER_ADMIN_TOKEN)"))
	f.StringVar(&metricsToken, "metrics-token", "", tr("Prometheus /metrics bearer token (or AXPACE_METRICS_TOKEN)", "/metrics Prometheus 인증 토큰 (또는 AXPACE_METRICS_TOKEN)"))
	f.StringVar(&metricsListen, "metrics-listen", "", tr("Dedicated private/loopback-only /metrics listen address (e.g. :9091 for Fly.io [metrics], or AXPACE_METRICS_LISTEN)", "사설/루프백 네트워크 전용 /metrics 리슨 주소 (예: Fly.io [metrics]용 :9091, 또는 AXPACE_METRICS_LISTEN)"))
	f.BoolVar(&allowHTTP, "allow-http", false, tr("Allow http:// for local testing (do not use in production)", "http:// 및 로컬 테스트 허용 (운영 금지)"))
	f.BoolVar(&allowDevAuth, "allow-dev-auth", false, tr("Allow dev quick sign-in and test credit top-ups", "개발용 간편 로그인 및 테스트 크레딧 충전 허용"))
	f.BoolVar(&demoHub, "demo-hub", false, tr("Start built-in official demo Spaces (sandbox-echo 0 cr, escrow-demo 10 cr)", "공식 데모 스페이스(sandbox-echo 0 cr, escrow-demo 10 cr) 함께 실행"))
	f.BoolVar(&trustProxy, "trust-proxy", false, tr("Trust reverse-proxy X-Forwarded-For header", "리버스 프록시 X-Forwarded-For 신뢰"))
	f.StringVar(&clientIPHdr, "client-ip-header", "", tr("Proxy client IP header name", "프록시 클라이언트 IP 헤더 이름"))
	f.StringVar(&extraDirAuds, "directory-extra-audiences", "", tr("Extra directory JWT audience URLs (comma-separated, e.g. https://directory.axpace.app)", "추가 디렉터리 JWT audience URL 목록 (쉼표 구분, 예: https://directory.axpace.app)"))
	f.IntVar(&authRatePerMin, "auth-rpm", 0, tr("Auth API requests per IP per minute (0 = default 30, -1 = unlimited)", "인증 API IP당 분당 요청 제한 (0=기본 30, -1=무제한)"))
	f.IntVar(&orderRatePerMin, "order-rpm", 0, tr("Order write API requests per IP per minute (0 = default 30, -1 = unlimited)", "주문 쓰기 API IP당 분당 요청 제한 (0=기본 30, -1=무제한)"))
	f.IntVar(&apiRatePerMin, "api-rpm", 0, tr("General platform API requests per IP per minute (0 = default 120, -1 = unlimited)", "일반 플랫폼 API IP당 분당 요청 제한 (0=기본 120, -1=무제한)"))
	return cmd
}

func envTruthy(name string) bool {
	v := strings.TrimSpace(os.Getenv(name))
	return strings.EqualFold(v, "true") || v == "1"
}
