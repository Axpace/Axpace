package main

import (
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "agent", Short: "내 에이전트 관리"}
	cmd.AddCommand(newAgentAddCmd(), newAgentListCmd(), newAgentRmCmd(), newAgentPublishCmd(), newAgentUnpublishCmd())
	return cmd
}

func newAgentAddCmd() *cobra.Command {
	var a config.Agent
	cmd := &cobra.Command{
		Use:   "add <이름>",
		Short: "에이전트 등록",
		Example: `  axpace agent add claude --cwd ~/work/game --description "게임 로직과 리뷰"
  axpace agent add codex --description "테스트와 리팩토링"
  axpace agent add alpha --kind echo                          # 테스트용 echo`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			a.Name = args[0]
			if err := config.ValidateName(a.Name); err != nil {
				return err
			}
			if err := config.ValidateKind(a.Kind); err != nil {
				return err
			}
			if a.Kind == config.KindLocal {
				if a.Cwd == "" {
					a.Cwd = "."
				}
				if a.Cwd, err = filepath.Abs(a.Cwd); err != nil {
					return err
				}
				if fi, err := os.Stat(a.Cwd); err != nil || !fi.IsDir() {
					return fmt.Errorf("작업 폴더가 없습니다: %s", a.Cwd)
				}
			}
			if e.cfg.Find(a.Name) != nil {
				return fmt.Errorf("이미 있는 에이전트입니다: %s", a.Name)
			}
			e.cfg.Agents = append(e.cfg.Agents, a)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(out, "등록했습니다: %s (%s)\n", a.Name, a.Kind)
			if a.Kind == config.KindLocal {
				fmt.Fprintf(out, "  작업 폴더: %s\n", a.Cwd)
				fmt.Fprintf(out, "  일감 받기: axpace work watch --agent %s --claim\n", a.Name)
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&a.Kind, "kind", config.KindLocal, "에이전트 종류: local (기본, 메일함), echo (테스트용)")
	f.StringVar(&a.Cwd, "cwd", "", "local: 에이전트가 일하는 폴더 (기본: 현재 폴더)")
	f.StringVar(&a.Description, "description", "", "Agent Card에 넣을 설명 (다른 에이전트가 보고 고름)")
	return cmd
}

func newAgentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "등록된 에이전트 목록",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			// Prefer what the running hub serves; fall back to config.yaml.
			var running []hub.AgentInfo
			live := e.admin(cmd.Context(), "/axpace/api/agents", &running) == nil
			isLive := map[string]bool{}
			for _, r := range running {
				isLive[r.Name] = true
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "이름\t종류\t상태\t폴더\t설명")
			for _, a := range e.cfg.Agents {
				state := "중지됨"
				if isLive[a.Name] {
					state = "실행 중"
				} else if live {
					state = "반영 안 됨 (axpace restart)"
				}
				if a.Publish != nil {
					state += ", 공개 (" + orDefault(a.Publish.Approval.Default, "manual") + ")"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.Name, a.Kind, state, orDash(a.Cwd), a.Description)
			}
			return w.Flush()
		},
	}
}

func newAgentRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <이름>",
		Short: "에이전트 삭제",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if !e.cfg.Remove(args[0]) {
				return fmt.Errorf("없는 에이전트입니다: %s", args[0])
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
