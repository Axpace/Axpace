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
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/identity"
	"github.com/axpace/axpace/internal/ledger"
)

func newCreditsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "credits",
		Short: "크레딧 정산 및 잔액 관리 (양측 서명 영수증 · 중앙 원장)",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return showBalance(cmd) },
	}
	cmd.AddCommand(
		newCreditsBalanceCmd(),
		newCreditsHistoryCmd(),
		newCreditsUseCmd(),
		newCreditsOffCmd(),
		newCreditsSettleCmd(),
		newCreditsGrantCmd(),
		newCreditsServeCmd(),
	)
	return cmd
}

func newCreditsBalanceCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "balance",
		Short: "내 허브의 크레딧 잔액 확인",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return showBalance(cmd) },
	}
}

func showBalance(cmd *cobra.Command) error {
	e, err := loadEnv()
	if err != nil {
		return err
	}
	if e.cfg.Ledger.URL == "" {
		fmt.Fprintln(cmd.OutOrStdout(), "중앙 원장: 설정되지 않음 (axpace credits use https://ledger.example.com)")
		return nil
	}
	priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
	if err != nil {
		return err
	}
	lc := &ledger.Client{URL: e.cfg.Ledger.URL, Key: priv}
	acc, err := lc.Balance(cmd.Context())
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "원장:   %s\n허브:   %s\n잔액:   %d 크레딧\n", e.cfg.Ledger.URL, acc.HubID, acc.Balance)
	return nil
}

func newCreditsHistoryCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "history",
		Short: "최근 크레딧 정산·지급 내역",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if e.cfg.Ledger.URL == "" {
				return errors.New("중앙 원장이 설정되지 않았습니다 (axpace credits use <주소>)")
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			me := identity.HubIDOf(priv)
			lc := &ledger.Client{URL: e.cfg.Ledger.URL, Key: priv}
			list, err := lc.History(cmd.Context(), limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(list) == 0 {
				fmt.Fprintln(out, "거래 내역이 없습니다.")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "시각\t유형\t변동\t상대\t작업\t메모")
			for _, t := range list {
				sign, peer := "-", t.ToHub
				if t.ToHub == me {
					sign, peer = "+", t.FromHub
				}
				fmt.Fprintf(tw, "%s\t%s\t%s%d\t%s\t%s\t%s\n",
					t.At.Local().Format("01-02 15:04"), t.Kind, sign, t.Amount, peer, orDash(t.TaskID), t.Note)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "최대 표시 건수")
	return cmd
}

func newCreditsUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <원장 주소>",
		Short: "중앙 크레딧 원장 서버 연결",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			u := strings.TrimRight(strings.TrimSpace(args[0]), "/")
			if err := checkPublicURL(u); err != nil {
				return errors.New("원장 주소는 https://호스트 형태여야 합니다")
			}
			e.cfg.Ledger = config.Ledger{URL: u}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "중앙 원장을 %s로 정했습니다.\n", u)
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func newCreditsOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "중앙 크레딧 원장 연결 해제",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			e.cfg.Ledger = config.Ledger{}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "중앙 원장 연결을 해제했습니다.")
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func newCreditsSettleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "settle [task-id]",
		Short: "미정산 양측 서명 영수증을 중앙 원장에 정산 요청",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			body := map[string]string{}
			if len(args) == 1 {
				body["task"] = args[0]
			}
			var resp struct {
				Results []ledger.SettleResult `json:"results"`
				Errors  []string              `json:"errors,omitempty"`
			}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/credits/settle", body, &resp); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(resp.Results) == 0 && len(resp.Errors) == 0 {
				fmt.Fprintln(out, "정산할 미정산 영수증이 없습니다.")
				return nil
			}
			for _, r := range resp.Results {
				st := "정산 완료"
				if r.AlreadySettled {
					st = "이미 정산됨"
				}
				fmt.Fprintf(out, "task %s  %d 크레딧  (%s)\n", r.TaskID, r.Amount, st)
			}
			for _, errMsg := range resp.Errors {
				fmt.Fprintf(out, "오류: %s\n", errMsg)
			}
			if len(resp.Errors) > 0 {
				return fmt.Errorf("영수증 %d건 정산 실패", len(resp.Errors))
			}
			return nil
		},
	}
}

func newCreditsGrantCmd() *cobra.Command {
	var adminToken, ledgerURL, note string
	cmd := &cobra.Command{
		Use:   "grant <허브 ID> <크레딧>",
		Short: "관리자 토큰으로 특정 허브에 크레딧 지급",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if adminToken == "" {
				adminToken = strings.TrimSpace(os.Getenv("AXPACE_LEDGER_ADMIN_TOKEN"))
			}
			if adminToken == "" {
				return errors.New("--admin-token(또는 AXPACE_LEDGER_ADMIN_TOKEN)이 필요합니다")
			}
			u := ledgerURL
			if u == "" {
				if e, err := loadEnv(); err == nil {
					u = e.cfg.Ledger.URL
				}
			}
			if u == "" {
				return errors.New("--url 또는 `axpace credits use`로 원장 주소를 지정하세요")
			}
			amt, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil || amt <= 0 {
				return errors.New("크레딧은 양의 정수여야 합니다")
			}
			lc := &ledger.Client{URL: u}
			acc, err := lc.Grant(cmd.Context(), adminToken, args[0], amt, note)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "지급 완료: %s → 잔액 %d 크레딧\n", acc.HubID, acc.Balance)
			return nil
		},
	}
	cmd.Flags().StringVar(&adminToken, "admin-token", "", "원장 서버 관리자 토큰 (또는 AXPACE_LEDGER_ADMIN_TOKEN)")
	cmd.Flags().StringVar(&ledgerURL, "url", "", "원장 서버 주소 (기본: config.yaml의 ledger.url)")
	cmd.Flags().StringVar(&note, "note", "", "지급 메모")
	return cmd
}

func newCreditsServeCmd() *cobra.Command {
	var listen, selfURL, dbPath, adminToken, metricsToken string
	var initialGrant int64
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "중앙 크레딧 원장 서버 실행",
		Example: `  axpace credits serve --url https://ledger.example.com --listen 0.0.0.0:7792
  axpace credits serve --url http://127.0.0.1:7792 --initial-grant 100   # 로컬 개발/테스트용`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				return errors.New("--url이 필요합니다 (이 원장 서버의 공개 주소)")
			}
			if initialGrant < 0 {
				return errors.New("--initial-grant는 0 이상이어야 합니다")
			}
			if err := checkPublicURL(selfURL); err != nil {
				return err
			}
			if adminToken == "" {
				adminToken = strings.TrimSpace(os.Getenv("AXPACE_LEDGER_ADMIN_TOKEN"))
			}
			if metricsToken == "" {
				metricsToken = strings.TrimSpace(os.Getenv("AXPACE_METRICS_TOKEN"))
			}
			if dbPath == "" {
				home, err := config.Home()
				if err != nil {
					return err
				}
				if err := os.MkdirAll(home, 0o700); err != nil {
					return err
				}
				dbPath = filepath.Join(home, "ledger.db")
			}
			ls, err := ledger.Open(dbPath, selfURL)
			if err != nil {
				return err
			}
			defer ls.Close()
			ls.InitialGrant = initialGrant
			ls.AdminToken = adminToken
			ls.MetricsToken = metricsToken
			ls.Log = slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelInfo}))
			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			srv := &http.Server{Handler: ls.Handler(), ReadHeaderTimeout: 10 * time.Second}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			go func() {
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Axpace 중앙 원장 실행 중: %s → %s\n저장: %s (초기 지급: %d 크레딧)\n",
				strings.TrimRight(selfURL, "/"), ln.Addr(), dbPath, initialGrant)
			if initialGrant > 0 {
				fmt.Fprintln(out, "주의: --initial-grant > 0은 새 허브 키마다 무료 크레딧을 부여합니다(개발/테스트용).")
			}
			if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7792", "듣는 주소")
	cmd.Flags().StringVar(&selfURL, "url", "", "이 원장 서버의 공개 주소 (필수)")
	cmd.Flags().StringVar(&dbPath, "db", "", "저장 파일 (기본 ~/.axpace/ledger.db)")
	cmd.Flags().Int64Var(&initialGrant, "initial-grant", 0, "신규 허브 최초 접속 시 초기 지급 크레딧 (기본 0, 개발/테스트용)")
	cmd.Flags().StringVar(&adminToken, "admin-token", "", "POST /v1/grant 허용용 관리자 토큰 (또는 AXPACE_LEDGER_ADMIN_TOKEN)")
	cmd.Flags().StringVar(&metricsToken, "metrics-token", "", "/metrics Prometheus 인증 토큰 (또는 AXPACE_METRICS_TOKEN)")
	return cmd
}
