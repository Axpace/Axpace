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
	"strings"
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
		Short: "중앙 디렉터리: 링크 없이 다른 사람의 스페이스 찾기",
		Long: `중앙 디렉터리는 허브들의 전화번호부입니다. 허브는 공개한 스페이스를 디렉터리에 올리고,
axpace find와 에이전트의 find_spaces는 디렉터리도 함께 찾습니다. 디렉터리에서 찾은 스페이스를
고르면 그 허브를 목록(peer)에 자동으로 추가한 뒤 보냅니다. 보내기 전 확인은 그대로입니다.
요청과 결과는 디렉터리를 거치지 않고 허브끼리 바로 오갑니다.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return showDirectory(cmd) },
	}
	cmd.AddCommand(newDirectoryUseCmd(), newDirectoryOffCmd(), newDirectoryStatusCmd(), newDirectoryServeCmd())
	return cmd
}

func newDirectoryStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "쓰는 디렉터리와 내 허브의 등록 상태",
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
	if e.cfg.Directory.URL == "" {
		fmt.Fprintln(out, "디렉터리: 쓰지 않음 (axpace directory use <주소>)")
		return nil
	}
	fmt.Fprintf(out, "디렉터리: %s\n", e.cfg.Directory.URL)
	var st hub.DirectoryStatus
	if err := e.admin(cmd.Context(), "/axpace/api/directory", &st); err != nil {
		fmt.Fprintln(out, "등록:     허브가 꺼져 있습니다 (켜지면 등록합니다)")
		return nil
	}
	printDirStatus(out, st)
	return nil
}

func printDirStatus(out io.Writer, st hub.DirectoryStatus) {
	switch {
	case st.Error != "":
		fmt.Fprintf(out, "등록:     실패: %s\n", st.Error)
	case st.Listed:
		fmt.Fprintf(out, "등록:     공개 스페이스 %d개가 올라가 있습니다 (%s)\n", st.Agents, st.RegisteredAt.Local().Format("01-02 15:04"))
	case st.Note != "":
		fmt.Fprintf(out, "등록:     %s\n", st.Note)
	default:
		fmt.Fprintln(out, "등록:     아직 안 됨")
	}
}

func newDirectoryUseCmd() *cobra.Command {
	var unlisted bool
	cmd := &cobra.Command{
		Use:   "use <디렉터리 주소>",
		Short: "디렉터리 쓰기: 공개 스페이스를 올리고 find에서 함께 찾기",
		Example: `  axpace directory use https://directory.example.com
  axpace directory use https://directory.example.com --unlisted   # 찾기만, 내 허브는 올리지 않음`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			u := strings.TrimRight(strings.TrimSpace(args[0]), "/")
			if err := checkPublicURL(u); err != nil {
				return errors.New("디렉터리 주소는 https://호스트 형태여야 합니다")
			}
			e.cfg.Directory = config.Directory{URL: u, Unlisted: unlisted}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "디렉터리를 %s로 정했습니다.\n", u)
			if !e.hubRunning(cmd.Context()) {
				fmt.Fprintln(out, "허브가 켜지면 등록합니다.")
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
	cmd.Flags().BoolVar(&unlisted, "unlisted", false, "내 허브는 올리지 않고 찾기만 하기")
	return cmd
}

func newDirectoryOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "디렉터리 그만 쓰기 (내 허브도 디렉터리에서 내림)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			old := e.cfg.Directory.URL
			e.cfg.Directory = config.Directory{}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			if old != "" && e.hubRunning(cmd.Context()) {
				// The hub takes itself out of the old directory when it switches.
				if err := e.reloadHub(cmd.Context(), io.Discard); err != nil {
					return err
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "디렉터리를 쓰지 않습니다. 이미 목록에 추가한 허브(axpace peer list)는 그대로입니다.")
			return nil
		},
	}
}

func newDirectoryServeCmd() *cobra.Command {
	var listen, selfURL, dbPath string
	var allowHTTP bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "디렉터리 서버 실행 (여러 사람이 함께 쓸 곳에 띄우세요)",
		Long: `허브들이 공개 에이전트를 올리고 찾는 디렉터리 서버를 실행합니다.
--url은 다른 사람들이 이 서버에 닿는 주소(터널이나 서버 도메인)입니다. 허브의 서명 토큰이 이 주소로 만들어졌는지 확인합니다.
디렉터리는 허브가 알려 준 공개 주소에 직접 접속해 서명을 확인한 뒤에만 올립니다.`,
		Example: `  axpace directory serve --url https://directory.example.com --listen 127.0.0.1:7790`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				return errors.New("--url이 필요합니다 (이 디렉터리의 공개 주소)")
			}
			if err := checkPublicURL(selfURL); err != nil {
				return err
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
			}
			s, err := directory.Open(dbPath, selfURL)
			if err != nil {
				return err
			}
			defer s.Close()
			s.AllowHTTP = allowHTTP
			s.Log = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			go func() {
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			fmt.Fprintf(cmd.OutOrStdout(), "Axpace 디렉터리 실행 중: %s → %s\n저장: %s\n허브에서 쓰기: axpace directory use %s\n",
				selfURL, ln.Addr(), dbPath, selfURL)
			if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7790", "듣는 주소")
	cmd.Flags().StringVar(&selfURL, "url", "", "이 디렉터리의 공개 주소 (필수)")
	cmd.Flags().StringVar(&dbPath, "db", "", "저장 파일 (기본 ~/.axpace/directory.db)")
	cmd.Flags().BoolVar(&allowHTTP, "allow-http", false, "https가 아닌 허브 주소도 받기 (내 컴퓨터에서 시험할 때만)")
	return cmd
}
