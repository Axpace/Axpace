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

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "agent", Short: "내 에이전트 관리"}
	cmd.AddCommand(newAgentAddCmd(), newAgentListCmd(), newAgentRmCmd(), newAgentPublishCmd(), newAgentUnpublishCmd())
	return cmd
}

func newAgentAddCmd() *cobra.Command {
	var (
		a      config.Agent
		preset string
	)
	cmd := &cobra.Command{
		Use:   "add <이름>",
		Short: "에이전트 등록",
		Example: `  axpace agent add claude --preset claude --cwd ~/work/game   # Claude Code
  axpace agent add codex --preset codex --cwd ~/work/game     # Codex
  axpace agent add my-agent --kind local-acp --cmd "opencode acp" --allow read,search
  axpace agent add alpha                                      # 테스트용 echo`,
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
			if preset != "" {
				p, ok := config.Presets[preset]
				if !ok {
					return fmt.Errorf("알 수 없는 프리셋 %q (claude, codex)", preset)
				}
				a.Kind = config.KindLocalACP
				if a.Cmd == "" {
					var found bool
					a.Cmd, found = presetCmd(p, exec.LookPath)
					if !found {
						fmt.Fprintf(out, "주의: %s가 설치되어 있지 않습니다. 설치: %s\n", p.Bin, p.Install)
					}
				}
				if a.Description == "" {
					a.Description = p.Description
				}
			}
			if err := config.ValidateKind(a.Kind); err != nil {
				return err
			}
			if a.Kind == config.KindLocalACP {
				if a.Cmd == "" {
					return fmt.Errorf("local-acp에는 --cmd 또는 --preset이 필요합니다")
				}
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
			if a.Kind == config.KindLocalACP {
				fmt.Fprintf(out, "  명령: %s\n  작업 폴더: %s\n", a.Cmd, a.Cwd)
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&a.Kind, "kind", config.KindEcho, "에이전트 종류: echo, local-acp")
	f.StringVar(&preset, "preset", "", "미리 준비된 로컬 에이전트: claude (Claude Code), codex (Codex)")
	f.StringVar(&a.Cmd, "cmd", "", "local-acp: ACP 어댑터 실행 명령 (예: claude-agent-acp)")
	f.StringVar(&a.Cwd, "cwd", "", "local-acp: 에이전트가 일할 폴더 (기본: 현재 폴더)")
	f.StringSliceVar(&a.Allow, "allow", nil, "local-acp: 묻지 않고 허용할 도구 종류 (read, search, edit, execute, fetch, ...)")
	f.StringSliceVar(&a.Deny, "deny", nil, "local-acp: 묻지 않고 거절할 도구 종류")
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
			fmt.Fprintln(w, "이름\t종류\t상태\t설명")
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
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Name, a.Kind, state, a.Description)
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
