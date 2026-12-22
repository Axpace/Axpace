package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/hub"
)

// HubLogFile is where a background hub writes its output, inside <home>/logs.
const HubLogFile = "hub.log"

// hubRunning reports whether a hub answers on the socket.
func (e *env) hubRunning(ctx context.Context) bool {
	var info hub.HubInfo
	return hub.Admin(ctx, e.socket, "/axpace/api/hub", &info) == nil
}

// startDaemon starts `axpace serve` in the background, detached from this terminal, like herdr's
// server: closing the terminal doesn't stop it. extra are flags passed to serve. It returns once
// the hub answers.
func (e *env) startDaemon(ctx context.Context, extra ...string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	logDir := filepath.Join(e.home, config.LogDir)
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(logDir, HubLogFile)
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	fmt.Fprintf(logf, tr("\n--- %s background hub started ---\n", "\n--- %s 백그라운드 허브 시작 ---\n"), time.Now().Format(time.RFC3339))

	args := append([]string{"serve", "--socket", e.socket}, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Stdin = nil
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.Dir = e.home
	cmd.Env = append(os.Environ(), "AXPACE_HOME="+e.home)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf(tr("hub exited immediately (%v). Log: %s\n%s", "허브가 바로 종료되었습니다 (%v). 로그: %s\n%s"), err, logPath, tail(logPath, 5))
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if e.hubRunning(ctx) {
			return nil
		}
	}
	return fmt.Errorf(tr("hub did not respond within 15s. Log: %s", "허브가 15초 안에 응답하지 않았습니다. 로그: %s"), logPath)
}

// ensureHub starts the hub in the background if it isn't running, so commands just work.
func (e *env) ensureHub(ctx context.Context, out io.Writer) error {
	if e.hubRunning(ctx) {
		return nil
	}
	if err := e.startDaemon(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, tr("Hub was stopped, so started it in the background (stop with: axpace stop)", "허브가 꺼져 있어서 백그라운드로 켰습니다 (끄기: axpace stop)"))
	return nil
}

// stopHub asks the running hub to shut down and waits until it is gone.
func (e *env) stopHub(ctx context.Context) (bool, error) {
	if !e.hubRunning(ctx) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hub.InternalBase+"/axpace/api/shutdown", nil)
	if err != nil {
		return false, err
	}
	resp, err := hub.SocketHTTPClient(e.socket).Do(req)
	if err != nil {
		return false, hubDown(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf(tr("hub rejected shutdown request: %s", "허브가 종료 요청을 거절했습니다: %s"), resp.Status)
	}
	for e.hubRunning(ctx) {
		select {
		case <-ctx.Done():
			return true, errors.New(tr("hub did not stop within 20s", "허브가 20초 안에 멈추지 않았습니다"))
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true, nil
}

func newStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: tr("Stop the running hub", "실행 중인 허브 끄기"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			stopped, err := e.stopHub(cmd.Context())
			if err != nil {
				return err
			}
			if stopped {
				fmt.Fprintln(cmd.OutOrStdout(), tr("Hub stopped.", "허브를 껐습니다."))
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), tr("Hub is not running.", "허브가 실행 중이 아닙니다."))
			}
			return nil
		},
	}
}

func newRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: tr("Stop and restart the hub in the background", "허브를 껐다가 백그라운드로 다시 켜기"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			if _, err := e.stopHub(cmd.Context()); err != nil {
				return err
			}
			if err := e.startDaemon(cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Restarted hub in the background: %s\n", "허브를 백그라운드로 다시 켰습니다: %s\n"), e.socket)
			return nil
		},
	}
}

// tail returns the last n lines of a file, for error messages.
func tail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := splitLines(string(b))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := ""
	for _, l := range lines {
		out += "  " + l + "\n"
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// reloadHub tells a running hub to pick up the agents in config.yaml, like herdr shows a new pane
// right away. A stopped hub reads the file when it starts, so there is nothing to do.
func (e *env) reloadHub(ctx context.Context, out io.Writer) error {
	if !e.hubRunning(ctx) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hub.InternalBase+"/axpace/api/reload", nil)
	if err != nil {
		return err
	}
	resp, err := hub.SocketHTTPClient(e.socket).Do(req)
	if err != nil {
		return hubDown(err)
	}
	defer resp.Body.Close()
	var ch hub.Changes
	if resp.StatusCode != http.StatusOK {
		var m struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return fmt.Errorf(tr("hub failed to reload config: %s %s (try `axpace restart`)", "허브가 목록을 다시 읽지 못했습니다: %s %s (axpace restart로 다시 켜 보세요)"), resp.Status, m.Error)
	}
	if err := json.NewDecoder(resp.Body).Decode(&ch); err != nil {
		return err
	}
	fmt.Fprintln(out, tr("Reloaded into the running hub.", "실행 중인 허브에 바로 반영했습니다."))
	for name, msg := range ch.Failed {
		fmt.Fprintf(out, tr("  %s: failed to start: %s\n", "  %s: 시작하지 못했습니다: %s\n"), name, msg)
	}
	if len(ch.Failed) > 0 {
		return errors.New(tr("some agents could not be reloaded", "일부 에이전트를 반영하지 못했습니다"))
	}
	return nil
}
