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
		Use:   tr("send <space> <message>", "send <스페이스> <메시지>"),
		Short: tr("Send a message to a Space (runs its agent in its folder; peer/space asks confirmation first)", "스페이스에 메시지 보내기 (해당 폴더에서 에이전트 실행, peer/space는 보내기 전 확인)"),
		Example: `  axpace send review "Read README and summarize improvements"
  axpace send tester "Run unit tests" --as review                    # send on behalf of review Space
  axpace send kim/artist "3 concept art variants" --file ref.png     # peer Space: confirm before sending
  axpace send alpha "@beta hello"                                    # echo Space forwarding`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if as == "" {
				as = os.Getenv(executor.EnvSpace)
				if as == "" {
					as = os.Getenv(executor.EnvAgent)
				}
			}
			if hub.IsPeerRef(args[0]) {
				return sendToPeer(cmd, e, hub.ProposeRequest{
					From: as, FromContext: os.Getenv(executor.EnvContext),
					Candidates: []store.Candidate{{Agent: args[0]}}, Text: args[1], Files: files, ContextID: contextID,
				}, async, timeout)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			client, err := hub.NewClient(ctx, e.socket, args[0], hub.Identity{Space: as, Context: os.Getenv(executor.EnvContext)})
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
					return fmt.Errorf(tr("cannot read file: %s", "파일을 읽을 수 없습니다: %s"), f)
				}
				total += fi.Size()
				if total > hub.MaxAttachBytes {
					return fmt.Errorf(tr("attachments too large (max %d MB)", "첨부 파일이 너무 큽니다 (%d MB까지)"), hub.MaxAttachBytes>>20)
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
	cmd.Flags().StringVar(&contextID, "context", "", tr("Conversation context ID to resume", "이어갈 대화(context) ID"))
	cmd.Flags().StringVar(&as, "as", "", tr("Send as this Space name (default: $AXPACE_SPACE, else user)", "이 이름의 스페이스로서 보내기 (기본: $AXPACE_SPACE, 비우면 사용자)"))
	cmd.Flags().BoolVar(&async, "async", false, tr("Return task ID immediately without waiting for completion", "결과를 기다리지 않고 task ID만 받기"))
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output A2A response as JSON", "A2A 응답을 JSON으로 출력"))
	cmd.Flags().DurationVar(&timeout, "timeout", 5*time.Minute, tr("Response wait timeout", "응답 대기 시간"))
	cmd.Flags().StringArrayVar(&files, "file", nil, tr("Attachment file path (up to 20 MB total)", "첨부 파일 (합계 20MB)"))
	return cmd
}

func newTaskCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "task", Short: tr("Inspect hub tasks", "허브의 작업(Task) 조회")}
	cmd.AddCommand(newTaskListCmd(), newTaskGetCmd(), newTaskWatchCmd(), newTaskTreeCmd(), newTaskCancelCmd())
	return cmd
}

func newTaskListCmd() *cobra.Command {
	var spaceName string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   tr("List recent tasks", "최근 작업 목록"),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			path := "/axpace/api/tasks"
			if spaceName != "" {
				path += "?space=" + spaceName
			}
			var tasks []hub.TaskInfo
			if err := e.admin(cmd.Context(), path, &tasks); err != nil {
				return err
			}
			return listTasks(cmd.OutOrStdout(), tasks)
		},
	}
	cmd.Flags().StringVar(&spaceName, "space", "", tr("Filter tasks for this Space only", "이 스페이스의 작업만"))
	return cmd
}

func newTaskGetCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "get <task-id>",
		Short: tr("Show task details", "작업 상세"),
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
			fmt.Fprintf(out, tr("space:    %s\n", "스페이스: %s\n"), ti.Space)
			fmt.Fprintf(out, tr("state:    %s (%s)\n", "상태:     %s (%s)\n"), state(t.Status.State), when(t))
			fmt.Fprintf(out, "context:  %s\n", t.ContextID)
			fmt.Fprintf(out, tr("from:     %s\n", "보낸 쪽:  %s\n"), sender(t))
			if p := parent(t); p != "" {
				fmt.Fprintf(out, tr("parent:   %s\n", "상위 작업: %s\n"), p)
			}
			if len(t.History) > 0 {
				fmt.Fprintf(out, tr("request:  %s\n", "요청:     %s\n"), executor.TextOf(t.History[0]))
			}
			if t.Status.State == a2a.TaskStateInputRequired {
				printQuestion(out, t)
			} else {
				if text := executor.ResultText(t); text != "" {
					fmt.Fprintf(out, tr("result:   %s\n", "결과:     %s\n"), text)
				}
				for _, f := range taskFiles(t) {
					fmt.Fprintf(out, tr("file:     %s\n", "파일:     %s\n"), f)
				}
				if !t.Status.State.Terminal() && t.Status.Message != nil {
					fmt.Fprintf(out, tr("note:     %s\n", "메모:     %s\n"), executor.TextOf(t.Status.Message))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output as JSON", "JSON으로 출력"))
	return cmd
}

func newTaskWatchCmd() *cobra.Command {
	var (
		timeout time.Duration
		asJSON  bool
	)
	cmd := &cobra.Command{
		Use:   "watch <task-id>",
		Short: tr("Watch a task live until it completes or asks a question", "작업이 끝나거나 질문할 때까지 실시간으로 지켜보기"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if !asJSON {
				return followTask(cmd, e, args[0], timeout)
			}
			deadline := time.Now().Add(timeout)
			for {
				var ti hub.TaskInfo
				if err := e.admin(cmd.Context(), "/axpace/api/tasks/"+args[0], &ti); err != nil {
					return err
				}
				st := ti.Task.Status.State
				if st.Terminal() || st == a2a.TaskStateInputRequired || (timeout > 0 && time.Now().After(deadline)) {
					return printJSON(cmd.OutOrStdout(), ti)
				}
				select {
				case <-cmd.Context().Done():
					return cmd.Context().Err()
				case <-time.After(500 * time.Millisecond):
				}
			}
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, tr("Max wait time", "최대 대기 시간"))
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output task info as JSON on completion", "완료 시 작업 정보를 JSON으로 출력"))
	return cmd
}

func newTaskTreeCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "tree [task-id]",
		Short: tr("Visualize parent -> child delegation tree", "에이전트 연쇄 호출(상위→하위 작업) 트리 보기"),
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/axpace/api/tasks?limit=%d", limit)
			var tasks []hub.TaskInfo
			if err := e.admin(cmd.Context(), path, &tasks); err != nil {
				return err
			}
			rootID := ""
			if len(args) == 1 {
				rootID = args[0]
			}
			return renderTaskTree(cmd.OutOrStdout(), tasks, rootID)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 200, tr("Number of recent tasks to inspect", "조회할 최근 작업 수"))
	return cmd
}

func renderTaskTree(w io.Writer, tasks []hub.TaskInfo, rootID string) error {
	if len(tasks) == 0 {
		fmt.Fprintln(w, tr("No tasks.", "작업이 없습니다."))
		return nil
	}
	byID := make(map[string]hub.TaskInfo, len(tasks))
	children := map[string][]hub.TaskInfo{}
	for _, ti := range tasks {
		byID[string(ti.Task.ID)] = ti
	}
	var roots []hub.TaskInfo
	for _, ti := range tasks {
		p := parent(ti.Task)
		if p != "" {
			if _, ok := byID[p]; ok {
				children[p] = append(children[p], ti)
				continue
			}
		}
		roots = append(roots, ti)
	}
	// Show children oldest-first so execution order reads top-to-bottom.
	for k, list := range children {
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
		children[k] = list
	}
	if rootID != "" {
		ti, ok := byID[rootID]
		if !ok {
			return fmt.Errorf(tr("task not found: %s", "작업 %s을 찾을 수 없습니다"), rootID)
		}
		// Walk up to the top ancestor if present so the full chain is visible.
		for seen := map[string]bool{}; ; {
			p := parent(ti.Task)
			if p == "" || seen[p] {
				break
			}
			anc, ok := byID[p]
			if !ok {
				break
			}
			seen[p] = true
			ti = anc
		}
		roots = []hub.TaskInfo{ti}
	}

	var walk func(ti hub.TaskInfo, prefix string, isLast bool, isRoot bool, visited map[string]bool)
	walk = func(ti hub.TaskInfo, prefix string, isLast bool, isRoot bool, visited map[string]bool) {
		id := string(ti.Task.ID)
		if visited[id] {
			return
		}
		visited[id] = true
		branch := ""
		nextPrefix := prefix
		if !isRoot {
			if isLast {
				branch = "└─ "
				nextPrefix += "   "
			} else {
				branch = "├─ "
				nextPrefix += "│  "
			}
		}
		req := ""
		if len(ti.Task.History) > 0 {
			req = "  " + oneLine(executor.TextOf(ti.Task.History[0]), 60)
		}
		fmt.Fprintf(w, "%s%s%s  %s  [%s]  (%s)%s\n", prefix, branch, id, ti.Space, state(ti.Task.Status.State), sender(ti.Task), req)
		kids := children[id]
		for i, c := range kids {
			walk(c, nextPrefix, i == len(kids)-1, false, visited)
		}
	}
	visited := map[string]bool{}
	for _, r := range roots {
		walk(r, "", true, true, visited)
	}
	return nil
}

func newTaskCancelCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <task-id>",
		Short: tr("Cancel a task", "작업 취소"),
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
			client, err := hub.NewClient(cmd.Context(), e.socket, ti.Space, hub.Identity{})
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
