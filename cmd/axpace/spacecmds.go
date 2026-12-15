package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

func newSpaceCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "space", Short: "작업 공간(스페이스) 관리"}
	cmd.AddCommand(newSpaceAddCmd(), newSpaceListCmd(), newSpaceRmCmd(), newSpacePublishCmd(), newSpaceUnpublishCmd())
	return cmd
}

func newSpaceAddCmd() *cobra.Command {
	var s config.Space
	cmd := &cobra.Command{
		Use:   "add <이름>",
		Short: "스페이스 등록 (요청이 오면 해당 폴더에서 에이전트 세션 실행)",
		Example: `  axpace space add review --runner claude --cwd ~/work/game --description "게임 코드 리뷰"
  axpace space add tester --runner codex --cwd ~/work/game --description "테스트와 리팩토링"
  axpace space add worker --runner mailbox --cwd ~/work/app --description "열려있는 세션이 직접 일감 수령"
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
			if err := config.ValidateRunner(s.Runner); err != nil {
				return err
			}
			if s.Runner != config.RunnerEcho {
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
			if s.Runner == config.RunnerClaude || s.Runner == config.RunnerCodex {
				bin := s.Bin
				if bin == "" {
					bin = s.Runner
				}
				if _, err := exec.LookPath(bin); err != nil {
					fmt.Fprintf(out, "  주의: %q 실행 파일을 PATH에서 찾지 못했습니다 (실행 전 설치하거나 --bin을 지정하세요)\n", bin)
				}
				fmt.Fprintf(out, "  요청 보내기: axpace send %s \"...\"\n", s.Name)
			} else if s.Runner == config.RunnerMailbox {
				fmt.Fprintf(out, "  일감 받기: axpace work watch --space %s --claim\n", s.Name)
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&s.Runner, "runner", config.RunnerClaude, "에이전트 러너: claude (기본), codex, mailbox (수동 수령), echo (테스트용)")
	f.StringVar(&s.Cwd, "cwd", "", "스페이스 작업 폴더 (기본: 현재 폴더)")
	f.StringVar(&s.Model, "model", "", "러너에 넘길 모델 이름 (선택)")
	f.StringVar(&s.Bin, "bin", "", "러너 실행 파일 경로 (기본: PATH의 claude/codex)")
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
			fmt.Fprintln(w, "이름\t러너\t상태\t폴더\t설명")
			for _, s := range e.cfg.Spaces {
				state := "중지됨"
				if isLive[s.Name] {
					state = "실행 중"
				} else if live {
					state = "반영 안 됨 (axpace restart)"
				}
				if s.Publish != nil {
					state += ", 공개 (" + orDefault(s.Publish.Approval.Default, "manual") + ")"
				}
				runner := s.Runner
				if s.Model != "" {
					runner += " (" + s.Model + ")"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.Name, runner, state, orDash(s.Cwd), s.Description)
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
