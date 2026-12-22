package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/hub"
)

func newDirectoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "directory",
		Short: tr("Central directory: discover peer Spaces without exchanging URLs", "중앙 디렉터리: 링크 없이 다른 사람의 스페이스 찾기"),
		Long: tr(
			"The central directory is a phonebook of hubs. Hubs register their published Spaces,\nand `axpace find` (and MCP find_spaces) searches it alongside known peers.\nPicking a Space from the directory pins the peer automatically; outbound confirmation still applies.\nTasks and results always flow directly between hubs, never through the directory.",
			"중앙 디렉터리는 허브들의 전화번호부입니다. 허브는 공개한 스페이스를 디렉터리에 올리고,\naxpace find와 에이전트의 find_spaces는 디렉터리도 함께 찾습니다. 디렉터리에서 찾은 스페이스를\n고르면 그 허브를 목록(peer)에 자동으로 추가한 뒤 보냅니다. 보내기 전 확인은 그대로입니다.\n요청과 결과는 디렉터리를 거치지 않고 허브끼리 바로 오갑니다.",
		),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return showDirectory(cmd) },
	}
	cmd.AddCommand(newDirectoryUseCmd(), newDirectoryOffCmd(), newDirectoryStatusCmd(), newDirectoryServeCmd())
	return cmd
}

func newDirectoryStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: tr("Show active directory and hub listing status", "쓰는 디렉터리와 내 허브의 등록 상태"),
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return showDirectory(cmd) },
	}
}

func showDirectory(cmd *cobra.Command) error {
	e, err := loadEnv()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	var st hub.DirectoryStatus
	if err := e.admin(cmd.Context(), "/axpace/api/directory", &st); err == nil {
		if st.URL == "" {
			fmt.Fprintln(out, tr("Directory: disabled (enable official directory: axpace directory use)", "디렉터리: 쓰지 않음 (공식 디렉터리 사용: axpace directory use)"))
			return nil
		}
		suffix := ""
		def := strings.TrimRight(directory.DefaultURL, "/")
		if strings.TrimRight(st.URL, "/") == def && e.cfg.Directory.URL == "" && os.Getenv("AXPACE_DIRECTORY") == "" {
			suffix = tr(" (official default)", " (공식 기본값)")
		}
		fmt.Fprintf(out, tr("Directory: %s%s\n", "디렉터리: %s%s\n"), st.URL, suffix)
		printDirStatus(out, st)
		return nil
	}
	eff := e.cfg.Directory.EffectiveURL(directory.DefaultURL)
	if eff == "" {
		fmt.Fprintln(out, tr("Directory: disabled (enable official directory: axpace directory use)", "디렉터리: 쓰지 않음 (공식 디렉터리 사용: axpace directory use)"))
		return nil
	}
	suffix := ""
	if strings.TrimRight(eff, "/") == strings.TrimRight(directory.DefaultURL, "/") && e.cfg.Directory.URL == "" && os.Getenv("AXPACE_DIRECTORY") == "" {
		suffix = tr(" (official default)", " (공식 기본값)")
	}
	fmt.Fprintf(out, tr("Directory: %s%s\n", "디렉터리: %s%s\n"), eff, suffix)
	fmt.Fprintln(out, tr("Listing:   hub is stopped (will register on start)", "등록:     허브가 꺼져 있습니다 (켜지면 등록합니다)"))
	return nil
}

func printDirStatus(out io.Writer, st hub.DirectoryStatus) {
	switch {
	case st.Error != "":
		fmt.Fprintf(out, tr("Listing:   failed: %s\n", "등록:     실패: %s\n"), st.Error)
	case st.Listed:
		fmt.Fprintf(out, tr("Listing:   %d published Space(s) listed (%s)\n", "등록:     공개 스페이스 %d개가 올라가 있습니다 (%s)\n"), st.Agents, st.RegisteredAt.Local().Format("01-02 15:04"))
	case st.Note != "":
		fmt.Fprintf(out, tr("Listing:   %s\n", "등록:     %s\n"), st.Note)
	default:
		fmt.Fprintln(out, tr("Listing:   not yet registered", "등록:     아직 안 됨"))
	}
}

func newDirectoryUseCmd() *cobra.Command {
	var unlisted bool
	cmd := &cobra.Command{
		Use:   tr("use [directory-url|default]", "use [디렉터리 주소|default]"),
		Short: tr("Connect to a directory: list published Spaces and include it in find (defaults to official)", "디렉터리 쓰기: 공개 스페이스를 올리고 find에서 함께 찾기 (생략 시 공식 디렉터리)"),
		Example: `  axpace directory use                                            # connect official directory
  axpace directory use https://directory.example.com
  axpace directory use https://directory.example.com --unlisted   # search only without listing this hub`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			raw := ""
			if len(args) == 1 {
				raw = strings.TrimSpace(args[0])
			}
			if raw == "" || strings.EqualFold(raw, "default") || strings.EqualFold(raw, "official") {
				raw = directory.DefaultURL
			}
			u := strings.TrimRight(raw, "/")
			if err := checkPublicURL(u); err != nil {
				return errors.New(tr("directory URL must be https://host", "디렉터리 주소는 https://호스트 형태여야 합니다"))
			}
			e.cfg.Directory = config.Directory{URL: u, Unlisted: unlisted, Disabled: false}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Directory set to %s.\n", "디렉터리를 %s로 정했습니다.\n"), u)
			if envDir := strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY")); envDir != "" {
				fmt.Fprintf(out, tr("Note: AXPACE_DIRECTORY=%s in your shell overrides config.yaml.\n", "참고: 현재 셸의 AXPACE_DIRECTORY=%s 환경변수가 config.yaml보다 우선합니다.\n"), envDir)
			}
			if !e.hubRunning(cmd.Context()) {
				fmt.Fprintln(out, tr("Will register when the hub starts.", "허브가 켜지면 등록합니다."))
				return nil
			}
			if err := e.reloadHub(cmd.Context(), io.Discard); err != nil {
				return err
			}
			var st hub.DirectoryStatus
			_ = e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/directory/register", nil, &st)
			printDirStatus(out, st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&unlisted, "unlisted", false, tr("Search only without listing this hub", "내 허브는 올리지 않고 찾기만 하기"))
	return cmd
}

func newDirectoryOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: tr("Stop using the directory (also unlists this hub)", "디렉터리 그만 쓰기 (내 허브도 디렉터리에서 내림)"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			e.cfg.Directory = config.Directory{Disabled: true}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if envDir := strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY")); envDir != "" {
				fmt.Fprintf(out, tr("Note: AXPACE_DIRECTORY=%s in your shell overrides config.yaml.\n", "참고: 현재 셸의 AXPACE_DIRECTORY=%s 환경변수가 config.yaml보다 우선합니다.\n"), envDir)
			}
			if e.hubRunning(cmd.Context()) {
				// The hub takes itself out of the old directory when it switches.
				if err := e.reloadHub(cmd.Context(), io.Discard); err != nil {
					return err
				}
			}
			fmt.Fprintln(out, tr("Directory disabled. Already-added peers (`axpace peer list`) remain intact.", "디렉터리를 쓰지 않습니다. 이미 목록에 추가한 허브(axpace peer list)는 그대로입니다."))
			return nil
		},
	}
}

func newDirectoryServeCmd() *cobra.Command {
	var listen, selfURL, dbPath, clientIPHeader, metricsToken string
	var allowHTTP, trustProxy bool
	var searchRPM, registerRPM int
	cmd := &cobra.Command{
		Use:   "serve",
		Short: tr("Run a central directory server", "디렉터리 서버 실행 (여러 사람이 함께 쓸 곳에 띄우세요)"),
		Long: tr(
			"Runs a directory server where hubs list and search published agents.\n--url is the public URL clients use to reach this server (used to verify hub token audiences).\nHubs are only listed after the directory connects directly to their public URL and verifies signatures.\nAlso configurable via AXPACE_DIRECTORY_URL, AXPACE_DIRECTORY_LISTEN (or PORT), and AXPACE_DIRECTORY_DB.",
			"허브들이 공개 에이전트를 올리고 찾는 디렉터리 서버를 실행합니다.\n--url은 다른 사람들이 이 서버에 닿는 주소(터널이나 서버 도메인)입니다. 허브의 서명 토큰이 이 주소로 만들어졌는지 확인합니다.\n디렉터리는 허브가 알려 준 공개 주소에 직접 접속해 서명을 확인한 뒤에만 올립니다.\n환경변수 AXPACE_DIRECTORY_URL, AXPACE_DIRECTORY_LISTEN(또는 PORT), AXPACE_DIRECTORY_DB로도 설정할 수 있습니다.",
		),
		Example: `  axpace directory serve --url https://directory.axpace.app --listen 0.0.0.0:7790`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				selfURL = strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_URL"))
			}
			if selfURL == "" {
				return errors.New(tr("--url (or AXPACE_DIRECTORY_URL) is required (public URL of this directory)", "--url(또는 AXPACE_DIRECTORY_URL)이 필요합니다 (이 디렉터리의 공개 주소)"))
			}
			if err := checkPublicURL(selfURL); err != nil {
				return err
			}
			if !cmd.Flags().Changed("listen") {
				if v := strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_LISTEN")); v != "" {
					listen = v
				} else if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
					listen = "0.0.0.0:" + port
				}
			}
			if dbPath == "" {
				dbPath = strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_DB"))
			}
			if dbPath == "" {
				home, err := config.Home()
				if err != nil {
					return err
				}
				if err := os.MkdirAll(home, 0o700); err != nil {
					return err
				}
				dbPath = filepath.Join(home, "directory.db")
			} else if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
				return err
			}
			if !cmd.Flags().Changed("allow-http") {
				allowHTTP = strings.EqualFold(os.Getenv("AXPACE_DIRECTORY_ALLOW_HTTP"), "true") || os.Getenv("AXPACE_DIRECTORY_ALLOW_HTTP") == "1"
			}
			if !cmd.Flags().Changed("trust-proxy") {
				trustProxy = strings.EqualFold(os.Getenv("AXPACE_DIRECTORY_TRUST_PROXY"), "true") || os.Getenv("AXPACE_DIRECTORY_TRUST_PROXY") == "1"
			}
			if !cmd.Flags().Changed("client-ip-header") {
				clientIPHeader = strings.TrimSpace(os.Getenv("AXPACE_DIRECTORY_CLIENT_IP_HEADER"))
			}
			if !cmd.Flags().Changed("search-rpm") {
				if n, err := strconv.Atoi(os.Getenv("AXPACE_DIRECTORY_SEARCH_RPM")); err == nil && n != 0 {
					searchRPM = n
				}
			}
			if !cmd.Flags().Changed("register-rpm") {
				if n, err := strconv.Atoi(os.Getenv("AXPACE_DIRECTORY_REGISTER_RPM")); err == nil && n != 0 {
					registerRPM = n
				}
			}
			if metricsToken == "" {
				metricsToken = strings.TrimSpace(os.Getenv("AXPACE_METRICS_TOKEN"))
			}
			s, err := directory.Open(dbPath, selfURL)
			if err != nil {
				return err
			}
			defer s.Close()
			s.AllowHTTP = allowHTTP
			s.TrustProxy = trustProxy
			s.ClientIPHeader = clientIPHeader
			s.SearchRatePerMin = searchRPM
			s.RegisterRatePerMin = registerRPM
			s.MetricsToken = metricsToken
			s.Log = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			srv := &http.Server{
				Handler:           s.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				ReadTimeout:       15 * time.Second,
				WriteTimeout:      30 * time.Second,
				IdleTimeout:       60 * time.Second,
				BaseContext:       func(net.Listener) context.Context { return ctx },
			}
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.PruneLoop(ctx)
			}()
			shutdownDone := make(chan struct{})
			go func() {
				defer close(shutdownDone)
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			fmt.Fprintf(cmd.OutOrStdout(), tr("Axpace directory listening: %s -> %s\nStorage: %s\nUse from a hub: axpace directory use %s\n", "Axpace 디렉터리 실행 중: %s → %s\n저장: %s\n허브에서 쓰기: axpace directory use %s\n"),
				selfURL, ln.Addr(), dbPath, selfURL)
			serveErr := srv.Serve(ln)
			stop()
			<-shutdownDone
			wg.Wait()
			if !errors.Is(serveErr, http.ErrServerClosed) {
				return serveErr
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7790", tr("Listen address", "듣는 주소"))
	cmd.Flags().StringVar(&selfURL, "url", "", tr("Public URL of this directory (required)", "이 디렉터리의 공개 주소 (필수)"))
	cmd.Flags().StringVar(&dbPath, "db", "", tr("Storage file (default ~/.axpace/directory.db)", "저장 파일 (기본 ~/.axpace/directory.db)"))
	cmd.Flags().BoolVar(&allowHTTP, "allow-http", false, tr("Allow non-https hub URLs (local testing only)", "https가 아닌 허브 주소도 받기 (내 컴퓨터에서 시험할 때만)"))
	cmd.Flags().BoolVar(&trustProxy, "trust-proxy", false, tr("Trust X-Forwarded-For/X-Real-IP from local/private reverse proxies", "로컬/사설 리버스 프록시의 X-Forwarded-For/X-Real-IP 신뢰"))
	cmd.Flags().StringVar(&clientIPHeader, "client-ip-header", "", tr("Client IP header passed by reverse proxy (e.g. Fly-Client-IP)", "리버스 프록시가 전달하는 클라이언트 IP 헤더 이름 (예: Fly-Client-IP)"))
	cmd.Flags().IntVar(&searchRPM, "search-rpm", 120, tr("Max search requests per minute per IP (-1: unlimited)", "IP당 분당 검색 요청 한도 (-1: 무제한)"))
	cmd.Flags().IntVar(&registerRPM, "register-rpm", 30, tr("Max register requests per minute per IP (-1: unlimited)", "IP당 분당 등록 요청 한도 (-1: 무제한)"))
	cmd.Flags().StringVar(&metricsToken, "metrics-token", "", tr("Prometheus /metrics bearer token (or AXPACE_METRICS_TOKEN)", "/metrics Prometheus 인증 토큰 (또는 AXPACE_METRICS_TOKEN)"))
	return cmd
}
