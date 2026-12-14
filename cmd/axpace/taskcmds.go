package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

func newSendCmd() *cobra.Command {
	var (
		contextID string
		as        string
		async     bool
		asJSON    bool
		timeout   time.Duration
		files     []string
	)
	cmd := &cobra.Command{
		Use:   "send <에이전트> <메시지>",
		Short: "에이전트에게 메시지 보내기 (다른 사람의 에이전트 peer/agent는 보내기 전에 확인)",
		Example: `  axpace send claude "README를 읽고 요약해줘"
  axpace send codex "테스트를 돌려줘" --as claude              # claude 에이전트 이름으로 전달
  axpace send kim/artist "주인공 컨셉 아트 3종" --file ref.png   # 다른 사람의 에이전트: 확인 후 전송
  axpace send alpha "@beta 안녕"   # echo 에이전트 alpha가 beta에게 전달`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if as == "" {
				as = os.Getenv(executor.EnvAgent)
			}
			if hub.IsPeerRef(args[0]) {
				return sendToPeer(cmd, e, hub.ProposeRequest{
					From: as, FromContext: os.Getenv(executor.EnvContext),
					Candidates: []store.Candidate{{Agent: args[0]}}, Text: args[1], Files: files, ContextID: contextID,
				}, async, timeout)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			client, err := hub.NewClient(ctx, e.socket, args[0], hub.Identity{Agent: as, Context: os.Getenv(executor.EnvContext)})
			if err != nil {
				return err
			}
			defer client.Destroy()

			msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(args[1]))
			msg.ContextID = contextID
			var total int64
			for _, f := range files {
				abs, err := filepath.Abs(f)
				if err != nil {
					return err
				}
				fi, err := os.Stat(abs)
				if err != nil || !fi.Mode().IsRegular() {
					return fmt.Errorf("파일을 읽을 수 없습니다: %s", f)
				}
				total += fi.Size()
				if total > hub.MaxAttachBytes {
					return fmt.Errorf("첨부 파일이 너무 큽니다 (%d MB까지)", hub.MaxAttachBytes>>20)
				}
				b, err := os.ReadFile(abs)
				if err != nil {
					return err
				}
				part := a2a.NewRawPart(b)
				part.Filename = filepath.Base(abs)
				part.MediaType = mime.TypeByExtension(filepath.Ext(abs))
				if part.MediaType == "" {
					part.MediaType = "application/octet-stream"
				}
				msg.Parts = append(msg.Parts, part)
			}
			req := &a2a.SendMessageRequest{Message: msg}
			if async {
				req.Config = &a2a.SendMessageConfig{ReturnImmediately: true}
			}
			res, err := client.SendMessage(ctx, req)
			if err != nil {
				return hubDown(err)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return printJSON(out, res)
			}
			if t, ok := res.(*a2a.Task); ok {
				fmt.Fprintf(out, "task %s  %s  (context %s)\n", t.ID, state(t.Status.State), t.ContextID)
				if t.Status.State == a2a.TaskStateInputRequired {
					printQuestion(out, t)
					return nil
				}
				if !t.Status.State.Terminal() {
					return nil
				}
				printResult(out, t)
				return nil
			}
			if text := executor.ResultText(res); text != "" {
				fmt.Fprintln(out, text)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&contextID, "context", "", "이어갈 대화(context) ID")
	cmd.Flags().StringVar(&as, "as", "", "이 이름의 에이전트로서 보내기 (기본: $AXPACE_AGENT, 비우면 사용자)")
	cmd.Flags().BoolVar(&async, "async", false, "결과를 기다리지 않고 task ID만 받기")
	cmd.Flags().BoolVar(&asJSON, "json", false, "A2A 응답을 JSON으로 출력")
	cmd.Flags().DurationVar(&timeout, "timeout", 5*time.Minute, "응답 대기 시간")
	cmd.Flags().StringArrayVar(&files, "file", nil, "첨부 파일 (합계 20MB)")
	return cmd
}

func newTaskCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "task", Short: "허브의 작업(Task) 조회"}
	cmd.AddCommand(newTaskListCmd(), newTaskGetCmd(), newTaskCancelCmd())
	return cmd
}

func newTaskListCmd() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "최근 작업 목록",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			path := "/axpace/api/tasks"
			if agent != "" {
				path += "?agent=" + agent
			}
			var tasks []hub.TaskInfo
			if err := e.admin(cmd.Context(), path, &tasks); err != nil {
				return err
			}
			return listTasks(cmd.OutOrStdout(), tasks)
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", "이 에이전트의 작업만")
	return cmd
}

func newTaskGetCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "get <task-id>",
		Short: "작업 상세",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var ti hub.TaskInfo
			if err := e.admin(cmd.Context(), "/axpace/api/tasks/"+args[0], &ti); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return printJSON(out, ti)
			}
			t := ti.Task
			fmt.Fprintf(out, "task:     %s\n", t.ID)
			fmt.Fprintf(out, "에이전트: %s\n", ti.Agent)
			fmt.Fprintf(out, "상태:     %s (%s)\n", state(t.Status.State), when(t))
			fmt.Fprintf(out, "context:  %s\n", t.ContextID)
			fmt.Fprintf(out, "보낸 쪽:  %s\n", sender(t))
			if p := parent(t); p != "" {
				fmt.Fprintf(out, "상위 작업: %s\n", p)
			}
			if len(t.History) > 0 {
				fmt.Fprintf(out, "요청:     %s\n", executor.TextOf(t.History[0]))
			}
			if t.Status.State == a2a.TaskStateInputRequired {
				printQuestion(out, t)
			} else {
				if text := executor.ResultText(t); text != "" {
					fmt.Fprintf(out, "결과:     %s\n", text)
				}
				for _, f := range taskFiles(t) {
					fmt.Fprintf(out, "파일:     %s\n", f)
				}
				if !t.Status.State.Terminal() && t.Status.Message != nil {
					fmt.Fprintf(out, "메모:     %s\n", executor.TextOf(t.Status.Message))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON으로 출력")
	return cmd
}

func newTaskCancelCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <task-id>",
		Short: "작업 취소",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var ti hub.TaskInfo
			if err := e.admin(cmd.Context(), "/axpace/api/tasks/"+args[0], &ti); err != nil {
				return err
			}
			client, err := hub.NewClient(cmd.Context(), e.socket, ti.Agent, hub.Identity{})
			if err != nil {
				return err
			}
			defer client.Destroy()
			t, err := client.CancelTask(cmd.Context(), &a2a.CancelTaskRequest{ID: ti.Task.ID})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "task %s  %s\n", t.ID, state(t.Status.State))
			return nil
		},
	}
}

func firstMeta(t *a2a.Task, key string) string {
	if len(t.History) == 0 || t.History[0].Metadata == nil {
		return ""
	}
	s, _ := t.History[0].Metadata[key].(string)
	return s
}

func sender(t *a2a.Task) string {
	if s := firstMeta(t, executor.MetaFrom); s != "" {
		return s
	}
	return "-"
}

func parent(t *a2a.Task) string { return firstMeta(t, executor.MetaParentTask) }

func when(t *a2a.Task) string {
	if t.Status.Timestamp == nil {
		return "-"
	}
	return t.Status.Timestamp.Local().Format("01-02 15:04:05")
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// state prints TASK_STATE_COMPLETED as "completed".
func state(s a2a.TaskState) string {
	return strings.ToLower(strings.TrimPrefix(string(s), "TASK_STATE_"))
}
