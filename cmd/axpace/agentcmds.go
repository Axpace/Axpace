package main

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "agent", Short: "내 에이전트 관리"}
	cmd.AddCommand(newAgentAddCmd(), newAgentListCmd(), newAgentRmCmd())
	return cmd
}

func newAgentAddCmd() *cobra.Command {
	var a config.Agent
	cmd := &cobra.Command{
		Use:   "add <이름>",
		Short: "에이전트 등록 (지금은 --kind echo만 실행 가능)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			a.Name = args[0]
			if err := config.ValidateName(a.Name); err != nil {
				return err
			}
			if err := config.ValidateKind(a.Kind); err != nil {
				return err
			}
			if e.cfg.Find(a.Name) != nil {
				return fmt.Errorf("이미 있는 에이전트입니다: %s", a.Name)
			}
			e.cfg.Agents = append(e.cfg.Agents, a)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "등록했습니다: %s (%s) → %s\n", a.Name, a.Kind, e.agentURL(a.Name))
			fmt.Fprintln(cmd.OutOrStdout(), "허브가 실행 중이면 다시 시작해야 반영됩니다.")
			return nil
		},
	}
	cmd.Flags().StringVar(&a.Kind, "kind", config.KindEcho, "에이전트 종류: echo (local-acp, remote-a2a, human은 이후 단계)")
	cmd.Flags().StringVar(&a.Description, "description", "", "Agent Card에 넣을 설명")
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
			fmt.Fprintln(w, "이름\t종류\t상태\tURL")
			for _, a := range e.cfg.Agents {
				state := "중지됨"
				if isLive[a.Name] {
					state = "실행 중"
				} else if live {
					state = "재시작 필요"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Name, a.Kind, state, e.agentURL(a.Name))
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
			fmt.Fprintf(cmd.OutOrStdout(), "삭제했습니다: %s (허브 재시작 후 반영)\n", args[0])
			return nil
		},
	}
}
