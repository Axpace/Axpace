package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
)

var tunnelURLRe = regexp.MustCompile(`https://[a-zA-Z0-9._-]+(?:\.trycloudflare\.com|\.ngrok(?:-free)?\.app|\.ngrok\.io|\.ts\.net)`)

func newTunnelCmd() *cobra.Command {
	var (
		tool   string
		listen string
		dryRun bool
	)
	cmd := &cobra.Command{
		Use:   "tunnel",
		Short: "설치된 터널 도구(cloudflared, ngrok, tailscale)를 감지해 공개 입구 열기",
		Long: "공개 입구 주소(기본 127.0.0.1:7780)로 연결되는 터널을 띄웁니다.\n" +
			"PATH에서 cloudflared → ngrok → tailscale 순으로 자동 감지하며, 공개 URL이 출력되면 허브 연결 명령을 안내합니다.",
		Example: `  axpace tunnel                         # 설치된 도구 자동 감지
  axpace tunnel --tool cloudflared      # cloudflared 지정
  axpace tunnel --dry-run               # 실행할 명령만 출력`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if listen == "" {
				if e, err := loadEnv(); err == nil && e.cfg.Public.Listen != "" {
					listen = e.cfg.Public.Listen
				}
			}
			if listen == "" {
				listen = config.DefaultPublicListen
			}
			picked, err := detectTunnelTool(tool, exec.LookPath)
			if err != nil {
				return err
			}
			argv, err := tunnelArgs(picked, listen)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "터널 도구: %s\n실행 명령: %s\n", picked, strings.Join(argv, " "))
			if dryRun {
				return nil
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			c := exec.CommandContext(ctx, argv[0], argv[1:]...)
			stdout, err := c.StdoutPipe()
			if err != nil {
				return err
			}
			stderr, err := c.StderrPipe()
			if err != nil {
				return err
			}
			if err := c.Start(); err != nil {
				return err
			}
			announced := make(chan string, 1)
			scan := func(r io.Reader, dst io.Writer) {
				sc := bufio.NewScanner(r)
				for sc.Scan() {
					line := sc.Text()
					fmt.Fprintln(dst, line)
					if u := extractTunnelURL(line); u != "" {
						select {
						case announced <- u:
						default:
						}
					}
				}
			}
			go scan(stdout, out)
			go scan(stderr, cmd.ErrOrStderr())
			go func() {
				select {
				case u := <-announced:
					fmt.Fprintf(out, "\n공개 주소 감지: %s\n허브 연결: axpace serve -d --public %s\n\n", u, u)
				case <-ctx.Done():
				}
			}()
			err = c.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
	cmd.Flags().StringVar(&tool, "tool", "auto", "터널 도구: auto (기본), cloudflared, ngrok, tailscale")
	cmd.Flags().StringVar(&listen, "listen", "", "터널이 연결할 로컬 공개 입구 주소 (기본: config의 public.listen 또는 127.0.0.1:7780)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "터널을 띄우지 않고 감지 결과와 명령어만 출력")
	return cmd
}

func detectTunnelTool(want string, lookPath func(string) (string, error)) (string, error) {
	switch want {
	case "", "auto":
		for _, candidate := range []string{"cloudflared", "ngrok", "tailscale"} {
			if _, err := lookPath(candidate); err == nil {
				return candidate, nil
			}
		}
		return "", errors.New("설치된 터널 도구가 없습니다. cloudflared, ngrok, tailscale 중 하나를 설치하세요 (예: brew install cloudflared)")
	case "cloudflared", "ngrok", "tailscale":
		if _, err := lookPath(want); err != nil {
			return "", fmt.Errorf("%s가 설치되어 있지 않습니다 (PATH에서 찾을 수 없음)", want)
		}
		return want, nil
	default:
		return "", fmt.Errorf("알 수 없는 터널 도구 %q (auto, cloudflared, ngrok, tailscale)", want)
	}
}

func tunnelArgs(tool, listen string) ([]string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, fmt.Errorf("잘못된 listen 주소 %q (예: 127.0.0.1:7780): %w", listen, err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	target := "http://" + net.JoinHostPort(host, port)
	switch tool {
	case "cloudflared":
		return []string{"cloudflared", "tunnel", "--url", target}, nil
	case "ngrok":
		return []string{"ngrok", "http", target}, nil
	case "tailscale":
		return []string{"tailscale", "funnel", port}, nil
	default:
		return nil, fmt.Errorf("지원하지 않는 터널 도구: %s", tool)
	}
}

func extractTunnelURL(line string) string {
	return tunnelURLRe.FindString(line)
}
