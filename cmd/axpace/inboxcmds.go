package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/mcpserver"
)

func newInboxCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inbox",
		Short: "내 답을 기다리는 작업 (에이전트의 질문, 권한 요청)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var tasks []hub.TaskInfo
			if err := e.admin(cmd.Context(), "/axpace/api/tasks?state="+string(a2a.TaskStateInputRequired), &tasks); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(tasks) == 0 {
				fmt.Fprintln(out, "기다리는 작업이 없습니다.")
				return nil
			}
			for i, ti := range tasks {
				if i > 0 {
					fmt.Fprintln(out)
				}
				t := ti.Task
				fmt.Fprintf(out, "task %s  %s  (보낸 쪽 %s, %s)\n", t.ID, ti.Agent, sender(t), when(t))
				if len(t.History) > 0 {
					fmt.Fprintf(out, "  요청: %s\n", oneLine(executor.TextOf(t.History[0]), 100))
				}
				fmt.Fprintf(out, "  질문: %s\n", indent(executor.TextOf(t.Status.Message), "        "))
			}
			fmt.Fprintln(out, "\n답하기: axpace reply <task-id> <답>   (권한 요청은 once, always, reject 중 하나)")
			return nil
		},
	}
}

func newReplyCmd() *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "reply <task-id> <답>",
		Short: "질문이나 권한 요청을 기다리는 작업에 답하기",
		Example: `  axpace reply 0193... once      # 이번만 허용
  axpace reply 0193... reject    # 거절
  axpace reply 0193... "테스트는 go test ./...로 돌려"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var ti hub.TaskInfo
			if err := e.admin(cmd.Context(), "/axpace/api/tasks/"+args[0], &ti); err != nil {
				return err
			}
			if ti.Task.Status.State != a2a.TaskStateInputRequired {
				return fmt.Errorf("이 작업은 답을 기다리지 않습니다 (상태: %s)", state(ti.Task.Status.State))
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			client, err := hub.NewClient(ctx, e.socket, ti.Agent, hub.Identity{})
			if err != nil {
				return err
			}
			defer client.Destroy()
			msg := a2a.NewMessageForTask(a2a.MessageRoleUser, ti.Task, a2a.NewTextPart(args[1]))
			res, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg})
			if err != nil {
				return hubDown(err)
			}
			out := cmd.OutOrStdout()
			if t, ok := res.(*a2a.Task); ok {
				fmt.Fprintf(out, "task %s  %s\n", t.ID, state(t.Status.State))
				if t.Status.State == a2a.TaskStateInputRequired {
					printQuestion(out, t)
					return nil
				}
			}
			if text := executor.ResultText(res); text != "" {
				fmt.Fprintln(out, text)
			}
			return nil
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "응답 대기 시간")
	return cmd
}

func newMCPCmd() *cobra.Command {
	var as string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Axpace MCP 서버 (stdio): 내 Claude 앱에서 에이전트에게 일 맡기기",
		Long: "에이전트에게 일을 맡기는 MCP 도구(list_agents, send_message, get_task, reply, cancel_task)를 stdio로 제공합니다.\n\n" +
			"--as 없이 실행하면 '나'로서 호출합니다. Claude Desktop이나 Claude Code에 연결 도구로 추가하세요:\n" +
			"  claude mcp add axpace -- axpace mcp\n" +
			"  Claude Desktop: claude_desktop_config.json의 mcpServers에 {\"axpace\": {\"command\": \"axpace\", \"args\": [\"mcp\"]}}\n\n" +
			"--as <에이전트>는 허브가 로컬 에이전트 세션에 자동으로 붙일 때 씁니다.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if as == "" {
				as = os.Getenv(executor.EnvAgent)
			}
			socket := os.Getenv(executor.EnvSocket)
			if socket == "" {
				e, err := loadEnv()
				if err != nil {
					return err
				}
				socket = e.socket
				// The user's own app starts us whenever it opens; bring the hub up so the tools work.
				if err := e.ensureHub(cmd.Context(), cmd.ErrOrStderr()); err != nil {
					return err
				}
			}
			return mcpserver.Run(cmd.Context(), &mcpserver.Server{
				Socket:  socket,
				Agent:   as,
				Context: os.Getenv(executor.EnvContext),
			})
		},
	}
	cmd.Flags().StringVar(&as, "as", "", "이 이름의 에이전트로서 호출 (기본: $AXPACE_AGENT, 없으면 '나')")
	return cmd
}

// printQuestion shows what an input-required task asks and how to answer.
func printQuestion(w io.Writer, t *a2a.Task) {
	fmt.Fprintf(w, "질문: %s\n", indent(executor.TextOf(t.Status.Message), "      "))
	fmt.Fprintf(w, "답하기: axpace reply %s <답>\n", t.ID)
}

func indent(s, pad string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n"+pad)
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// presetCmd picks the adapter command of a preset: the installed binary, or npx.
func presetCmd(p config.Preset, lookPath func(string) (string, error)) (string, bool) {
	if _, err := lookPath(p.Bin); err == nil {
		return p.Cmd, true
	}
	if _, err := lookPath("npx"); err == nil {
		return p.NpxCmd, true
	}
	return p.Cmd, false
}

// listTasks prints tasks as a table.
func listTasks(w io.Writer, tasks []hub.TaskInfo) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\t에이전트\t상태\t보낸 쪽\t시각")
	for _, ti := range tasks {
		t := ti.Task
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.ID, ti.Agent, state(t.Status.State), sender(t), when(t))
	}
	return tw.Flush()
}
