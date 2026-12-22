package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
)

func newRunnerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runner",
		Short: tr("List local agent CLI runners and manage custom YAML runners", "로컬 에이전트 CLI 러너 목록 확인 및 커스텀 러너 관리"),
	}
	cmd.AddCommand(
		newRunnerListCmd(),
		newRunnerInitCmd(),
		newRunnerRmCmd(),
	)
	return cmd
}

func newRunnerListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   tr("List available built-in/custom runners and install status", "사용 가능한 내장/커스텀 러너와 설치 상태 보기"),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var custom map[string]config.CustomRunner
			if home, err := config.Home(); err == nil {
				if loaded, lerr := config.LoadCustomRunners(home); lerr == nil {
					custom = loaded
				}
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, tr("RUNNER\tTYPE\tDEFAULT BIN\tINSTALLED\tSESSIONS\tPUBLISH ISOLATION\tDESCRIPTION", "러너\t종류\t기본 실행파일\t설치됨\t세션\t외부공개 격리\t설명"))

			for _, d := range executor.BuiltinDrivers() {
				info := d.Info()
				binLabel := orDash(info.DefaultBin)
				installed := "-"
				if info.DefaultBin != "" {
					if p, err := exec.LookPath(info.DefaultBin); err == nil {
						installed = tr("yes (", "예 (") + p + ")"
					} else {
						installed = tr("missing", "미설치")
					}
				} else {
					installed = tr("pass --bin", "--bin 지정")
				}
				sess := tr("no", "아니오")
				if info.Caps.Sessions {
					sess = tr("yes", "예")
				}
				iso := tr("sandbox/container required", "sandbox/container 필수")
				if info.Caps.HasNativeRestrict {
					iso = "process/sandbox/container"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					info.Name, tr("built-in CLI", "내장 CLI"), binLabel, installed, sess, iso, info.Description)
			}

			if len(custom) > 0 {
				names := make([]string, 0, len(custom))
				for name := range custom {
					names = append(names, name)
				}
				sort.Strings(names)
				for _, name := range names {
					r := custom[name]
					d := executor.NewCustomDriver(r)
					info := d.Info()
					installed := tr("missing", "미설치")
					if p, err := exec.LookPath(r.Bin); err == nil {
						installed = tr("yes (", "예 (") + p + ")"
					}
					sess := tr("no", "아니오")
					if info.Caps.Sessions {
						sess = tr("yes", "예")
					}
					iso := tr("sandbox/container required", "sandbox/container 필수")
					if info.Caps.HasNativeRestrict {
						iso = "process/sandbox/container"
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
						info.Name, tr("custom YAML", "커스텀 YAML"), r.Bin, installed, sess, iso, info.Description)
				}
			}

			nonCLI := []struct {
				name, desc string
			}{
				{config.RunnerMailbox, tr("Interactive session claims tasks via axpace work / MCP", "열려 있는 대화형 세션이 axpace work / MCP로 수령")},
				{config.RunnerRemoteA2A, tr("Remote personal A2A agent (supports OS keychain login)", "원격 개인 A2A 에이전트 (OS 키체인 로그인 지원)")},
				{config.RunnerRemoteBridge, tr("MCP bridge for non-A2A remote agents (/bridge/<space>/mcp)", "A2A 없는 원격 에이전트용 MCP 브리지 (/bridge/<space>/mcp)")},
				{config.RunnerHuman, tr("Human checks inbox and replies directly via axpace respond", "사람이 inbox에서 확인하고 axpace respond로 직접 응답")},
				{config.RunnerEcho, tr("In-memory echo runner for testing", "테스트용 인메모리 에코 러너")},
			}
			for _, item := range nonCLI {
				fmt.Fprintf(w, "%s\t%s\t-\t%s\t-\tprocess\t%s\n", item.name, tr("built-in protocol", "내장 프로토콜"), tr("yes", "예"), item.desc)
			}
			return w.Flush()
		},
	}
}

func newRunnerInitCmd() *cobra.Command {
	var r config.CustomRunner
	cmd := &cobra.Command{
		Use:   tr("init <name>", "init <이름>"),
		Short: tr("Create a custom CLI runner YAML (~/.axpace/runners/<name>.yaml)", "새 커스텀 CLI 러너 YAML(~/.axpace/runners/<이름>.yaml) 생성"),
		Example: `  axpace runner init qwen --bin qwen --prompt-via arg --arg -p --output-format json --model-flag --model
  axpace runner init ollama-bot --bin ollama --arg run --arg llama3.2 --prompt-via stdin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			r.Name = strings.TrimSpace(args[0])
			if err := config.SaveCustomRunner(e.home, r); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Registered custom runner: %s (%s)\n", "커스텀 러너를 등록했습니다: %s (%s)\n"), r.Name, filepath.Join(e.home, config.RunnersDir, r.Name+".yaml"))
			fmt.Fprintf(out, tr("  Add a Space: axpace space add my-%s --runner %s --cwd .\n", "  스페이스 추가: axpace space add my-%s --runner %s --cwd .\n"), r.Name, r.Name)
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&r.Bin, "bin", "", tr("CLI binary name or path to run (required)", "실행할 CLI 바이너리 이름 또는 경로 (필수)"))
	f.StringVar(&r.Description, "description", "", tr("Runner description", "러너 설명"))
	f.StringArrayVar(&r.Args, "arg", nil, tr("Default CLI arg (repeatable, supports {{prompt}}/{{cwd}}/{{model}}/{{session_id}})", "기본 CLI 인자 (여러 번 지정 가능, {{prompt}}/{{cwd}}/{{model}}/{{session_id}} 지원)"))
	f.StringArrayVar(&r.ResumeArgs, "resume-arg", nil, tr("CLI arg when resuming a session (substitutes {{session_id}})", "세션 이어가기 시 사용할 CLI 인자 (지정 시 {{session_id}} 치환)"))
	f.StringVar(&r.ModelFlag, "model-flag", "", tr("Flag to pass the Space --model value (e.g. --model)", "스페이스 --model 값을 전달할 플래그 (예: --model)"))
	f.StringVar(&r.PromptVia, "prompt-via", "stdin", tr("How to pass the prompt: stdin or arg", "프롬프트 전달 방식: stdin 또는 arg"))
	f.StringVar(&r.OutputFormat, "output-format", "text", tr("Output parsing format: text, json, jsonl", "출력 파싱 형식: text, json, jsonl"))
	f.StringVar(&r.ResultField, "result-field", "", tr("JSON/JSONL result text field path (e.g. result, data.text)", "JSON/JSONL 응답 텍스트 필드 경로 (예: result, data.text)"))
	f.StringVar(&r.SessionField, "session-field", "", tr("JSON/JSONL session ID field path (e.g. session_id)", "JSON/JSONL 세션 ID 필드 경로 (예: session_id)"))
	_ = cmd.MarkFlagRequired("bin")
	return cmd
}

func newRunnerRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   tr("rm <name>", "rm <이름>"),
		Short: tr("Remove a custom CLI runner YAML", "커스텀 CLI 러너 YAML 삭제"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			removed, err := config.RemoveCustomRunner(e.home, args[0])
			if err != nil {
				return err
			}
			if !removed {
				return fmt.Errorf(tr("custom runner not found: %s", "커스텀 러너를 찾을 수 없습니다: %s"), args[0])
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Removed custom runner: %s\n", "커스텀 러너를 삭제했습니다: %s\n"), args[0])
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}
