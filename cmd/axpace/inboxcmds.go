package main

import (
	"context"
	"errors"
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
	"github.com/axpace/axpace/internal/store"
)

func newInboxCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inbox",
		Short: tr("Items waiting for you: incoming approvals, send confirmations, agent questions, mailbox/human work", "내 결정을 기다리는 것: 받은 요청 승인, 보낼 요청 확인, 에이전트의 질문"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var approvals []hub.PendingRequest
			if err := e.admin(ctx, "/axpace/api/approvals", &approvals); err != nil {
				return err
			}
			var proposals []*store.Proposal
			if err := e.admin(ctx, "/axpace/api/proposals?status="+store.ProposalPending, &proposals); err != nil {
				return err
			}
			var tasks []hub.TaskInfo
			if err := e.admin(ctx, "/axpace/api/tasks?state="+string(a2a.TaskStateInputRequired), &tasks); err != nil {
				return err
			}
			var pendingWork []executor.WorkItem
			if err := e.admin(ctx, "/axpace/api/work?status="+executor.WorkPending, &pendingWork); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(approvals)+len(proposals)+len(tasks)+len(pendingWork) == 0 {
				fmt.Fprintln(out, tr("Nothing waiting.", "기다리는 것이 없습니다."))
				return nil
			}
			if len(approvals) > 0 {
				fmt.Fprintf(out, tr("■ Incoming requests (%d awaiting approval)\n", "■ 받은 요청 (승인 대기 %d건)\n"), len(approvals))
				for _, a := range approvals {
					fmt.Fprintf(out, "task %s  %s ← %s  (%s)\n", a.TaskID, a.Agent, a.Sender, a.CreatedAt.Local().Format("01-02 15:04"))
					fmt.Fprintf(out, tr("  Request: %s\n", "  요청: %s\n"), indent(oneLine(a.Text, 300), "           "))
					if len(a.Files) > 0 {
						fmt.Fprintf(out, tr("  Files:   %s\n", "  첨부: %s\n"), strings.Join(a.Files, ", "))
					}
				}
				fmt.Fprintln(out, tr("  Approve: axpace approve <task-id>   Reject: axpace reject <task-id> \"reason\"", "  승인: axpace approve <task-id>   거절: axpace reject <task-id> \"사유\""))
				fmt.Fprintln(out)
			}
			if len(proposals) > 0 {
				fmt.Fprintf(out, tr("■ Outbound peer requests (%d awaiting confirmation)\n", "■ 다른 사람에게 보낼 요청 (확인 대기 %d건)\n"), len(proposals))
				for _, p := range proposals {
					printProposal(out, e, ctx, p)
				}
				fmt.Fprintln(out, tr("  Send: axpace choose <id> <number|peer/space>   Cancel: axpace choose <id> --cancel", "  보내기: axpace choose <확인 ID> <번호|peer/space>   그만두기: axpace choose <확인 ID> --cancel"))
				fmt.Fprintln(out)
			}
			if len(tasks) > 0 {
				fmt.Fprintf(out, tr("■ Agent questions (%d)\n", "■ 에이전트의 질문 (%d건)\n"), len(tasks))
				for i, ti := range tasks {
					if i > 0 {
						fmt.Fprintln(out)
					}
					t := ti.Task
					fmt.Fprintf(out, tr("task %s  %s  (from %s, %s)\n", "task %s  %s  (보낸 쪽 %s, %s)\n"), t.ID, ti.Space, sender(t), when(t))
					if len(t.History) > 0 {
						fmt.Fprintf(out, tr("  Request:  %s\n", "  요청: %s\n"), oneLine(executor.TextOf(t.History[0]), 100))
					}
					fmt.Fprintf(out, tr("  Question: %s\n", "  질문: %s\n"), indent(executor.TextOf(t.Status.Message), "            "))
				}
				fmt.Fprintln(out, tr("  Reply: axpace reply <task-id> <answer>", "  답하기: axpace reply <task-id> <답>"))
				if len(pendingWork) > 0 {
					fmt.Fprintln(out)
				}
			}
			var humanWork, otherWork []executor.WorkItem
			for _, item := range pendingWork {
				if item.Runner == config.RunnerHuman {
					humanWork = append(humanWork, item)
				} else {
					otherWork = append(otherWork, item)
				}
			}
			if len(humanWork) > 0 {
				fmt.Fprintf(out, tr("■ Direct human requests (human Space: %d)\n", "■ 직접 응답할 요청 (human 스페이스 %d건)\n"), len(humanWork))
				for _, item := range humanWork {
					tag := ""
					if item.FollowUp {
						tag = tr(" [answer arrived]", " [답변 도착]")
					}
					if item.Remote {
						tag += tr(" [external request]", " [외부 요청]")
					}
					fmt.Fprintf(out, "task %s  %s ← %s  (%s)%s\n", item.TaskID, item.Space, orDash(item.From), item.CreatedAt.Local().Format("01-02 15:04"), tag)
					fmt.Fprintf(out, tr("  Request: %s\n", "  요청: %s\n"), indent(oneLine(item.Text, 300), "           "))
					if len(item.Files) > 0 {
						fmt.Fprintf(out, tr("  Files:   %s\n", "  첨부: %s\n"), strings.Join(item.Files, ", "))
					}
					if item.OutDir != "" {
						fmt.Fprintf(out, tr("  OutDir:  %s\n", "  결과 폴더: %s\n"), item.OutDir)
					}
				}
				fmt.Fprintln(out, tr("  Respond: axpace respond <task-id> \"<reply>\"   Editor: axpace respond <task-id> --edit   Ask: axpace respond <task-id> --ask \"<question>\"", "  응답하기: axpace respond <task-id> \"<응답>\"   편집기: axpace respond <task-id> --edit   질문: axpace respond <task-id> --ask \"<질문>\""))
				if len(otherWork) > 0 {
					fmt.Fprintln(out)
				}
			}
			if len(otherWork) > 0 {
				fmt.Fprintf(out, tr("■ Pending mailbox work (%d)\n", "■ 메일함 일감 대기 (%d건)\n"), len(otherWork))
				for _, item := range otherWork {
					runner := ""
					if item.Runner == config.RunnerRemoteBridge {
						runner = " [remote-bridge]"
					}
					fmt.Fprintf(out, "task %s  %s ← %s  (%s)%s\n", item.TaskID, item.Space, orDash(item.From), item.CreatedAt.Local().Format("01-02 15:04"), runner)
					fmt.Fprintf(out, tr("  Request: %s\n", "  요청: %s\n"), oneLine(item.Text, 120))
				}
				fmt.Fprintln(out, tr("  Handle: axpace work watch --space <name> --claim   or   axpace work list", "  처리하기: axpace work watch --space <이름> --claim   또는   axpace work list"))
			}
			return nil
		},
	}
}

func newReplyCmd() *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   tr("reply <task-id> <answer>", "reply <task-id> <답>"),
		Short: tr("Answer a task waiting for input", "질문을 기다리는 작업에 답하기"),
		Example: `  axpace reply 0193... "Run tests with go test ./..."
  axpace reply 0193... "Target the main branch"`,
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
				return fmt.Errorf(tr("task is not waiting for input (state: %s)", "이 작업은 답을 기다리지 않습니다 (상태: %s)"), state(ti.Task.Status.State))
			}
			if hub.IsPeerRef(ti.Space) {
				// The answer goes to another person: confirm like the request itself.
				return sendToPeer(cmd, e, hub.ProposeRequest{ReplyTo: args[0], Text: args[1]}, false, timeout)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			client, err := hub.NewClient(ctx, e.socket, ti.Space, hub.Identity{})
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
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, tr("Response wait timeout", "응답 대기 시간"))
	return cmd
}

func newMCPCmd() *cobra.Command {
	var as string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: tr("Axpace MCP server for agents (stdio)", "에이전트용 Axpace MCP 서버 (stdio)"),
		Long: tr(
			"Serves MCP tools over stdio so agents inside a Space can call other Spaces (list_spaces, find_spaces, propose_recipients, send_message, get_task, reply, cancel_task)\nor handle mailbox work (list_work, watch_work, claim_work, complete_work, ask_question, fail_work).\nInjected automatically for claude Spaces, and usable from any interactive session.",
			"스페이스 안에서 실행되는 에이전트가 다른 스페이스를 부르거나(list_spaces, find_spaces, propose_recipients, send_message, get_task, reply, cancel_task)\nmailbox 스페이스의 일감을 받아 처리할 때(list_work, watch_work, claim_work, complete_work, ask_question, fail_work) 쓰는\nMCP 도구를 stdio로 제공합니다. claude 러너에는 자동 주입되며, 수동 세션에서도 MCP 서버로 등록해 쓸 수 있습니다.",
		),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if as == "" {
				as = os.Getenv(executor.EnvSpace)
			}
			if as == "" {
				as = os.Getenv(executor.EnvAgent)
			}
			if as == "" {
				return errors.New(tr("--as <space> is required", "--as <스페이스>가 필요합니다"))
			}
			socket := os.Getenv(executor.EnvSocket)
			if socket == "" {
				e, err := loadEnv()
				if err != nil {
					return err
				}
				socket = e.socket
			}
			return mcpserver.Run(cmd.Context(), &mcpserver.Server{
				Socket:  socket,
				Space:   as,
				Context: os.Getenv(executor.EnvContext),
			})
		},
	}
	cmd.Flags().StringVar(&as, "as", "", tr("Act as this Space name (default: $AXPACE_SPACE)", "이 이름의 스페이스로서 호출 (기본: $AXPACE_SPACE)"))
	return cmd
}

// printQuestion shows what an input-required task asks and how to answer.
func printQuestion(w io.Writer, t *a2a.Task) {
	fmt.Fprintf(w, tr("Question: %s\n", "질문: %s\n"), indent(executor.TextOf(t.Status.Message), "          "))
	fmt.Fprintf(w, tr("Reply:    axpace reply %s <answer>\n", "답하기: axpace reply %s <답>\n"), t.ID)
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

// listTasks prints tasks as a table.
func listTasks(w io.Writer, tasks []hub.TaskInfo) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, tr("TASK\tSPACE\tSTATE\tFROM\tTIME", "TASK\t스페이스\t상태\t보낸 쪽\t시각"))
	for _, ti := range tasks {
		t := ti.Task
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.ID, ti.Space, state(t.Status.State), sender(t), when(t))
	}
	return tw.Flush()
}
