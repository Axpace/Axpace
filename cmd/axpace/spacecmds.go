package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

func newSpaceCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "space", Short: tr("Manage workspaces (Spaces)", "작업 공간(스페이스) 관리")}
	cmd.AddCommand(
		newSpaceAddCmd(),
		newSpaceListCmd(),
		newSpaceRmCmd(),
		newSpacePublishCmd(),
		newSpaceUnpublishCmd(),
		newSpaceLoginCmd(),
		newSpaceLogoutCmd(),
		newSpaceAuthCmd(),
		newSpaceBridgeCmd(),
	)
	return cmd
}

func newSpaceAddCmd() *cobra.Command {
	var s config.Space
	cmd := &cobra.Command{
		Use:   tr("add <name>", "add <이름>"),
		Short: tr("Register a Space (runs an agent session inside the folder when requests arrive)", "스페이스 등록 (요청이 오면 해당 폴더에서 에이전트 세션 실행)"),
		Example: `  axpace space add review --runner claude --cwd ~/work/game --description "Code review"
  axpace space add tester --runner codex --cwd ~/work/game --description "Testing and refactoring"
  axpace space add builder --runner agy --cwd ~/work/game --description "Antigravity CLI"
  axpace space add gem --runner gemini --cwd ~/work/game --description "Gemini CLI"
  axpace space add custom --runner exec --bin ./my-agent.sh --cwd ~/work/app --description "Custom local script"
  axpace space add worker --runner mailbox --cwd ~/work/app --description "Interactive session pulling work"
  axpace space add duet --runner remote-a2a --url https://duet.example.com --description "Remote personal A2A agent"
  axpace space add cloud --runner remote-bridge --description "Remote agent via MCP bridge"
  axpace space add designer --runner human --description "Human responds from inbox"
  axpace space add alpha --runner echo                                       # echo for testing`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			s.Name = args[0]
			if err := config.ValidateName(s.Name); err != nil {
				return err
			}
			if err := e.cfg.ValidateRunner(s.Runner); err != nil {
				return err
			}
			if s.Runner == config.RunnerExec && strings.TrimSpace(s.Bin) == "" {
				return errors.New(tr("exec runner requires executable path (--bin)", "exec 러너는 실행 파일 경로(--bin)가 필요합니다"))
			}
			switch s.Runner {
			case config.RunnerRemoteA2A:
				s.URL = strings.TrimRight(strings.TrimSpace(s.URL), "/")
				u, err := url.Parse(s.URL)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return fmt.Errorf(tr("remote-a2a runner requires a valid http(s) --url: %q", "remote-a2a 러너에는 올바른 http(s) --url이 필요합니다: %q"), s.URL)
				}
				s.Cwd = ""
			case config.RunnerEcho:
				s.Cwd = ""
			case config.RunnerRemoteBridge, config.RunnerHuman:
				if s.Cwd != "" {
					if s.Cwd, err = filepath.Abs(s.Cwd); err != nil {
						return err
					}
					if fi, err := os.Stat(s.Cwd); err != nil || !fi.IsDir() {
						return fmt.Errorf(tr("Space folder not found: %s", "스페이스 폴더가 없습니다: %s"), s.Cwd)
					}
				}
			default:
				if s.Cwd == "" {
					s.Cwd = "."
				}
				if s.Cwd, err = filepath.Abs(s.Cwd); err != nil {
					return err
				}
				if fi, err := os.Stat(s.Cwd); err != nil || !fi.IsDir() {
					return fmt.Errorf(tr("Space folder not found: %s", "스페이스 폴더가 없습니다: %s"), s.Cwd)
				}
			}
			if e.cfg.Find(s.Name) != nil {
				return fmt.Errorf(tr("Space already exists: %s", "이미 있는 스페이스입니다: %s"), s.Name)
			}
			e.cfg.Spaces = append(e.cfg.Spaces, s)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(out, tr("Added: %s (%s)\n", "등록했습니다: %s (%s)\n"), s.Name, s.Runner)
			if s.Cwd != "" {
				fmt.Fprintf(out, tr("  Space folder: %s\n", "  스페이스 폴더: %s\n"), s.Cwd)
			}
			if s.URL != "" {
				fmt.Fprintf(out, tr("  Remote URL:   %s\n", "  원격 주소: %s\n"), s.URL)
			}
			if e.cfg.IsCLIRunner(s.Runner) {
				bin := strings.TrimSpace(s.Bin)
				if bin == "" {
					if drv, derr := executor.ResolveDriver(s.Runner, e.cfg.CustomRunners); derr == nil {
						bin = drv.Info().DefaultBin
					}
				}
				if bin != "" {
					if _, err := exec.LookPath(bin); err != nil {
						fmt.Fprintf(out, tr("  Warning: executable %q not found on PATH (install it or pass --bin)\n", "  주의: %q 실행 파일을 PATH에서 찾지 못했습니다 (실행 전 설치하거나 --bin을 지정하세요)\n"), bin)
					}
				}
				fmt.Fprintf(out, tr("  Send work: axpace send %s \"...\"\n", "  요청 보내기: axpace send %s \"...\"\n"), s.Name)
			} else {
				switch s.Runner {
				case config.RunnerMailbox:
					fmt.Fprintf(out, tr("  Claim work: axpace work watch --space %s --claim\n", "  일감 받기: axpace work watch --space %s --claim\n"), s.Name)
				case config.RunnerRemoteA2A:
					if card, err := catalog.FetchCard(cmd.Context(), &http.Client{Timeout: 5 * time.Second}, s.URL); err == nil {
						if schemes := auth.InspectCard(card); len(schemes) > 0 {
							fmt.Fprintf(out, tr("  Auth required: axpace space login %s  (scheme: %s)\n", "  인증 필요: axpace space login %s  (스킴: %s)\n"), s.Name, schemes[0].Details)
						}
					} else {
						fmt.Fprintf(out, tr("  Note: could not fetch Agent Card yet (%v)\n", "  참고: 아직 Agent Card를 확인하지 못했습니다 (%v)\n"), err)
					}
					fmt.Fprintf(out, tr("  Login: axpace space login %s   Send: axpace send %s \"...\"\n", "  로그인: axpace space login %s   보내기: axpace send %s \"...\"\n"), s.Name, s.Name)
				case config.RunnerRemoteBridge:
					st := auth.DefaultStore(e.home)
					if tok, err := auth.NewSecret(); err == nil {
						_ = st.Set(s.Name, auth.Credential{Scheme: auth.BridgeScheme, Type: "bridge", Secret: tok})
						fmt.Fprintf(out, tr("  Bridge token generated (%s). Inspect connector: axpace space bridge %s\n", "  브리지 토큰 생성됨 (%s). 커넥터 정보 확인: axpace space bridge %s\n"), st.Backend(), s.Name)
					}
				case config.RunnerHuman:
					fmt.Fprintln(out, tr("  Check requests: axpace inbox   Respond: axpace respond <task-id> --edit", "  요청 확인: axpace inbox   응답하기: axpace respond <task-id> --edit"))
				}
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&s.Runner, "runner", config.RunnerClaude, tr("Agent runner: claude (default), codex, agy, gemini, opencode, cursor, goose, aider, exec, custom YAML, mailbox, remote-a2a, remote-bridge, human, echo (see `axpace runner list`)", "에이전트 러너: claude (기본), codex, agy, gemini, opencode, cursor, goose, aider, exec, 커스텀 YAML, mailbox, remote-a2a, remote-bridge, human, echo (`axpace runner list` 참고)"))
	f.StringVar(&s.Cwd, "cwd", "", tr("Space working directory (default for local CLI/mailbox: current directory)", "스페이스 작업 폴더 (로컬 CLI/mailbox 기본: 현재 폴더)"))
	f.StringVar(&s.URL, "url", "", tr("Remote A2A endpoint/card URL for remote-a2a Space", "remote-a2a 스페이스의 원격 A2A 엔드포인트/카드 URL"))
	f.StringVar(&s.Model, "model", "", tr("Model name to pass to runner (optional)", "러너에 넘길 모델 이름 (선택)"))
	f.StringVar(&s.Bin, "bin", "", tr("Runner executable path (required for exec; see `axpace runner list` for defaults)", "러너 실행 파일 경로 (exec 러너는 필수, 그 외 기본값은 `axpace runner list` 참고)"))
	f.StringArrayVar(&s.Args, "arg", nil, tr("Extra args passed to runner (repeatable; supports {{prompt}}/{{cwd}} for exec/custom)", "러너에 추가로 넘길 인자 (여러 번 지정 가능, exec/커스텀 러너에서 {{prompt}}/{{cwd}} 템플릿 지원)"))
	f.StringVar(&s.Description, "description", "", tr("Description of what this Space does (used by agents when discovering)", "스페이스 용도 설명 (다른 에이전트가 보고 고름)"))
	return cmd
}

func newSpaceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   tr("List registered Spaces", "등록된 스페이스 목록"),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			// Prefer what the running hub serves; fall back to config.yaml.
			var running []hub.SpaceInfo
			live := e.admin(cmd.Context(), "/axpace/api/spaces", &running) == nil
			isLive := map[string]bool{}
			for _, r := range running {
				isLive[r.Name] = true
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, tr("NAME\tRUNNER\tSTATUS\tFOLDER/URL\tDESCRIPTION", "이름\t러너\t상태\t폴더/주소\t설명"))
			for _, s := range e.cfg.Spaces {
				state := tr("stopped", "중지됨")
				if isLive[s.Name] {
					state = tr("running", "실행 중")
				} else if live {
					state = tr("not loaded (axpace restart)", "반영 안 됨 (axpace restart)")
				}
				if s.Publish != nil {
					pub := orDefault(s.Publish.Approval.Default, "manual")
					if mode := s.Publish.Isolation.EffectiveMode(); mode != config.IsolationProcess {
						pub += ", " + mode
					}
					state += trf(", published (%s)", ", 공개 (%s)", pub)
				}
				runner := s.Runner
				if s.Model != "" {
					runner += " (" + s.Model + ")"
				}
				loc := s.Cwd
				if loc == "" && s.URL != "" {
					loc = s.URL
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.Name, runner, state, orDash(loc), s.Description)
			}
			return w.Flush()
		},
	}
}

func newSpaceRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   tr("rm <name>", "rm <이름>"),
		Short: tr("Remove a Space", "스페이스 삭제"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if !e.cfg.Remove(args[0]) {
				return fmt.Errorf(tr("Space not found: %s", "없는 스페이스입니다: %s"), args[0])
			}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Removed: %s\n", "삭제했습니다: %s\n"), args[0])
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
