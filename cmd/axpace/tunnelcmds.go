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
		Short: tr("Detect installed tunnel tools (cloudflared, ngrok, tailscale) and expose the public entrance", "설치된 터널 도구(cloudflared, ngrok, tailscale)를 감지해 공개 입구 열기"),
		Long: tr(
			"Opens a tunnel to the local public listener (default 127.0.0.1:7780).\nAuto-detects cloudflared -> ngrok -> tailscale on PATH and prints the command to connect your hub once a public URL appears.",
			"공개 입구 주소(기본 127.0.0.1:7780)로 연결되는 터널을 띄웁니다.\nPATH에서 cloudflared → ngrok → tailscale 순으로 자동 감지하며, 공개 URL이 출력되면 허브 연결 명령을 안내합니다.",
		),
		Example: `  axpace tunnel                         # auto-detect installed tool
  axpace tunnel --tool cloudflared      # force cloudflared
  axpace tunnel --dry-run               # print detected command only`,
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
			fmt.Fprintf(out, tr("Tunnel tool: %s\nCommand: %s\n", "터널 도구: %s\n실행 명령: %s\n"), picked, strings.Join(argv, " "))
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
					fmt.Fprintf(out, tr("\nPublic URL detected: %s\nConnect hub: axpace serve -d --public %s\n\n", "\n공개 주소 감지: %s\n허브 연결: axpace serve -d --public %s\n\n"), u, u)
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
	cmd.Flags().StringVar(&tool, "tool", "auto", tr("Tunnel tool: auto (default), cloudflared, ngrok, tailscale", "터널 도구: auto (기본), cloudflared, ngrok, tailscale"))
	cmd.Flags().StringVar(&listen, "listen", "", tr("Local public listener address to forward to (default: public.listen or 127.0.0.1:7780)", "터널이 연결할 로컬 공개 입구 주소 (기본: config의 public.listen 또는 127.0.0.1:7780)"))
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, tr("Print the detected tool and command without starting the tunnel", "터널을 띄우지 않고 감지 결과와 명령어만 출력"))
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
		return "", errors.New(tr("no tunnel tool found. Install cloudflared, ngrok, or tailscale (e.g. brew install cloudflared)", "설치된 터널 도구가 없습니다. cloudflared, ngrok, tailscale 중 하나를 설치하세요 (예: brew install cloudflared)"))
	case "cloudflared", "ngrok", "tailscale":
		if _, err := lookPath(want); err != nil {
			return "", fmt.Errorf(tr("%s is not installed (not found on PATH)", "%s가 설치되어 있지 않습니다 (PATH에서 찾을 수 없음)"), want)
		}
		return want, nil
	default:
		return "", fmt.Errorf(tr("unknown tunnel tool %q (auto, cloudflared, ngrok, tailscale)", "알 수 없는 터널 도구 %q (auto, cloudflared, ngrok, tailscale)"), want)
	}
}

func tunnelArgs(tool, listen string) ([]string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, fmt.Errorf(tr("invalid listen address %q (e.g. 127.0.0.1:7780): %w", "잘못된 listen 주소 %q (예: 127.0.0.1:7780): %w"), listen, err)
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
		return nil, fmt.Errorf(tr("unsupported tunnel tool: %s", "지원하지 않는 터널 도구: %s"), tool)
	}
}

func extractTunnelURL(line string) string {
	return tunnelURLRe.FindString(line)
}
