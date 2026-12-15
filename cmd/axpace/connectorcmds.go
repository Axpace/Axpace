package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/auth"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
)

func newConnectorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connector",
		Aliases: []string{"conn"},
		Short:   "스페이스별로 선택 연결할 MCP 커넥터 관리",
		Long: "자주 쓰는 MCP 커넥터(GitHub, Linear, Figma, 사내 DB, 원격 MCP 서버 등)를 등록해 두고,\n" +
			"`axpace space connect <스페이스> <커넥터>`로 각 작업 공간에 원하는 커넥터만 선택해 연결합니다.\n" +
			"커넥터가 지정된 claude/codex 스페이스는 전역 설정을 무시하고 선택한 커넥터와 axpace만 엄격하게 로드합니다.",
	}
	cmd.AddCommand(
		newConnectorAddCmd(),
		newConnectorListCmd(),
		newConnectorShowCmd(),
		newConnectorRmCmd(),
	)
	return cmd
}

func newConnectorAddCmd() *cobra.Command {
	var (
		transport   string
		command     string
		cmdArgs     []string
		envPairs    []string
		rawURL      string
		headerPairs []string
		token       string
		description string
	)
	cmd := &cobra.Command{
		Use:   "add <이름>",
		Short: "재사용 가능한 MCP 커넥터 등록 (stdio 또는 http/sse)",
		Example: `  # 로컬 stdio MCP 커넥터
  axpace connector add github --command npx --arg -y --arg @modelcontextprotocol/server-github --env GITHUB_TOKEN=ghp_...
  # 원격 HTTP MCP 커넥터 (토큰은 OS 키체인에 안전하게 저장)
  axpace connector add linear --url https://mcp.linear.app/mcp --token lin_api_... --description "Linear 이슈 관리"
  # 원격 SSE MCP 커넥터
  axpace connector add figma --transport sse --url https://mcp.figma.com/sse --header X-Team=design`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			name := args[0]
			if err := config.ValidateConnectorName(name); err != nil {
				return err
			}
			if e.cfg.FindConnector(name) != nil {
				return fmt.Errorf("이미 있는 커넥터입니다: %s", name)
			}
			if transport == "" {
				if rawURL != "" {
					transport = config.ConnectorHTTP
				} else {
					transport = config.ConnectorStdio
				}
			}
			envMap, err := parseKVPairs(envPairs, "env")
			if err != nil {
				return err
			}
			headerMap, err := parseKVPairs(headerPairs, "header")
			if err != nil {
				return err
			}
			c := config.Connector{
				Name:        name,
				Transport:   transport,
				Description: description,
				Command:     strings.TrimSpace(command),
				Args:        cmdArgs,
				Env:         envMap,
				URL:         strings.TrimRight(strings.TrimSpace(rawURL), "/"),
				Headers:     headerMap,
				HasToken:    token != "",
			}
			if err := config.ValidateConnector(c); err != nil {
				return err
			}
			if token != "" {
				st := auth.DefaultStore(e.home)
				if err := st.Set(auth.ConnectorSpace, auth.Credential{
					Scheme:    name,
					Type:      "http",
					Secret:    token,
					TokenType: "Bearer",
				}); err != nil {
					return err
				}
			}
			e.cfg.Connectors = append(e.cfg.Connectors, c)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "커넥터를 등록했습니다: %s (%s)\n", c.Name, c.Transport)
			if c.Command != "" {
				fmt.Fprintf(out, "  실행: %s %s\n", c.Command, strings.Join(c.Args, " "))
			}
			if c.URL != "" {
				fmt.Fprintf(out, "  주소: %s\n", c.URL)
			}
			if c.HasToken {
				fmt.Fprintf(out, "  토큰: OS 키체인에 저장됨 (%s)\n", auth.DefaultStore(e.home).Backend())
			}
			fmt.Fprintf(out, "  스페이스에 연결: axpace space connect <스페이스> %s\n", c.Name)
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&transport, "transport", "", "전송 방식: stdio, http, sse (기본: --url이 있으면 http, 아니면 stdio)")
	f.StringVar(&command, "command", "", "stdio 커넥터 실행 명령 (예: npx, uvx)")
	f.StringArrayVar(&cmdArgs, "arg", nil, "stdio 커넥터 인자 (여러 번 지정 가능)")
	f.StringArrayVar(&envPairs, "env", nil, "stdio 환경변수 KEY=VALUE (여러 번 지정 가능)")
	f.StringVar(&rawURL, "url", "", "http/sse 커넥터 URL")
	f.StringArrayVar(&headerPairs, "header", nil, "http/sse 추가 헤더 KEY=VALUE (여러 번 지정 가능)")
	f.StringVar(&token, "token", "", "http/sse Bearer 토큰 (config.yaml이 아닌 OS 키체인에 저장)")
	f.StringVar(&description, "description", "", "커넥터 설명")
	return cmd
}

func newConnectorListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "등록된 MCP 커넥터 목록",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(e.cfg.Connectors) == 0 {
				fmt.Fprintln(out, "등록된 커넥터가 없습니다. 추가: axpace connector add <이름> --command ... 또는 --url ...")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "이름\t방식\t대상\t연결된 스페이스\t설명")
			for _, c := range e.cfg.Connectors {
				target := c.Command
				if len(c.Args) > 0 {
					target += " " + strings.Join(c.Args, " ")
				}
				if c.URL != "" {
					target = c.URL
				}
				spaces := e.cfg.SpacesUsingConnector(c.Name)
				used := "-"
				if len(spaces) > 0 {
					used = strings.Join(spaces, ", ")
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Name, c.Transport, oneLine(target, 48), used, c.Description)
			}
			return tw.Flush()
		},
	}
}

func newConnectorShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <이름>",
		Short: "커넥터 상세 정보 보기",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			c := e.cfg.FindConnector(args[0])
			if c == nil {
				return fmt.Errorf("없는 커넥터입니다: %s", args[0])
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "이름:   %s\n방식:   %s\n", c.Name, c.Transport)
			if c.Description != "" {
				fmt.Fprintf(out, "설명:   %s\n", c.Description)
			}
			if c.Command != "" {
				fmt.Fprintf(out, "명령:   %s %s\n", c.Command, strings.Join(c.Args, " "))
			}
			if c.URL != "" {
				fmt.Fprintf(out, "주소:   %s\n", c.URL)
			}
			if len(c.Env) > 0 {
				keys := sortedMapKeys(c.Env)
				fmt.Fprintf(out, "환경변수: %s\n", strings.Join(keys, ", "))
			}
			if len(c.Headers) > 0 {
				keys := sortedMapKeys(c.Headers)
				fmt.Fprintf(out, "헤더:   %s\n", strings.Join(keys, ", "))
			}
			if c.HasToken {
				fmt.Fprintln(out, "토큰:   OS 키체인에 저장됨 (Authorization: Bearer)")
			}
			spaces := e.cfg.SpacesUsingConnector(c.Name)
			if len(spaces) > 0 {
				fmt.Fprintf(out, "연결된 스페이스: %s\n", strings.Join(spaces, ", "))
			} else {
				fmt.Fprintln(out, "연결된 스페이스: 없음")
			}
			return nil
		},
	}
}

func newConnectorRmCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "rm <이름>",
		Short: "커넥터 삭제",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			name := args[0]
			if e.cfg.FindConnector(name) == nil {
				return fmt.Errorf("없는 커넥터입니다: %s", name)
			}
			used := e.cfg.SpacesUsingConnector(name)
			if len(used) > 0 && !force {
				return fmt.Errorf("스페이스(%s)가 이 커넥터를 사용 중입니다. 먼저 `axpace space disconnect` 하거나 `--force`를 붙이세요", strings.Join(used, ", "))
			}
			for i := range e.cfg.Spaces {
				e.cfg.Spaces[i].Connectors = removeString(e.cfg.Spaces[i].Connectors, name)
			}
			e.cfg.RemoveConnector(name)
			_ = auth.DefaultStore(e.home).Delete(auth.ConnectorSpace, name)
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "커넥터를 삭제했습니다: %s\n", name)
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "연결된 스페이스에서 자동 해제하고 삭제")
	return cmd
}

// --- Per-space connector binding subcommands under `axpace space` ---

func newSpaceConnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "connect <스페이스> <커넥터> [커넥터...]",
		Short: "특정 스페이스에 원하는 MCP 커넥터 연결 (선택한 커넥터만 로드)",
		Example: `  axpace space connect review github linear
  axpace space connect design figma`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			for _, cn := range args[1:] {
				if e.cfg.FindConnector(cn) == nil {
					return fmt.Errorf("등록되지 않은 커넥터입니다: %s (먼저 `axpace connector add %s ...`로 등록하세요)", cn, cn)
				}
			}
			var added []string
			for _, cn := range args[1:] {
				if !containsString(sp.Connectors, cn) {
					sp.Connectors = append(sp.Connectors, cn)
					added = append(added, cn)
				}
			}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(added) == 0 {
				fmt.Fprintf(out, "%s 스페이스에 이미 연결되어 있습니다: %s\n", sp.Name, strings.Join(sp.Connectors, ", "))
			} else {
				fmt.Fprintf(out, "%s 스페이스에 연결했습니다: %s\n", sp.Name, strings.Join(added, ", "))
				fmt.Fprintf(out, "  현재 연결된 커넥터 (엄격 격리): axpace, %s\n", strings.Join(sp.Connectors, ", "))
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
}

func newSpaceDisconnectCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "disconnect <스페이스> [커넥터...]",
		Short: "스페이스에서 커넥터 연결 해제",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			if all {
				sp.Connectors = nil
			} else {
				if len(args) < 2 {
					return errors.New("해제할 커넥터 이름을 지정하거나 --all을 쓰세요")
				}
				for _, cn := range args[1:] {
					sp.Connectors = removeString(sp.Connectors, cn)
				}
			}
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(sp.Connectors) == 0 {
				fmt.Fprintf(out, "%s 스페이스의 커넥터를 모두 해제했습니다.\n", sp.Name)
			} else {
				fmt.Fprintf(out, "%s 스페이스의 남은 커넥터: %s\n", sp.Name, strings.Join(sp.Connectors, ", "))
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "스페이스에 연결된 모든 커넥터 해제")
	return cmd
}

func newSpaceConnectorsCmd() *cobra.Command {
	var (
		mcpJSON bool
		strict  string
	)
	cmd := &cobra.Command{
		Use:   "connectors <스페이스>",
		Short: "스페이스에 연결된 커넥터 목록 확인, 엄격 격리 토글, 또는 MCP JSON 출력",
		Example: `  axpace space connectors review
  axpace space connectors review --strict=true     # 커넥터가 0개여도 전역 MCP 차단 (axpace만 허용)
  axpace space connectors review --mcp-json        # claude --mcp-config 등에 바로 넘길 JSON 출력`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			sp := e.cfg.Find(args[0])
			if sp == nil {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			out := cmd.OutOrStdout()
			if strict != "" {
				switch strings.ToLower(strict) {
				case "true", "1", "on", "yes":
					sp.StrictConnectors = true
				case "false", "0", "off", "no":
					sp.StrictConnectors = false
				default:
					return fmt.Errorf("--strict는 true 또는 false여야 합니다: %s", strict)
				}
				if err := config.Save(e.home, e.cfg); err != nil {
					return err
				}
				fmt.Fprintf(out, "%s 스페이스 엄격 커넥터 격리: %v\n", sp.Name, sp.StrictConnectors)
				return e.reloadHub(cmd.Context(), out)
			}
			var resolved []config.Connector
			for _, cn := range sp.Connectors {
				c := e.cfg.FindConnector(cn)
				if c == nil {
					return fmt.Errorf("스페이스 %s에 연결된 커넥터 %q가 등록되어 있지 않습니다", sp.Name, cn)
				}
				resolved = append(resolved, *c)
			}
			if mcpJSON {
				exe, _ := os.Executable()
				st := auth.DefaultStore(e.home)
				tokFn := func(name string) string {
					if c, err := st.Get(auth.ConnectorSpace, name); err == nil {
						return c.Value()
					}
					return ""
				}
				js, err := executor.BuildClaudeMCPConfig(exe, e.socket, sp.Name, "", resolved, tokFn)
				if err != nil {
					return err
				}
				fmt.Fprintln(out, js)
				return nil
			}
			isolated := len(resolved) > 0 || sp.StrictConnectors
			fmt.Fprintf(out, "스페이스: %s (%s)\n", sp.Name, sp.Runner)
			if isolated {
				fmt.Fprintln(out, "격리 모드: 엄격 (axpace와 아래 선택한 커넥터만 로드, 전역 MCP 무시)")
			} else {
				fmt.Fprintln(out, "격리 모드: 기본 (별도 커넥터 미지정 — 지정하거나 --strict=true로 전역 MCP 차단 가능)")
			}
			if len(resolved) == 0 {
				fmt.Fprintln(out, "연결된 커넥터: 없음 (axpace 기본 MCP만)")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "\n이름\t방식\t대상\t설명")
			for _, c := range resolved {
				target := c.Command
				if c.URL != "" {
					target = c.URL
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.Name, c.Transport, target, c.Description)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&mcpJSON, "mcp-json", false, "이 스페이스 전용 MCP 설정 JSON 출력")
	cmd.Flags().StringVar(&strict, "strict", "", "엄격 커넥터 격리 설정 (true/false)")
	return cmd
}

func parseKVPairs(pairs []string, kind string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("--%s는 KEY=VALUE 형식이어야 합니다: %q", kind, p)
		}
		out[k] = v
	}
	return out, nil
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func removeString(list []string, target string) []string {
	var out []string
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
