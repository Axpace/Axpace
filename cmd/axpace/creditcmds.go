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
		Short: tr("Manage credit settlement and balance (dual-signed receipts, central ledger)", "크레딧 정산 및 잔액 관리 (양측 서명 영수증 · 중앙 원장)"),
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
		Short: tr("Check this hub's credit balance", "내 허브의 크레딧 잔액 확인"),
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
		fmt.Fprintln(cmd.OutOrStdout(), tr("Ledger: disabled (axpace credits use https://ledger.example.com)", "중앙 원장: 설정되지 않음 (axpace credits use https://ledger.example.com)"))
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
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, tr("Ledger:  %s\nHub:     %s\n", "원장:   %s\n허브:   %s\n"), e.cfg.Ledger.URL, acc.HubID)
	if acc.AccountID != "" && acc.AccountID != acc.HubID {
		fmt.Fprintf(out, tr("Account: %s (shared)\n", "계정:   %s (공유 지갑)\n"), acc.AccountID)
	}
	fmt.Fprintf(out, tr("Balance: %d credits (free: %d, paid: %d)\n", "잔액:   %d 크레딧 (무료: %d, 유료: %d)\n"),
		acc.Balance, acc.FreeBalance, acc.PaidBalance)
	return nil
}

func formatCreditBreakdown(freeAmt, paidAmt int64) string {
	switch {
	case freeAmt > 0 && paidAmt > 0:
		return fmt.Sprintf(tr("free %d + paid %d", "무료 %d + 유료 %d"), freeAmt, paidAmt)
	case paidAmt > 0:
		return fmt.Sprintf(tr("paid %d", "유료 %d"), paidAmt)
	case freeAmt > 0:
		return fmt.Sprintf(tr("free %d", "무료 %d"), freeAmt)
	default:
		return "-"
	}
}

func newCreditsHistoryCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "history",
		Short: tr("Recent credit settlement and payout history", "최근 크레딧 정산·지급 내역"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if e.cfg.Ledger.URL == "" {
				return errors.New(tr("central ledger is not configured (axpace credits use <url>)", "중앙 원장이 설정되지 않았습니다 (axpace credits use <주소>)"))
			}
			priv, err := identity.LoadKey(filepath.Join(e.home, config.KeyFile))
			if err != nil {
				return err
			}
			me := identity.HubIDOf(priv)
			lc := &ledger.Client{URL: e.cfg.Ledger.URL, Key: priv}
			acc, _ := lc.Balance(cmd.Context())
			list, err := lc.History(cmd.Context(), limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(list) == 0 {
				fmt.Fprintln(out, tr("No transactions.", "거래 내역이 없습니다."))
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, tr("TIME\tTYPE\tDELTA\tBREAKDOWN\tPEER\tTASK\tNOTE", "시각\t유형\t변동\t구분\t상대\t작업\t메모"))
			for _, t := range list {
				sign, peer := "-", t.ToHub
				if t.ToHub == me || (acc.AccountID != "" && t.ToHub == acc.AccountID) {
					sign, peer = "+", t.FromHub
				}
				fmt.Fprintf(tw, "%s\t%s\t%s%d\t%s\t%s\t%s\t%s\n",
					t.At.Local().Format("01-02 15:04"), t.Kind, sign, t.Amount,
					formatCreditBreakdown(t.FreeAmount, t.PaidAmount), peer, orDash(t.TaskID), t.Note)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, tr("Max entries to display", "최대 표시 건수"))
	return cmd
}

func newCreditsUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   tr("use <ledger-url>", "use <원장 주소>"),
		Short: tr("Connect to a central credit ledger server", "중앙 크레딧 원장 서버 연결"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			u := strings.TrimRight(strings.TrimSpace(args[0]), "/")
			if err := checkPublicURL(u); err != nil {
				return errors.New(tr("ledger URL must be https://host", "원장 주소는 https://호스트 형태여야 합니다"))
			}
			e.cfg.Ledger = config.Ledger{URL: u}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Central ledger set to %s.\n", "중앙 원장을 %s로 정했습니다.\n"), u)
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func newCreditsOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: tr("Disconnect from the central credit ledger", "중앙 크레딧 원장 연결 해제"),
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
			fmt.Fprintln(cmd.OutOrStdout(), tr("Disconnected from central ledger.", "중앙 원장 연결을 해제했습니다."))
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func newCreditsSettleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "settle [task-id]",
		Short: tr("Submit unsettled dual-signed receipts to the central ledger", "미정산 양측 서명 영수증을 중앙 원장에 정산 요청"),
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
				fmt.Fprintln(out, tr("No unsettled receipts to settle.", "정산할 미정산 영수증이 없습니다."))
				return nil
			}
			for _, r := range resp.Results {
				st := tr("settled", "정산 완료")
				if r.AlreadySettled {
					st = tr("already settled", "이미 정산됨")
				}
				fmt.Fprintf(out, tr("task %s  %d credits  (%s)\n", "task %s  %d 크레딧  (%s)\n"), r.TaskID, r.Amount, st)
			}
			for _, errMsg := range resp.Errors {
				fmt.Fprintf(out, tr("error: %s\n", "오류: %s\n"), errMsg)
			}
			if len(resp.Errors) > 0 {
				return fmt.Errorf(tr("failed to settle %d receipt(s)", "영수증 %d건 정산 실패"), len(resp.Errors))
			}
			return nil
		},
	}
}

func newCreditsGrantCmd() *cobra.Command {
	var adminToken, ledgerURL, note, creditType string
	cmd := &cobra.Command{
		Use:   tr("grant <hub-id> <credits>", "grant <허브 ID> <크레딧>"),
		Short: tr("Grant credits to a hub using the admin token", "관리자 토큰으로 특정 허브에 크레딧 지급"),
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if adminToken == "" {
				adminToken = strings.TrimSpace(os.Getenv("AXPACE_LEDGER_ADMIN_TOKEN"))
			}
			if adminToken == "" {
				return errors.New(tr("--admin-token (or AXPACE_LEDGER_ADMIN_TOKEN) is required", "--admin-token(또는 AXPACE_LEDGER_ADMIN_TOKEN)이 필요합니다"))
			}
			u := ledgerURL
			if u == "" {
				if e, err := loadEnv(); err == nil {
					u = e.cfg.Ledger.URL
				}
			}
			if u == "" {
				return errors.New(tr("specify ledger URL with --url or `axpace credits use`", "--url 또는 `axpace credits use`로 원장 주소를 지정하세요"))
			}
			amt, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil || amt <= 0 {
				return errors.New(tr("credits must be a positive integer", "크레딧은 양의 정수여야 합니다"))
			}
			lc := &ledger.Client{URL: u}
			acc, err := lc.GrantWithType(cmd.Context(), adminToken, args[0], amt, creditType, note)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Granted: %s -> balance %d credits (free: %d, paid: %d)\n", "지급 완료: %s → 잔액 %d 크레딧 (무료: %d, 유료: %d)\n"),
				acc.HubID, acc.Balance, acc.FreeBalance, acc.PaidBalance)
			return nil
		},
	}
	cmd.Flags().StringVar(&adminToken, "admin-token", "", tr("Ledger server admin token (or AXPACE_LEDGER_ADMIN_TOKEN)", "원장 서버 관리자 토큰 (또는 AXPACE_LEDGER_ADMIN_TOKEN)"))
	cmd.Flags().StringVar(&ledgerURL, "url", "", tr("Ledger server URL (default: ledger.url in config.yaml)", "원장 서버 주소 (기본: config.yaml의 ledger.url)"))
	cmd.Flags().StringVar(&creditType, "type", ledger.CreditFree, tr("Credit type: free (default) or paid", "지급 크레딧 종류: free(기본) 또는 paid"))
	cmd.Flags().StringVar(&note, "note", "", tr("Grant note", "지급 메모"))
	return cmd
}

func newCreditsServeCmd() *cobra.Command {
	var listen, selfURL, dbPath, adminToken, metricsToken string
	var initialGrant int64
	cmd := &cobra.Command{
		Use:   "serve",
		Short: tr("Run a central credit ledger server", "중앙 크레딧 원장 서버 실행"),
		Example: `  axpace credits serve --url https://ledger.example.com --listen 0.0.0.0:7792
  axpace credits serve --url http://127.0.0.1:7792 --initial-grant 100   # local dev/test`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfURL == "" {
				return errors.New(tr("--url is required (public URL of this ledger server)", "--url이 필요합니다 (이 원장 서버의 공개 주소)"))
			}
			if initialGrant < 0 {
				return errors.New(tr("--initial-grant must be >= 0", "--initial-grant는 0 이상이어야 합니다"))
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
			go ls.ExpireLoop(ctx)
			go func() {
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Axpace central ledger listening: %s -> %s\nStorage: %s (initial grant: %d credits)\n", "Axpace 중앙 원장 실행 중: %s → %s\n저장: %s (초기 지급: %d 크레딧)\n"),
				strings.TrimRight(selfURL, "/"), ln.Addr(), dbPath, initialGrant)
			if initialGrant > 0 {
				fmt.Fprintln(out, tr("Warning: --initial-grant > 0 gives free credits to every new hub key (dev/test only).", "주의: --initial-grant > 0은 새 허브 키마다 무료 크레딧을 부여합니다(개발/테스트용)."))
			}
			if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:7792", tr("Listen address", "듣는 주소"))
	cmd.Flags().StringVar(&selfURL, "url", "", tr("Public URL of this ledger server (required)", "이 원장 서버의 공개 주소 (필수)"))
	cmd.Flags().StringVar(&dbPath, "db", "", tr("Storage file (default ~/.axpace/ledger.db)", "저장 파일 (기본 ~/.axpace/ledger.db)"))
	cmd.Flags().Int64Var(&initialGrant, "initial-grant", 0, tr("Initial credit grant for new hubs (default 0, dev/test only)", "신규 허브 최초 접속 시 초기 지급 크레딧 (기본 0, 개발/테스트용)"))
	cmd.Flags().StringVar(&adminToken, "admin-token", "", tr("Admin token for POST /v1/grant (or AXPACE_LEDGER_ADMIN_TOKEN)", "POST /v1/grant 허용용 관리자 토큰 (또는 AXPACE_LEDGER_ADMIN_TOKEN)"))
	cmd.Flags().StringVar(&metricsToken, "metrics-token", "", tr("Prometheus /metrics bearer token (or AXPACE_METRICS_TOKEN)", "/metrics Prometheus 인증 토큰 (또는 AXPACE_METRICS_TOKEN)"))
	return cmd
}
