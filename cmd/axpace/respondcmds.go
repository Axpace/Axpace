package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
)

func newRespondCmd() *cobra.Command {
	var (
		files []string
		edit  bool
		ask   string
		fail  string
	)
	cmd := &cobra.Command{
		Use:   "respond <task-id> [<응답|->]",
		Short: "human 스페이스(또는 메일함)로 들어온 요청을 직접 확인·편집해 응답",
		Example: `  axpace respond 0193... "시안 검토했습니다. 배경 톤을 조금 밝게 해주세요."
  axpace respond 0193... --edit                       # $EDITOR에서 요청을 보고 직접 편집해 응답
  axpace respond 0193... "완성본입니다" --file art.png
  axpace respond 0193... --ask "해상도는 몇 픽셀로 할까요?"
  axpace respond 0193... --fail "일정상 처리가 어렵습니다"`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			taskID := args[0]
			out := cmd.OutOrStdout()

			if ask != "" && fail != "" {
				return errors.New("--ask와 --fail은 함께 쓸 수 없습니다")
			}
			if ask != "" {
				body := map[string]string{"question": ask}
				if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(taskID)+"/ask", body, nil); err != nil {
					return err
				}
				fmt.Fprintf(out, "질문을 보냈습니다: task %s (답변이 오면 다시 inbox로 들어옵니다)\n", taskID)
				return nil
			}
			if fail != "" {
				body := map[string]string{"error": fail}
				if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(taskID)+"/fail", body, nil); err != nil {
					return err
				}
				fmt.Fprintf(out, "실패 보고했습니다: task %s\n", taskID)
				return nil
			}

			var text string
			if len(args) == 2 {
				text = args[1]
				if text == "-" {
					b, err := io.ReadAll(cmd.InOrStdin())
					if err != nil {
						return err
					}
					text = strings.TrimSpace(string(b))
				}
			}

			if edit || (len(args) == 1 && len(files) == 0) {
				var item executor.WorkItem
				if err := e.admin(cmd.Context(), "/axpace/api/work/"+url.PathEscape(taskID), &item); err != nil {
					return err
				}
				edited, err := editResponseInEditor(item, text)
				if err != nil {
					return err
				}
				text = edited
			}

			if strings.TrimSpace(text) == "" && len(files) == 0 {
				return errors.New("응답 내용이 비어 있어 전송을 취소했습니다")
			}

			absFiles := make([]string, 0, len(files))
			for _, f := range files {
				abs, err := filepath.Abs(f)
				if err != nil {
					return err
				}
				absFiles = append(absFiles, abs)
			}
			req := hub.WorkDoneRequest{Text: text, Files: absFiles}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/work/"+url.PathEscape(taskID)+"/done", req, nil); err != nil {
				return err
			}
			fmt.Fprintf(out, "응답을 보냈습니다: task %s\n", taskID)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&files, "file", nil, "응답에 첨부할 파일 경로 (여러 번 쓸 수 있음)")
	f.BoolVarP(&edit, "edit", "e", false, "$EDITOR에서 요청 내용을 확인하며 응답을 편집")
	f.StringVar(&ask, "ask", "", "응답 대신 요청자에게 질문 보내기 (input-required)")
	f.StringVar(&fail, "fail", "", "요청을 처리할 수 없을 때 실패 사유 보고")
	return cmd
}

// editResponseInEditor opens $VISUAL / $EDITOR / vi with a template showing the original request
// as `#` comments (like `git commit`), returning the non-comment response text.
func editResponseInEditor(item executor.WorkItem, initial string) (string, error) {
	f, err := os.CreateTemp("", "axpace-respond-*.md")
	if err != nil {
		return "", err
	}
	path := f.Name()
	defer os.Remove(path)

	var sb strings.Builder
	if initial != "" {
		sb.WriteString(initial)
		sb.WriteString("\n")
	}
	sb.WriteString("\n# ──────────────────────────────────────────────\n")
	sb.WriteString("# Axpace 응답 작성 ('#'으로 시작하는 줄은 무시됩니다)\n")
	sb.WriteString(fmt.Sprintf("# 스페이스: %s   작업: %s\n", item.Space, item.TaskID))
	if item.From != "" {
		sb.WriteString(fmt.Sprintf("# 보낸 쪽:  %s\n", item.From))
	}
	if item.OutDir != "" {
		sb.WriteString(fmt.Sprintf("# 결과 폴더: %s (여기에 파일을 두면 함께 반환됩니다)\n", item.OutDir))
	}
	if len(item.Files) > 0 {
		sb.WriteString(fmt.Sprintf("# 첨부 파일: %s\n", strings.Join(item.Files, ", ")))
	}
	sb.WriteString("# 요청 내용:\n")
	for _, line := range strings.Split(strings.TrimSpace(item.Text), "\n") {
		sb.WriteString("#   " + line + "\n")
	}
	sb.WriteString("# ──────────────────────────────────────────────\n")

	if _, err := f.WriteString(sb.String()); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	c := exec.Command(parts[0], append(parts[1:], path)...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("편집기(%s) 실행 실패: %w", editor, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return stripCommentLines(string(b)), nil
}

func stripCommentLines(s string) string {
	var kept []string
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}
