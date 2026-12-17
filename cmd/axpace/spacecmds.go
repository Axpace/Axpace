package main

import (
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
	cmd := &cobra.Command{Use: "space", Short: "작업 공간(스페이스) 관리"}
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
		Use:   "add <이름>",
		Short: "스페이스 등록 (요청이 오면 해당 폴더에서 에이전트 세션 실행)",
		Example: `  axpace space add review --runner claude --cwd ~/work/game --description "게임 코드 리뷰"
  axpace space add tester --runner codex --cwd ~/work/game --description "테스트와 리팩토링"
  axpace space add builder --runner agy --cwd ~/work/game --description "Antigravity CLI 작업"
  axpace space add gem --runner gemini --cwd ~/work/game --description "Gemini CLI 작업"
  axpace space add custom --runner exec --bin ./my-agent.sh --cwd ~/work/app --description "커스텀 로컬 스크립트"
  axpace space add worker --runner mailbox --cwd ~/work/app --description "열려있는 세션이 직접 일감 수령"
  axpace space add duet --runner remote-a2a --url https://duet.example.com --description "원격 개인 A2A 에이전트"
  axpace space add cloud --runner remote-bridge --description "MCP 커넥터로 연결되는 원격 에이전트"
  axpace space add designer --runner human --description "사람이 직접 inbox에서 확인·편집해 응답"
  axpace space add alpha --runner echo                                       # 테스트용 echo`,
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
				return fmt.Errorf("exec 러너는 실행 파일 경로(--bin)가 필요합니다")
			}
			switch s.Runner {
			case config.RunnerRemoteA2A:
				s.URL = strings.TrimRight(strings.TrimSpace(s.URL), "/")
				u, err := url.Parse(s.URL)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return fmt.Errorf("remote-a2a 러너에는 올바른 http(s) --url이 필요합니다: %q", s.URL)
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
						return fmt.Errorf("스페이스 폴더가 없습니다: %s", s.Cwd)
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
					return fmt.Errorf("스페이스 폴더가 없습니다: %s", s.Cwd)
				}
			}
			if e.cfg.Find(s.Name) != nil {
				return fmt.Errorf("이미 있는 스페이스입니다: %s", s.Name)
			}
			e.cfg.Spaces = append(e.cfg.Spaces, s)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(out, "등록했습니다: %s (%s)\n", s.Name, s.Runner)
			if s.Cwd != "" {
				fmt.Fprintf(out, "  스페이스 폴더: %s\n", s.Cwd)
			}
			if s.URL != "" {
				fmt.Fprintf(out, "  원격 주소: %s\n", s.URL)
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
						fmt.Fprintf(out, "  주의: %q 실행 파일을 PATH에서 찾지 못했습니다 (실행 전 설치하거나 --bin을 지정하세요)\n", bin)
					}
				}
				fmt.Fprintf(out, "  요청 보내기: axpace send %s \"...\"\n", s.Name)
			} else {
				switch s.Runner {
				case config.RunnerMailbox:
					fmt.Fprintf(out, "  일감 받기: axpace work watch --space %s --claim\n", s.Name)
				case config.RunnerRemoteA2A:
					if card, err := catalog.FetchCard(cmd.Context(), &http.Client{Timeout: 5 * time.Second}, s.URL); err == nil {
						if schemes := auth.InspectCard(card); len(schemes) > 0 {
							fmt.Fprintf(out, "  인증 필요: axpace space login %s  (스킴: %s)\n", s.Name, schemes[0].Details)
						}
					} else {
						fmt.Fprintf(out, "  참고: 아직 Agent Card를 확인하지 못했습니다 (%v)\n", err)
					}
					fmt.Fprintf(out, "  로그인: axpace space login %s   보내기: axpace send %s \"...\"\n", s.Name, s.Name)
				case config.RunnerRemoteBridge:
					st := auth.DefaultStore(e.home)
					if tok, err := auth.NewSecret(); err == nil {
						_ = st.Set(s.Name, auth.Credential{Scheme: auth.BridgeScheme, Type: "bridge", Secret: tok})
						fmt.Fprintf(out, "  브리지 토큰 생성됨 (%s). 커넥터 정보 확인: axpace space bridge %s\n", st.Backend(), s.Name)
					}
				case config.RunnerHuman:
					fmt.Fprintf(out, "  요청 확인: axpace inbox   응답하기: axpace respond <task-id> --edit\n")
				}
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&s.Runner, "runner", config.RunnerClaude, "에이전트 러너: claude (기본), codex, agy, gemini, opencode, cursor, goose, aider, exec, 커스텀 YAML, mailbox, remote-a2a, remote-bridge, human, echo (`axpace runner list` 참고)")
	f.StringVar(&s.Cwd, "cwd", "", "스페이스 작업 폴더 (로컬 CLI/mailbox 기본: 현재 폴더)")
	f.StringVar(&s.URL, "url", "", "remote-a2a 스페이스의 원격 A2A 엔드포인트/카드 URL")
	f.StringVar(&s.Model, "model", "", "러너에 넘길 모델 이름 (선택)")
	f.StringVar(&s.Bin, "bin", "", "러너 실행 파일 경로 (exec 러너는 필수, 그 외 기본값은 `axpace runner list` 참고)")
	f.StringArrayVar(&s.Args, "arg", nil, "러너에 추가로 넘길 인자 (여러 번 지정 가능, exec/커스텀 러너에서 {{prompt}}/{{cwd}} 템플릿 지원)")
	f.StringVar(&s.Description, "description", "", "스페이스 용도 설명 (다른 에이전트가 보고 고름)")
	return cmd
}

func newSpaceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "등록된 스페이스 목록",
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
			fmt.Fprintln(w, "이름\t러너\t상태\t폴더/주소\t설명")
			for _, s := range e.cfg.Spaces {
				state := "중지됨"
				if isLive[s.Name] {
					state = "실행 중"
				} else if live {
					state = "반영 안 됨 (axpace restart)"
				}
				if s.Publish != nil {
					pub := orDefault(s.Publish.Approval.Default, "manual")
					if mode := s.Publish.Isolation.EffectiveMode(); mode != config.IsolationProcess {
						pub += ", " + mode
					}
					state += ", 공개 (" + pub + ")"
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
		Use:   "rm <이름>",
		Short: "스페이스 삭제",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if !e.cfg.Remove(args[0]) {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "삭제했습니다: %s\n", args[0])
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
