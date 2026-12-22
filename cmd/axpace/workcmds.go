package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

func newWorkCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "work",
		Short: tr("Pull, handle, and complete tasks in a mailbox Space", "mailbox 스페이스의 에이전트가 메일함에서 일감을 받아 처리하고 결과를 반납"),
		Long: tr(
			"An interactive agent running in a mailbox Space folder can check/wait (`watch`) for incoming tasks,\nhandle them in the current session, and return results (`done`), questions (`ask`), or failures (`fail`).",
			"mailbox 러너로 등록된 스페이스 폴더에서 실행 중인 에이전트가 자기 메일함에 들어온 일감을\n확인·대기(`watch`)하고, 현재 세션에서 바로 처리한 뒤 결과(`done`), 질문(`ask`), 실패(`fail`)를 반납합니다.",
		),
	}
	cmd.AddCommand(
		newWorkListCmd(),
		newWorkWatchCmd(),
		newWorkClaimCmd(),
		newWorkDoneCmd(),
		newWorkAskCmd(),
		newWorkFailCmd(),
	)
	return cmd
}

func newWorkListCmd() *cobra.Command {
	var (
		spaceName string
		all       bool
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   tr("List items in the mailbox", "메일함에 들어온 일감 보기"),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			who := spaceName
			if !all {
				who, err = resolveMailboxSpace(e, spaceName, false)
				if err != nil {
					return err
				}
			}
			q := url.Values{}
			if who != "" {
				q.Set("space", who)
			}
			path := "/axpace/api/work"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			var items []executor.WorkItem
			if err := e.admin(cmd.Context(), path, &items); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return printJSON(out, items)
			}
			if len(items) == 0 {
				if who != "" {
					fmt.Fprintf(out, tr("No pending work in %s mailbox.\n", "%s 메일함에 대기 중인 일감이 없습니다.\n"), who)
				} else {
					fmt.Fprintln(out, tr("No pending work.", "대기 중인 일감이 없습니다."))
				}
				return nil
			}
			for i, item := range items {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printWorkItem(out, item)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&spaceName, "space", "", tr("Show mailbox for this Space only (default: auto-match cwd)", "이 스페이스의 메일함만 보기 (기본: 현재 폴더 스페이스 자동 선택)"))
	cmd.Flags().BoolVar(&all, "all", false, tr("Show all mailbox Spaces", "모든 mailbox 스페이스의 메일함 보기"))
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output as JSON", "JSON으로 출력"))
	return cmd
}

func newWorkWatchCmd() *cobra.Command {
	var (
		spaceName string
		timeout   time.Duration
		claim     bool
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:   "watch",
		Short: tr("Wait for new mailbox work to arrive", "새 일감이 들어올 때까지 대기하다가 받기"),
		Example: `  axpace work watch --claim                     # wait and claim work for cwd Space
  axpace work watch --space worker --claim      # watch the worker Space mailbox
  axpace work watch --timeout 5m --claim --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			who, err := resolveMailboxSpace(e, spaceName, true)
			if err != nil {
				return err
			}
			var deadline time.Time
			if timeout > 0 {
				deadline = time.Now().Add(timeout)
			}
			for {
				waitSec := 25
				if !deadline.IsZero() {
					rem := time.Until(deadline)
					if rem <= 0 {
						if asJSON {
							return printJSON(cmd.OutOrStdout(), nil)
						}
						fmt.Fprintf(cmd.OutOrStdout(), tr("No new work in %s mailbox.\n", "%s 메일함에 새 일감이 없습니다.\n"), who)
						return nil
					}
					if s := int(rem.Seconds()); s < waitSec {
						waitSec = max(s, 1)
					}
				}
				q := url.Values{
					"space":  {who},
					"status": {executor.WorkPending},
					"wait":   {strconv.Itoa(waitSec)},
				}
				var items []executor.WorkItem
				if err := e.admin(cmd.Context(), "/axpace/api/work?"+q.Encode(), &items); err != nil {
					return err
				}
				if len(items) == 0 {
					if cmd.Context().Err() != nil {
						return cmd.Context().Err()
					}
					continue
				}
				item := items[0]
				if claim {
					var claimed executor.WorkItem
					if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(item.TaskID)+"/claim", nil, &claimed); err != nil {
						// Another watcher may have claimed it; keep waiting if there is time left.
						if errors.Is(err, hub.ErrNotFound) || strings.Contains(err.Error(), "이미 처리 중") {
							continue
						}
						return err
					}
					item = claimed
				}
				out := cmd.OutOrStdout()
				if asJSON {
					return printJSON(out, item)
				}
				printWorkItem(out, item)
				return nil
			}
		},
	}
	cmd.Flags().StringVar(&spaceName, "space", "", tr("Space name to watch (default: $AXPACE_SPACE or cwd Space)", "대기할 스페이스 이름 (기본: $AXPACE_SPACE 또는 현재 폴더 스페이스)"))
	cmd.Flags().DurationVar(&timeout, "timeout", 0, tr("Max wait duration (0 waits indefinitely)", "최대 대기 시간 (0이면 일감이 올 때까지 계속 대기)"))
	cmd.Flags().BoolVar(&claim, "claim", false, tr("Claim work immediately when it arrives (transitions to working)", "일감이 오면 바로 맡기(working 상태로 전환)"))
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output as JSON", "JSON으로 출력"))
	return cmd
}

func newWorkClaimCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "claim <task-id>",
		Short: tr("Claim a pending task and start working (transitions to working)", "대기 중인 일감을 맡아 처리 시작 (working 상태로 전환)"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var item executor.WorkItem
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(args[0])+"/claim", nil, &item); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return printJSON(out, item)
			}
			printWorkItem(out, item)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, tr("Output as JSON", "JSON으로 출력"))
	return cmd
}

func newWorkDoneCmd() *cobra.Command {
	var files []string
	cmd := &cobra.Command{
		Use:   tr("done <task-id> <result|->", "done <task-id> <결과|->"),
		Short: tr("Complete a task and return the result (pass '-' to read from stdin)", "일감 처리를 끝내고 결과를 반납 (결과에 '-'를 주면 표준입력에서 읽음)"),
		Example: `  axpace work done 0193... "All 12 tests passed"
  axpace work done 0193... "3 concept art variants ready" --file out/hero.png`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			result := args[1]
			if result == "-" {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				result = strings.TrimSpace(string(b))
			}
			absFiles := make([]string, 0, len(files))
			for _, f := range files {
				abs, err := filepath.Abs(f)
				if err != nil {
					return err
				}
				absFiles = append(absFiles, abs)
			}
			req := hub.WorkDoneRequest{Text: result, Files: absFiles}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(args[0])+"/done", req, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Completed: task %s\n", "완료 보고했습니다: task %s\n"), args[0])
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&files, "file", nil, tr("File path to attach to the result (repeatable)", "결과로 첨부할 파일 경로 (여러 번 쓸 수 있음)"))
	return cmd
}

func newWorkAskCmd() *cobra.Command {
	return newWorkMessageCmd(tr("ask <task-id> <question>", "ask <task-id> <질문>"), tr("Ask the sender a question (transitions to input-required)", "일감을 보낸 쪽에 질문하기 (input-required 상태로 전환)"),
		"ask", "question", tr("Question sent: task %s (the answer will arrive in your mailbox)\n", "질문을 보냈습니다: task %s (답변이 오면 다시 메일함으로 들어옵니다)\n"))
}

func newWorkFailCmd() *cobra.Command {
	return newWorkMessageCmd(tr("fail <task-id> <reason>", "fail <task-id> <사유>"), tr("Report task failure", "일감 처리 실패 보고"), "fail", "error", tr("Marked failed: task %s\n", "실패 보고했습니다: task %s\n"))
}

// newWorkMessageCmd builds a `work <action> <task-id> <text>` command that posts {field: text}.
func newWorkMessageCmd(use, short, action, field, doneFmt string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			body := map[string]string{field: args[1]}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(args[0])+"/"+action, body, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), doneFmt, args[0])
			return nil
		},
	}
}

func printWorkItem(w io.Writer, item executor.WorkItem) {
	tag := item.Status
	if item.FollowUp {
		tag += tr(", answer arrived", ", 답변 도착")
	}
	if item.Remote {
		tag += tr(", external request", ", 외부 요청")
	}
	fmt.Fprintf(w, tr("task %s  %s  [%s]  (from %s, context %s)\n", "task %s  %s  [%s]  (보낸 쪽 %s, context %s)\n"),
		item.TaskID, item.Space, tag, orDash(item.From), item.ContextID)
	if item.WorkDir != "" {
		fmt.Fprintf(w, tr("  workDir:     %s\n", "  작업 폴더: %s\n"), item.WorkDir)
	}
	if item.OutDir != "" {
		fmt.Fprintf(w, tr("  outDir:      %s\n", "  결과 폴더: %s\n"), item.OutDir)
	}
	if len(item.Files) > 0 {
		fmt.Fprintf(w, tr("  attachments: %s\n", "  첨부 파일: %s\n"), strings.Join(item.Files, ", "))
	}
	fmt.Fprintf(w, tr("  request:\n    %s\n", "  요청:\n    %s\n"), indent(item.Text, "    "))
	if item.Status == executor.WorkPending {
		fmt.Fprintf(w, tr("  claim: axpace work claim %s\n", "  맡기: axpace work claim %s\n"), item.TaskID)
	}
	fmt.Fprintf(w, tr("  done:  axpace work done %s \"<result>\"   ask: axpace work ask %s \"<question>\"\n", "  완료: axpace work done %s \"<결과>\"   질문: axpace work ask %s \"<질문>\"\n"), item.TaskID, item.TaskID)
}

// resolveMailboxSpace picks which mailbox space to operate on:
// explicit --space flag, then $AXPACE_SPACE (or $AXPACE_AGENT), then a mailbox space matching cwd, then the sole mailbox space.
func resolveMailboxSpace(e *env, flagSpace string, required bool) (string, error) {
	if flagSpace != "" {
		return flagSpace, nil
	}
	if v := os.Getenv(executor.EnvSpace); v != "" {
		return v, nil
	}
	if v := os.Getenv(executor.EnvAgent); v != "" {
		return v, nil
	}
	var mailboxes []config.Space
	for _, s := range e.cfg.Spaces {
		if config.UsesMailbox(s.Runner) {
			mailboxes = append(mailboxes, s)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		wd = evalPath(wd)
		var matched []string
		for _, s := range mailboxes {
			if s.Cwd != "" && evalPath(s.Cwd) == wd {
				matched = append(matched, s.Name)
			}
		}
		if len(matched) == 1 {
			return matched[0], nil
		}
	}
	if len(mailboxes) == 1 {
		return mailboxes[0].Name, nil
	}
	if !required {
		return "", nil
	}
	if len(mailboxes) == 0 {
		return "", errors.New(tr("no mailbox Space registered. Run `axpace space add <name> --runner mailbox` first", "등록된 mailbox 스페이스가 없습니다. 먼저 `axpace space add <이름> --runner mailbox`로 등록하세요"))
	}
	names := make([]string, 0, len(mailboxes))
	for _, s := range mailboxes {
		names = append(names, s.Name)
	}
	return "", fmt.Errorf(tr("specify --space <name> (mailbox Spaces: %s)", "--space <이름>을 지정하세요 (mailbox 스페이스: %s)"), strings.Join(names, ", "))
}

func evalPath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(p)
}
