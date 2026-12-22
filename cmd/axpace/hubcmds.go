package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/relay"
	"github.com/axpace/axpace/internal/store"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: tr("Create ~/.axpace and generate the hub key pair", "~/.axpace를 만들고 허브 키를 발급"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := config.Home()
			if err != nil {
				return err
			}
			if _, err := os.Stat(filepath.Join(home, config.ConfigFile)); err == nil {
				return fmt.Errorf(tr("already initialized: %s", "이미 초기화되어 있습니다: %s"), home)
			}
			if err := os.MkdirAll(home, 0o700); err != nil {
				return err
			}
			priv, err := identity.GenerateKey(filepath.Join(home, config.KeyFile))
			if err != nil {
				return err
			}
			cfg := &config.Config{MaxHops: config.DefaultMaxHops, Spaces: []config.Space{}}
			if err := config.Save(home, cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Initialized: %s\n", "초기화했습니다: %s\n"), home)
			fmt.Fprintf(out, tr("Hub ID: %s\n", "허브 ID: %s\n"), identity.HubIDOf(priv))
			fmt.Fprintln(out, tr("Next: axpace space add review --runner claude --cwd <folder>, then axpace serve -d", "다음: axpace space add review --runner claude --cwd <폴더>, 그리고 axpace serve -d"))
			return nil
		},
	}
}

func newServeCmd() *cobra.Command {
	var socket, tcp, publicURL, publicListen, relayURL string
	var background, remoteControl bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: tr("Run the hub (-d: run in background after closing the terminal)", "허브 실행 (-d: 백그라운드로 띄우고 터미널을 닫아도 계속)"),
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
					fmt.Fprintf(cmd.OutOrStdout(), tr("Hub is already running: %s\n", "허브가 이미 실행 중입니다: %s\n"), e.socket)
					return nil
				}
				var extra []string
				if tcp != "" {
					extra = append(extra, "--tcp", tcp)
				}
				if publicURL != "" {
					extra = append(extra, "--public", publicURL)
				}
				if publicListen != "" {
					extra = append(extra, "--public-listen", publicListen)
				}
				if relayURL != "" {
					extra = append(extra, "--relay", relayURL)
				}
				if remoteControl {
					extra = append(extra, "--remote-control")
				}
				if err := e.startDaemon(cmd.Context(), extra...); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), tr("Started hub in the background: %s\nLog:  %s\nStop: axpace stop\n", "허브를 백그라운드로 켰습니다: %s\n로그: %s\n끄기: axpace stop\n"),
					e.socket, filepath.Join(e.home, config.LogDir, HubLogFile))
				return nil
			}
			if tcp != "" {
				e.cfg.TCP = tcp
			}
			if publicURL != "" && relayURL != "" {
				return errors.New(tr("--public and --relay cannot be used together", "--public과 --relay는 동시에 지정할 수 없습니다"))
			}
			if publicURL != "" {
				e.cfg.Public.URL = publicURL
			}
			if publicListen != "" {
				e.cfg.Public.Listen = publicListen
			}
			if relayURL != "" {
				e.cfg.Relay.URL = relayURL
			}
			if cmd.Flags().Changed("remote-control") {
				e.cfg.Relay.Control = remoteControl
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			hubID := identity.HubIDOf(priv)

			useRelay := false
			if relayURL != "" || (e.cfg.Public.URL == "" && e.cfg.Relay.URL != "") {
				if err := checkPublicURL(e.cfg.Relay.URL); err != nil {
					return fmt.Errorf(tr("invalid relay URL: %w", "중계 서버 주소 오류: %w"), err)
				}
				e.cfg.Public.URL = relay.HubURL(e.cfg.Relay.URL, hubID)
				useRelay = true
			}
			if e.cfg.Public.URL != "" && !useRelay {
				if err := checkHubPublicURL(e.cfg.Public.URL); err != nil {
					return err
				}
				if e.cfg.Public.Listen == "" {
					e.cfg.Public.Listen = config.DefaultPublicListen
				}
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
			var pubLn net.Listener
			if e.cfg.Public.URL != "" && !useRelay {
				if pubLn, err = net.Listen("tcp", e.cfg.Public.Listen); err != nil {
					ln.Close()
					if tcpLn != nil {
						tcpLn.Close()
					}
					return fmt.Errorf(tr("cannot open public listener (%s): %w", "공개 입구를 열 수 없습니다 (%s): %w"), e.cfg.Public.Listen, err)
				}
			}
			closeListeners := func() {
				ln.Close()
				if tcpLn != nil {
					tcpLn.Close()
				}
				if pubLn != nil {
					pubLn.Close()
				}
			}
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			db, err := store.Open(filepath.Join(e.home, config.DBFile))
			if err != nil {
				closeListeners()
				return err
			}
			defer db.Close()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			exe, _ := os.Executable()
			// The terminal closing (SIGHUP) doesn't stop a hub started with -d; it has no terminal.
			dirCfg := e.cfg.Directory
			dirCfg.URL = dirCfg.EffectiveURL(directory.DefaultURL)
			h, err := hub.New(hub.Options{
				OnShutdown: stop,
				Reload: func() (*config.Config, error) {
					c, rerr := config.Load(e.home)
					if rerr != nil {
						return nil, rerr
					}
					c.Directory.URL = c.Directory.EffectiveURL(directory.DefaultURL)
					return c, nil
				},
				SaveConfig: func(c *config.Config) error {
					return config.Save(e.home, c)
				},
				Directory: dirCfg,
				Ledger:    e.cfg.Ledger,
				Socket:    e.socket, AxpaceBin: exe, HubID: hubID,
				MaxHops: e.cfg.MaxHops, Spaces: e.cfg.Spaces, CustomRunners: e.cfg.CustomRunners,
				DB: db, Logger: logger,
				Key: priv, Public: e.cfg.Public,
				Credentials: auth.DefaultStore(e.home),
				WorkDir:     filepath.Join(e.home, config.WorkDir), FilesDir: filepath.Join(e.home, config.FilesDir),
			})
			if err != nil {
				closeListeners()
				return err
			}
			if rep, err := h.Recover(cmd.Context()); err != nil {
				closeListeners()
				return err
			} else if rep.MailboxRestored+rep.ApprovalsPending+rep.InputRequiredKept+rep.PeersToResume+rep.FailedUnrecovered > 0 {
				logger.Info(tr("recovered tasks from previous run", "지난 실행의 작업을 복구했습니다"),
					"mailbox", rep.MailboxRestored, "approvals", rep.ApprovalsPending,
					"inputRequired", rep.InputRequiredKept, "peers", rep.PeersToResume,
					"failed", rep.FailedUnrecovered)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = h.Close(ctx)
			}()

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Axpace hub %s running: %s\n", "Axpace 허브 %s 실행 중: %s\n"), hubID, e.socket)
			if tcpLn != nil {
				fmt.Fprintf(out, tr("TCP listener:    http://%s (token required: axpace token)\n", "TCP 입구:  http://%s (토큰 필요: axpace token)\n"), tcpLn.Addr())
			}
			if pubLn != nil {
				fmt.Fprintf(out, tr("Public listener: %s -> %s (point your tunnel here)\n", "공개 입구: %s → %s (터널이 이 주소로 연결되어야 합니다)\n"), e.cfg.Public.URL, pubLn.Addr())
				fmt.Fprintf(out, tr("Share link:      %s (peers run: axpace peer add %s)\n", "공유 링크: %s (다른 사람은 axpace peer add %s)\n"), e.cfg.Public.URL, e.cfg.Public.URL)
			} else if useRelay {
				fmt.Fprintf(out, tr("Relay tunnel:    %s (outbound only, no extra tunnel needed)\n", "중계 터널: %s (아웃바운드 연결, 별도 터널 불필요)\n"), e.cfg.Relay.URL)
				fmt.Fprintf(out, tr("Share link:      %s (peers run: axpace peer add %s)\n", "공유 링크: %s (다른 사람은 axpace peer add %s)\n"), e.cfg.Public.URL, e.cfg.Public.URL)
			}
			if dirCfg.URL != "" {
				fmt.Fprintf(out, tr("Directory:       %s (lists published Spaces & searches in find; disable: axpace directory off)\n", "디렉터리: %s (공개 스페이스를 올리고 find에서 함께 찾음, 끄기: axpace directory off)\n"), dirCfg.URL)
			}
			for _, s := range e.cfg.Spaces {
				pub := ""
				if s.Publish != nil {
					pub = tr("  [published]", "  [공개]")
				}
				loc := s.Cwd
				if loc == "" && s.URL != "" {
					loc = s.URL
				}
				fmt.Fprintf(out, "  %-16s %-13s %s%s\n", s.Name, s.Runner, loc, pub)
			}
			if len(e.cfg.Spaces) == 0 {
				fmt.Fprintln(out, tr("  (no Spaces registered: axpace space add review --runner claude)", "  (등록된 스페이스 없음: axpace space add review --runner claude)"))
			}

			// If one listener fails, stop all.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go h.Background(ctx)
			errc := make(chan error, 3)
			n := 1
			go func() { errc <- h.Serve(ctx, ln); cancel() }()
			if tcpLn != nil {
				n++
				go func() { errc <- h.ServeTCP(ctx, tcpLn, tcpToken); cancel() }()
			}
			if pubLn != nil {
				n++
				go func() { errc <- h.ServePublic(ctx, pubLn); cancel() }()
			}
			var relayDone chan struct{}
			var controlDone chan struct{}
			if useRelay {
				relayDone = make(chan struct{})
				rc := &relay.Client{
					RelayURL: e.cfg.Relay.URL,
					Key:      priv,
					Handler:  h.PublicHandler(),
					Log:      logger.With("component", "relay"),
					OnStatus: h.SetRelayStatus,
				}
				go func() {
					defer close(relayDone)
					if err := rc.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
						logger.Error(tr("relay client stopped", "중계 클라이언트 종료"), "err", err)
					}
				}()
				if e.cfg.Relay.Control {
					controlDone = make(chan struct{})
					cc := &relay.Client{
						RelayURL: e.cfg.Relay.URL,
						Key:      priv,
						Handler:  h.Handler(),
						Control:  true,
						Log:      logger.With("component", "relay-control"),
					}
					go func() {
						defer close(controlDone)
						if err := cc.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
							logger.Error(tr("remote-control relay client stopped", "원격 제어 중계 클라이언트 종료"), "err", err)
						}
					}()
				}
			}
			var errs []error
			for range n {
				errs = append(errs, <-errc)
			}
			if relayDone != nil {
				<-relayDone
			}
			if controlDone != nil {
				<-controlDone
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVarP(&background, "detach", "d", false, tr("Run in the background (keeps running after terminal closes)", "백그라운드로 실행 (herdr처럼 터미널을 닫아도 계속 돎)"))
	cmd.Flags().StringVar(&socket, "socket", "", tr("Unix socket path (default: ~/.axpace/axpace.sock)", "유닉스 소켓 경로 (기본: ~/.axpace/axpace.sock)"))
	cmd.Flags().StringVar(&tcp, "tcp", "", tr("Also open loopback TCP listener for standard A2A tools, e.g. 127.0.0.1:7777 (token required)", "일반 A2A 도구용 TCP 입구도 열기, 예: 127.0.0.1:7777 (토큰 필요, 루프백만, 기본 꺼짐)"))
	cmd.Flags().StringVar(&publicURL, "public", "", tr("Public tunnel URL, e.g. https://my-hub.example.com (sets public.url)", "내 터널 주소, 예: https://my-hub.example.com (공개 입구를 엶. config의 public.url)"))
	cmd.Flags().StringVar(&publicListen, "public-listen", "", tr("Public listener address (default 127.0.0.1:7780; point tunnel here)", "공개 입구가 듣는 주소 (기본 127.0.0.1:7780, 터널을 여기로 연결)"))
	cmd.Flags().StringVar(&relayURL, "relay", "", tr("Relay server URL, e.g. https://relay.example.com (public URL without tunnel)", "중계 서버 주소, 예: https://relay.example.com (터널 없이 공개 주소 확보)"))
	cmd.Flags().BoolVar(&remoteControl, "remote-control", false, tr("Also open remote-control tunnel for the web dashboard (auto-enabled by `axpace login`)", "중계 서버를 통한 웹 대시보드 원격 제어 터널도 함께 열기 (`axpace login` 시 자동 활성)"))
	return cmd
}

func checkPublicURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return fmt.Errorf(tr("public URL must be https://host: %s", "공개 주소는 https://호스트 형태여야 합니다: %s"), s)
	}
	if u.Scheme == "http" && !hub.IsLoopbackHost(u.Host) {
		fmt.Fprintln(os.Stderr, tr("Warning: public URL is not https. Tokens and results will be sent unencrypted.", "주의: 공개 주소가 https가 아닙니다. 토큰과 결과가 암호화되지 않은 채 오갑니다"))
	}
	return nil
}

// checkHubPublicURL checks the tunnel or relayed hub address given for the public entrance.
func checkHubPublicURL(s string) error {
	u, err := url.Parse(s)
	validPath := u != nil && (u.Path == "" || u.Path == "/" || relay.IsRelayedHubPath(u.Path))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !validPath {
		return fmt.Errorf(tr("public URL must be https://host or https://relay/h/<hub-id>: %s", "공개 주소는 https://호스트 또는 https://중계서버/h/<허브ID> 형태여야 합니다: %s"), s)
	}
	if u.Scheme == "http" && !hub.IsLoopbackHost(u.Host) {
		fmt.Fprintln(os.Stderr, tr("Warning: public URL is not https. Tokens and results will be sent unencrypted.", "주의: 공개 주소가 https가 아닙니다. 토큰과 결과가 암호화되지 않은 채 오갑니다"))
	}
	return nil
}

func effectivePublicURL(e *env) string {
	if e.cfg.Public.URL != "" {
		return strings.TrimRight(e.cfg.Public.URL, "/")
	}
	if e.cfg.Relay.URL != "" {
		if priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile)); err == nil {
			return relay.HubURL(e.cfg.Relay.URL, identity.HubIDOf(priv))
		}
	}
	return ""
}

func newWhoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: tr("Show hub ID and addresses", "허브 ID와 주소"),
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
			fmt.Fprintf(out, tr("Hub ID:    %s\n", "허브 ID:  %s\n"), identity.HubIDOf(priv))
			fmt.Fprintf(out, tr("Socket:    %s\n", "소켓:     %s\n"), e.socket)
			if e.cfg.TCP != "" {
				fmt.Fprintf(out, tr("TCP:       http://%s (token: axpace token)\n", "TCP 입구: http://%s (토큰: axpace token)\n"), e.cfg.TCP)
			}
			fmt.Fprintf(out, tr("Home:      %s\n", "홈:       %s\n"), e.home)
			var info hub.HubInfo
			if err := e.admin(cmd.Context(), "/axpace/api/hub", &info); err != nil {
				fmt.Fprintln(out, tr("Status:    stopped", "상태:     중지됨"))
				return nil
			}
			fmt.Fprintf(out, tr("Status:    running (%d Space(s))\n", "상태:     실행 중 (스페이스 %d개)\n"), len(info.Spaces))
			if info.PublicURL != "" {
				fmt.Fprintf(out, tr("Public:    %s\n", "공개 주소: %s\n"), info.PublicURL)
				fmt.Fprintf(out, tr("Published: %s\n", "공개 스페이스: %s\n"), strings.Join(info.Published, ", "))
				fmt.Fprintf(out, tr("Share:     axpace peer add %s\n", "공유 링크: axpace peer add %s\n"), info.PublicURL)
			} else {
				fmt.Fprintln(out, tr("Public:    closed (axpace serve --public <tunnel-url>)", "공개 입구: 닫힘 (axpace serve --public <터널 주소>)"))
			}
			var st hub.DirectoryStatus
			if err := e.admin(cmd.Context(), "/axpace/api/directory", &st); err == nil && st.URL != "" {
				fmt.Fprintf(out, tr("Directory: %s\n", "디렉터리: %s\n"), st.URL)
				printDirStatus(out, st)
			}
			return nil
		},
	}
}

func newTokenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: tr("Print token for TCP listener (creates one if missing)", "TCP 입구용 토큰 출력 (없으면 만듦)"),
		Long: tr(
			"Token used by standard A2A tools connecting to `axpace serve --tcp`.\nSend it as 'Authorization: Bearer <token>'. The CLI uses the Unix socket and does not need this.",
			"axpace serve --tcp로 연 TCP 입구에 일반 A2A 도구가 붙을 때 쓰는 토큰입니다.\n요청에 'Authorization: Bearer <토큰>' 헤더로 붙이세요. CLI는 소켓을 쓰므로 필요 없습니다.",
		),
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
