package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/axpace/axpace/internal/catalog"
	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/executor"
	"github.com/axpace/axpace/internal/hub"
	"github.com/axpace/axpace/internal/store"
)

// --- peer: other people's agents in the catalog ---

func newPeerCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "peer", Short: "다른 사람의 스페이스 (카탈로그)"}
	cmd.AddCommand(newPeerAddCmd(), newPeerListCmd(), newPeerShowCmd(), newPeerRmCmd(), newPeerRefreshCmd(),
		newPeerBlockCmd(true), newPeerBlockCmd(false))
	return cmd
}

func newPeerAddCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "add <링크>",
		Short: "다른 사람이 공유한 링크로 그 사람의 공개 에이전트를 카탈로그에 추가",
		Long: "링크는 상대 허브의 공개 주소(axpace whoami의 공유 링크) 또는 에이전트 카드 주소입니다.\n" +
			"Axpace 허브라면 카드의 서명을 확인하고 허브 ID를 기억합니다. 나중에 같은 주소에서 다른 키가 오면 막습니다.",
		Example: `  axpace peer add https://kim-hub.example.com
  axpace peer add https://kim-hub.example.com --name kim
  axpace peer add https://agent.example.com/.well-known/agent-card.json   # 일반 A2A 에이전트`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var p store.Peer
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/peers", hub.AddPeerRequest{URL: args[0], Name: name}, &p); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "추가했습니다: %s (%s)\n", p.Name, p.URL)
			if p.HubID != "" {
				fmt.Fprintf(out, "허브 ID: %s (서명 확인함)\n", p.HubID)
			} else {
				fmt.Fprintln(out, "주의: 서명이 없는 일반 A2A 에이전트입니다. 보낸 사람을 확인할 수 없습니다")
			}
			for _, a := range p.Agents {
				fmt.Fprintf(out, "  %s  %s\n", a.Ref(), cardDescription(a))
			}
			fmt.Fprintf(out, "보내기: axpace send %s \"...\"\n", p.Agents[0].Ref())
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "카탈로그에서 부를 이름 (기본: 상대 허브 이름이나 주소)")
	return cmd
}

func cardDescription(a store.PeerAgent) string {
	c, err := catalog.Card(a)
	if err != nil {
		return ""
	}
	return oneLine(c.Description, 80)
}

func newPeerListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "카탈로그의 피어와 에이전트",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var peers []store.Peer
			if err := e.admin(cmd.Context(), "/axpace/api/peers", &peers); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(peers) == 0 {
				fmt.Fprintln(out, "카탈로그가 비어 있습니다. 추가: axpace peer add <링크>")
				return nil
			}
			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "스페이스\t허브 ID\t상태\t설명")
			for _, p := range peers {
				st := "연결됨"
				switch {
				case p.Blocked:
					st = "차단됨"
				case p.Error != "":
					st = "오류: " + oneLine(p.Error, 40)
				}
				for _, a := range p.Agents {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Ref(), orDash(p.HubID), st, cardDescription(a))
				}
			}
			return w.Flush()
		},
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func newPeerShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <피어|피어/에이전트>",
		Short: "피어 에이전트의 카드 보기",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var peers []store.Peer
			if err := e.admin(cmd.Context(), "/axpace/api/peers", &peers); err != nil {
				return err
			}
			name, agent, _ := strings.Cut(args[0], "/")
			out := cmd.OutOrStdout()
			for _, p := range peers {
				if p.Name != name {
					continue
				}
				fmt.Fprintf(out, "피어:    %s\n주소:    %s\n허브 ID: %s\n추가:    %s\n갱신:    %s\n",
					p.Name, p.URL, orDash(p.HubID), p.AddedAt.Local().Format("2006-01-02 15:04"), p.RefreshedAt.Local().Format("2006-01-02 15:04"))
				if p.Error != "" {
					fmt.Fprintf(out, "오류:    %s\n", p.Error)
				}
				for _, a := range p.Agents {
					if agent != "" && a.Name != agent {
						continue
					}
					c, err := catalog.Card(a)
					if err != nil {
						continue
					}
					fmt.Fprintf(out, "\n%s\n  설명: %s\n  주소: %s\n  출력: %s\n", a.Ref(), c.Description, a.URL, strings.Join(c.DefaultOutputModes, ", "))
					for _, s := range c.Skills {
						fmt.Fprintf(out, "  스킬: %s (%s)\n", s.Name, strings.Join(s.Tags, ", "))
						for _, ex := range s.Examples {
							fmt.Fprintf(out, "    예: %s\n", ex)
						}
					}
				}
				return nil
			}
			return fmt.Errorf("카탈로그에 없습니다: %s", name)
		},
	}
}

func newPeerRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <피어>",
		Short: "카탈로그에서 피어 삭제",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if err := e.adminDo(cmd.Context(), http.MethodDelete, "/axpace/api/peers/"+url.PathEscape(args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "삭제했습니다: %s\n", args[0])
			return nil
		},
	}
}

func newPeerRefreshCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh",
		Short: "카탈로그를 다시 받기 (허브는 6시간마다 스스로 함)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var peers []store.Peer
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/peers/refresh", nil, &peers); err != nil {
				return err
			}
			for _, p := range peers {
				st := fmt.Sprintf("에이전트 %d개", len(p.Agents))
				if p.Error != "" {
					st = "오류: " + p.Error
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", p.Name, st)
			}
			return nil
		},
	}
}

func newPeerBlockCmd(block bool) *cobra.Command {
	use, short := "block <허브 ID>", "허브 차단 (그 허브의 요청을 받지도, 보내지도 않음)"
	if !block {
		use, short = "unblock <허브 ID>", "허브 차단 풀기"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if block {
				err = e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/blocks", map[string]string{"hubId": args[0]}, nil)
			} else {
				err = e.adminDo(cmd.Context(), http.MethodDelete, "/axpace/api/blocks/"+url.PathEscape(args[0]), nil, nil)
			}
			if err != nil {
				return err
			}
			if block {
				fmt.Fprintf(cmd.OutOrStdout(), "차단했습니다: %s\n", args[0])
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "차단을 풀었습니다: %s\n", args[0])
			}
			return nil
		},
	}
}

// --- find ---

func newFindCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "find <요청 내용>",
		Short: "요청을 맡길 만한 스페이스 후보 보기 (점수 없음, 고르는 건 사용자)",
		Example: `  axpace find "캐릭터 컨셉 아트 3종" --output image/png
  axpace send kim/concept-artist "..."   # 고른 에이전트에게 보내기`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var res hub.FindResult
			q := url.Values{"q": {args[0]}, "output": {output}}
			if err := e.admin(cmd.Context(), "/axpace/api/find?"+q.Encode(), &res); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if res.DirectoryError != "" {
				fmt.Fprintf(out, "주의: 디렉터리(%s)를 검색하지 못했습니다: %s\n\n", res.Directory, res.DirectoryError)
			}
			c := res.Candidates
			if len(c) == 0 {
				fmt.Fprintln(out, "후보가 없습니다. 다른 사람의 에이전트는 axpace directory use <주소>로 디렉터리를 쓰거나 axpace peer add <링크>로 추가하세요.")
				return nil
			}
			for _, x := range c {
				who := "내 스페이스"
				if !x.Mine {
					who = orDash(x.HubID)
					if !x.Signed {
						who = "서명 없음"
					}
					if x.Source == hub.SourceDirectory {
						who += ", 디렉터리에서 찾음: " + x.Hub
					}
				}
				fmt.Fprintf(out, "%s  (%s)\n  %s\n", x.Agent, who, oneLine(x.Description, 100))
				for _, s := range x.Skills {
					fmt.Fprintf(out, "  스킬: %s", s.Name)
					if len(s.Tags) > 0 {
						fmt.Fprintf(out, " [%s]", strings.Join(s.Tags, ", "))
					}
					fmt.Fprintln(out)
				}
				if len(x.Output) > 0 {
					fmt.Fprintf(out, "  결과 형식: %s\n", strings.Join(dedupe(x.Output), ", "))
				}
				if x.Price > 0 {
					fmt.Fprintf(out, "  가격: %d 크레딧/요청\n", x.Price)
				}
				if x.GlobalGood+x.GlobalBad > 0 {
					fmt.Fprintf(out, "  전체 평판: 좋음 %d, 나쁨 %d\n", x.GlobalGood, x.GlobalBad)
				}
				if x.Good+x.Bad > 0 {
					fmt.Fprintf(out, "  내 평가: 좋음 %d, 나쁨 %d\n", x.Good, x.Bad)
				}
				fmt.Fprintln(out)
			}
			fmt.Fprintln(out, "보내기: axpace send <스페이스> \"<요청>\"  (다른 사람의 스페이스는 보내기 전에 확인합니다)")
			return nil
		},
	}
	cmd.Flags().StringVar(&output, "output", "", "결과 형식으로 거르기, 예: image/png")
	return cmd
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// --- confirmation before sending to another person (design §4.3) ---

// printProposal shows exactly what would leave the hub.
func printProposal(w io.Writer, e *env, ctx context.Context, p *store.Proposal) {
	from := "내가"
	if p.From != "" {
		from = p.From + " 스페이스의 에이전트가"
	}
	kind := "요청"
	if p.ReplyTo != "" {
		kind = "질문에 대한 답 (작업 " + p.ReplyTo + ")"
	}
	fmt.Fprintf(w, "확인 %s  %s 다른 사람에게 보내려는 %s\n", p.ID, from, kind)
	var peers []store.Peer
	_ = e.admin(ctx, "/axpace/api/peers", &peers)
	hubOf := map[string]string{}
	for _, pr := range peers {
		for _, a := range pr.Agents {
			hubOf[a.Ref()] = orDash(pr.HubID) + "  " + a.URL
		}
	}
	fmt.Fprintln(w, "  받는 곳 후보 (추천 순서):")
	for i, c := range p.Candidates {
		where := hubOf[c.Agent]
		if where == "" && c.URL != "" {
			where = c.HubID + "  " + c.URL + "  (디렉터리에서 찾음, 고르면 목록에 추가)"
		}
		fmt.Fprintf(w, "    %d. %s  %s\n", i+1, c.Agent, where)
		if c.Price > 0 {
			fmt.Fprintf(w, "       비용: %d 크레딧\n", c.Price)
		}
		if c.Reason != "" {
			fmt.Fprintf(w, "       이유: %s\n", c.Reason)
		}
	}
	fmt.Fprintf(w, "  보낼 내용:\n    %s\n", indent(p.Text, "    "))
	if len(p.Files) > 0 {
		fmt.Fprintln(w, "  첨부 파일:")
		for _, f := range p.Files {
			size := ""
			if fi, err := os.Stat(f); err == nil {
				size = fmt.Sprintf(" (%d KB)", (fi.Size()+1023)/1024)
			}
			fmt.Fprintf(w, "    %s%s\n", f, size)
		}
	}
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// confirmProposal asks the user at the terminal. Without a terminal it explains how to confirm and
// returns nil: nothing is sent.
func confirmProposal(cmd *cobra.Command, e *env, p *store.Proposal) (*a2a.Task, error) {
	out := cmd.OutOrStdout()
	printProposal(out, e, cmd.Context(), p)
	if !isTerminal(os.Stdin) {
		fmt.Fprintf(out, "\n아직 보내지 않았습니다. 사용자가 확인한 뒤: axpace choose %s <번호>   (취소: axpace choose %s --cancel)\n", p.ID, p.ID)
		return nil, nil
	}
	prompt := "\n보낼까요? [y/N] "
	if len(p.Candidates) > 1 {
		prompt = fmt.Sprintf("\n어디로 보낼까요? 번호(1-%d) 또는 peer/agent, 그만두려면 엔터: ", len(p.Candidates))
	}
	fmt.Fprint(out, prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	choice := line
	if len(p.Candidates) == 1 {
		if l := strings.ToLower(line); l != "y" && l != "yes" && l != "예" && l != "ㅛ" {
			choice = ""
		} else {
			choice = "1"
		}
	}
	if choice == "" {
		if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/proposals/"+p.ID+"/cancel", nil, nil); err != nil {
			return nil, err
		}
		fmt.Fprintln(out, "보내지 않았습니다.")
		return nil, nil
	}
	return choose(cmd, e, p.ID, choice)
}

func choose(cmd *cobra.Command, e *env, id, choice string) (*a2a.Task, error) {
	var res hub.ChooseResult
	if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/proposals/"+id+"/choose", map[string]string{"choice": choice}, &res); err != nil {
		return nil, err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "보냈습니다: %s  task %s\n", res.Proposal.Chosen, res.Task.ID)
	return res.Task, nil
}

func newChooseCmd() *cobra.Command {
	var cancel bool
	cmd := &cobra.Command{
		Use:   "choose <확인 ID> [번호|peer/agent]",
		Short: "다른 사람에게 보낼 요청의 받는 곳을 골라 보내기 (또는 --cancel)",
		Example: `  axpace choose 3fa2c1d0e9b84a77 1                 # 1번 후보에게 보내기
  axpace choose 3fa2c1d0e9b84a77 lee/pixel-art     # 후보에 없는 다른 에이전트에게
  axpace choose 3fa2c1d0e9b84a77 --cancel          # 보내지 않기`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			if cancel {
				if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/proposals/"+args[0]+"/cancel", nil, nil); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "보내지 않기로 했습니다.")
				return nil
			}
			if len(args) < 2 {
				return errors.New("번호나 peer/agent를 주세요 (그만두려면 --cancel)")
			}
			_, err = choose(cmd, e, args[0], args[1])
			return err
		},
	}
	cmd.Flags().BoolVar(&cancel, "cancel", false, "보내지 않기")
	return cmd
}

// sendToPeer asks for confirmation, sends and (unless async) waits for the result.
func sendToPeer(cmd *cobra.Command, e *env, req hub.ProposeRequest, async bool, timeout time.Duration) error {
	for i, f := range req.Files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return err
		}
		req.Files[i] = abs
	}
	var p store.Proposal
	if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/proposals", req, &p); err != nil {
		return err
	}
	t, err := confirmProposal(cmd, e, &p)
	if err != nil || t == nil {
		return err
	}
	if async {
		fmt.Fprintf(cmd.OutOrStdout(), "task %s  %s  (context %s)\n", t.ID, state(t.Status.State), t.ContextID)
		return nil
	}
	return followTask(cmd, e, string(t.ID), timeout)
}

// followTask polls a task until it ends or asks something, and prints it.
func followTask(cmd *cobra.Command, e *env, id string, timeout time.Duration) error {
	out := cmd.OutOrStdout()
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		var ti hub.TaskInfo
		if err := e.admin(cmd.Context(), "/axpace/api/tasks/"+id, &ti); err != nil {
			return err
		}
		t := ti.Task
		note := ""
		if t.Status.Message != nil {
			note = executor.TextOf(t.Status.Message)
		}
		if line := state(t.Status.State) + " " + note; line != last && !t.Status.State.Terminal() && t.Status.State != a2a.TaskStateInputRequired {
			fmt.Fprintf(out, "… %s\n", strings.TrimSpace(line))
			last = line
		}
		switch {
		case t.Status.State == a2a.TaskStateInputRequired:
			fmt.Fprintf(out, "task %s  %s\n", t.ID, state(t.Status.State))
			printQuestion(out, t)
			return nil
		case t.Status.State.Terminal():
			fmt.Fprintf(out, "task %s  %s  (context %s)\n", t.ID, state(t.Status.State), t.ContextID)
			printResult(out, t)
			return nil
		case time.Now().After(deadline):
			fmt.Fprintf(out, "아직 진행 중입니다. 확인: axpace task get %s\n", t.ID)
			return nil
		}
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(time.Second):
		}
	}
}

// printResult prints a finished task's text and the files it returned.
func printResult(w io.Writer, t *a2a.Task) {
	if text := executor.ResultText(t); text != "" {
		fmt.Fprintln(w, text)
	}
	for _, f := range taskFiles(t) {
		fmt.Fprintf(w, "파일: %s\n", f)
	}
}

func taskFiles(t *a2a.Task) []string {
	var out []string
	for _, art := range t.Artifacts {
		for _, p := range art.Parts {
			if u, ok := p.Content.(a2a.URL); ok {
				if pu, err := url.Parse(string(u)); err == nil && pu.Scheme == "file" {
					out = append(out, pu.Path)
				} else {
					out = append(out, string(u))
				}
			}
		}
	}
	return out
}

// --- incoming requests: approve / reject ---

func newApproveCmd(approve bool) *cobra.Command {
	use, short := "approve <task-id>", "다른 사람이 보낸 요청을 승인 (내 공개 에이전트가 일을 시작)"
	args := cobra.ExactArgs(1)
	if !approve {
		use, short = "reject <task-id> [사유]", "다른 사람이 보낸 요청을 거절 (사유는 상대에게 전달)"
		args = cobra.RangeArgs(1, 2)
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  args,
		RunE: func(cmd *cobra.Command, a []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			action, reason := "approve", ""
			if !approve {
				action = "reject"
				if len(a) > 1 {
					reason = a[1]
				}
			}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/approvals/"+url.PathEscape(a[0])+"/"+action, map[string]string{"reason": reason}, nil); err != nil {
				return err
			}
			if approve {
				fmt.Fprintf(cmd.OutOrStdout(), "승인했습니다. 진행 확인: axpace task get %s\n", a[0])
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "거절했습니다.")
			}
			return nil
		},
	}
}

// --- publish ---

func newSpacePublishCmd() *cobra.Command {
	var (
		p                                     config.Publish
		approval                              string
		perDay, concurrent, maxInputMB, price int
		isolationMode                         string
		containerRuntime                      string
		containerImage                        string
		containerNetwork                      string
		containerMemory                       string
		containerCPUs                         string
		containerEnv                          []string
	)
	cmd := &cobra.Command{
		Use:   "publish <이름>",
		Short: "내 스페이스를 다른 사람에게 공개 (공개 입구로 요청을 받음)",
		Long: "공개한 스페이스는 다른 사람의 요청을 승인 정책(auto, manual, deny)을 거쳐 받습니다.\n" +
			"외부 요청은 전용 격리 폴더(~/.axpace/work/<이름>/<대화>)와 결과 폴더(out/) 안에서 실행되며,\n" +
			"본래 스페이스 폴더나 로컬 MCP/소켓에 접근할 수 없습니다.\n" +
			"claude/codex 스페이스는 --isolation(process, sandbox, container)으로 OS·컨테이너 격리를 추가할 수 있습니다.\n" +
			"manual이면 axpace inbox에서 승인합니다.",
		Example: `  axpace space publish artist --skill "2D 캐릭터 컨셉 아트" --tags art,character --output image/png
  axpace space publish artist --approval auto --per-day 5
  axpace space publish artist --isolation sandbox
  axpace space publish artist --isolation container --container-image axpace-sandbox:latest --container-network bridge --container-env ANTHROPIC_API_KEY`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			s := e.cfg.Find(args[0])
			if s == nil {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			if approval != "" {
				if err := config.ValidateAction(approval); err != nil {
					return err
				}
				p.Approval.Default = approval
			}
			if s.Publish != nil {
				// Keep earlier settings that weren't given now.
				old := *s.Publish
				if p.Skill == "" {
					p.Skill = old.Skill
				}
				if p.Tags == nil {
					p.Tags = old.Tags
				}
				if p.Output == nil {
					p.Output = old.Output
				}
				if p.Input == nil {
					p.Input = old.Input
				}
				if p.Examples == nil {
					p.Examples = old.Examples
				}
				if p.Approval.Default == "" {
					p.Approval.Default = old.Approval.Default
				}
				p.Approval.Rules, p.Approval.Limits = old.Approval.Rules, old.Approval.Limits
				p.Approval.Rules, p.Approval.Limits = old.Approval.Rules, old.Approval.Limits
				p.Price = old.Price
				p.Isolation = old.Isolation.Clone()
			}
			flags := cmd.Flags()
			isoChanged := flags.Changed("isolation") ||
				flags.Changed("container-runtime") ||
				flags.Changed("container-image") ||
				flags.Changed("container-network") ||
				flags.Changed("container-memory") ||
				flags.Changed("container-cpus") ||
				flags.Changed("container-env")
			if isoChanged {
				modeTarget := p.Isolation.EffectiveMode()
				if flags.Changed("isolation") {
					modeTarget = isolationMode
					if modeTarget == "" {
						modeTarget = config.IsolationProcess
					}
				}
				if modeTarget == config.IsolationProcess {
					if flags.Changed("container-runtime") || flags.Changed("container-image") ||
						flags.Changed("container-network") || flags.Changed("container-memory") ||
						flags.Changed("container-cpus") || flags.Changed("container-env") {
						return errors.New("컨테이너/네트워크 격리 옵션을 쓰려면 --isolation container(또는 --isolation sandbox)를 함께 지정하세요")
					}
					p.Isolation = nil
				} else {
					if p.Isolation == nil {
						p.Isolation = &config.Isolation{}
					}
					if flags.Changed("isolation") {
						p.Isolation.Mode = modeTarget
					}
					if flags.Changed("container-runtime") {
						p.Isolation.Runtime = containerRuntime
					}
					if flags.Changed("container-image") {
						p.Isolation.Image = containerImage
					}
					if flags.Changed("container-network") {
						p.Isolation.Network = containerNetwork
					}
					if flags.Changed("container-memory") {
						p.Isolation.Memory = containerMemory
					}
					if flags.Changed("container-cpus") {
						p.Isolation.CPUs = containerCPUs
					}
					if flags.Changed("container-env") {
						if len(containerEnv) == 1 && containerEnv[0] == "" {
							p.Isolation.PassEnv = nil
						} else {
							p.Isolation.PassEnv = append([]string(nil), containerEnv...)
						}
					}
					if err := config.ValidateIsolation(p.Isolation); err != nil {
						return err
					}
				}
			}
			if p.Approval.Default == "" {
				p.Approval.Default = config.ApproveManual
			}
			if perDay > 0 {
				p.Approval.Limits.PerPeerPerDay = perDay
			}
			if concurrent > 0 {
				p.Approval.Limits.Concurrent = concurrent
			}
			if maxInputMB > 0 {
				p.Approval.Limits.MaxInputMB = maxInputMB
			}
			if cmd.Flags().Changed("price") {
				if price < 0 {
					return errors.New("--price는 0 이상이어야 합니다")
				}
				p.Price = price
			}
			if e.cfg.IsCLIRunner(s.Runner) {
				if drv, derr := executor.ResolveDriver(s.Runner, e.cfg.CustomRunners); derr == nil {
					if !drv.Info().Caps.HasNativeRestrict && p.Isolation.EffectiveMode() == config.IsolationProcess {
						return fmt.Errorf("러너 %s는 자체 제한 모드가 없으므로 외부 공개 시 --isolation sandbox 또는 --isolation container를 지정해야 합니다", s.Runner)
					}
				}
			}
			s.Publish = &p
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			lim := p.Approval.Limits.WithDefaults()
			fmt.Fprintf(out, "공개했습니다: %s (승인: %s, 가격: %d 크레딧, 하루 %d건/허브, 동시 %d건)\n", s.Name, p.Approval.Default, p.Price, lim.PerPeerPerDay, lim.Concurrent)
			if s.Runner != config.RunnerEcho {
				fmt.Fprintf(out, "외부 요청 전용 폴더: %s\n", filepath.Join(e.home, config.WorkDir, s.Name))
			}
			if mode := p.Isolation.EffectiveMode(); mode != config.IsolationProcess {
				iso := p.Isolation.WithDefaults()
				if mode == config.IsolationContainer {
					rt := iso.Runtime
					if rt == "" {
						rt = "자동 감지"
					}
					fmt.Fprintf(out, "외부 요청 격리: container (런타임: %s, 이미지: %s, 네트워크: %s, 메모리: %s, CPU: %s)\n",
						rt, iso.Image, iso.Network, iso.Memory, iso.CPUs)
				} else {
					fmt.Fprintf(out, "외부 요청 격리: %s (네트워크: %s)\n", mode, iso.Network)
				}
				if !e.cfg.IsCLIRunner(s.Runner) {
					fmt.Fprintln(out, "참고: OS/컨테이너 격리는 로컬 CLI 러너의 외부 요청에만 적용됩니다.")
				}
			}
			if pub := effectivePublicURL(e); pub == "" {
				fmt.Fprintln(out, "공개 입구가 아직 닫혀 있습니다. 터널을 연 뒤: axpace serve --public <터널 주소>  (또는 axpace relay use <중계 주소>)")
			} else {
				fmt.Fprintf(out, "공유 링크: %s\n", pub)
			}
			return e.reloadHub(cmd.Context(), out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&p.Skill, "skill", "", "할 수 있는 일 한 줄 (카드에 들어감)")
	f.StringSliceVar(&p.Tags, "tags", nil, "찾기 쉽게 붙이는 태그, 예: art,character")
	f.StringSliceVar(&p.Output, "output", nil, "결과 형식, 예: image/png (기본 text/plain)")
	f.StringSliceVar(&p.Input, "input", nil, "받는 형식 (기본 text/plain)")
	f.StringArrayVar(&p.Examples, "example", nil, "요청 예시 (여러 번 쓸 수 있음)")
	f.StringVar(&approval, "approval", "", "승인 방식: manual(기본, inbox에서 승인), auto, deny")
	f.IntVar(&perDay, "per-day", 0, "허브 하나가 하루에 보낼 수 있는 요청 수 (기본 20)")
	f.IntVar(&concurrent, "concurrent", 0, "동시에 처리할 요청 수 (기본 2)")
	f.IntVar(&maxInputMB, "max-input-mb", 0, "요청 하나의 최대 크기 MB (기본 20)")
	f.IntVar(&price, "price", 0, "요청당 크레딧 가격 (기본 0: 무료)")
	f.StringVar(&isolationMode, "isolation", "", "외부 요청 격리 모드: process(기본), sandbox(macOS/Linux OS 샌드박스), container(Docker/Podman)")
	f.StringVar(&containerRuntime, "container-runtime", "", "컨테이너 런타임: docker 또는 podman (기본: 자동 감지)")
	f.StringVar(&containerImage, "container-image", "", "container 모드에서 실행할 이미지")
	f.StringVar(&containerNetwork, "container-network", "", "sandbox/container 네트워크: none(기본, 차단) 또는 bridge")
	f.StringVar(&containerMemory, "container-memory", "", "container 메모리 한도 (기본 2g)")
	f.StringVar(&containerCPUs, "container-cpus", "", "container CPU 한도 (기본 2)")
	f.StringArrayVar(&containerEnv, "container-env", nil, "컨테이너로 전달할 호스트 환경 변수 이름 (여러 번 지정 가능, AXPACE_* 제외)")
	return cmd
}

func newSpaceUnpublishCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unpublish <이름>",
		Short: "공개 중지 (다른 사람이 더는 요청할 수 없음)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			s := e.cfg.Find(args[0])
			if s == nil {
				return fmt.Errorf("없는 스페이스입니다: %s", args[0])
			}
			if s.Publish == nil {
				return fmt.Errorf("공개된 스페이스가 아닙니다: %s", args[0])
			}
			s.Publish = nil
			if err := config.Save(e.home, e.cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "공개를 중지했습니다: %s\n", s.Name)
			return e.reloadHub(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

// --- rate ---

func newRateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rate <task-id> good|bad",
		Short: "결과 평가 (다음에 에이전트를 찾을 때 참고됨)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadEnvWithHub(cmd)
			if err != nil {
				return err
			}
			var res struct {
				Agent  string `json:"agent"`
				Rating string `json:"rating"`
				Synced bool   `json:"synced"`
			}
			if err := e.adminDo(cmd.Context(), http.MethodPost, "/axpace/api/rate", map[string]string{"task": args[0], "rating": args[1]}, &res); err != nil {
				return err
			}
			suffix := ""
			if res.Synced {
				suffix = " (디렉터리 평판에 반영됨)"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "기록했습니다: %s → %s%s\n", res.Agent, res.Rating, suffix)
			return nil
		},
	}
}
