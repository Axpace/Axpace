package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/axpace/axpace/internal/config"
)

const (
	launchdLabel = "dev.axpace.hub"
	systemdUnit  = "axpace.service"
)

func newAutostartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "autostart",
		Short: tr("Manage hub auto-start on login (macOS launchd, Linux systemd)", "로그인 시 허브 자동 시작 관리 (macOS launchd · Linux systemd)"),
	}
	cmd.AddCommand(newAutostartInstallCmd(), newAutostartUninstallCmd(), newAutostartStatusCmd())
	return cmd
}

func newAutostartInstallCmd() *cobra.Command {
	var noLoad bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: tr("Register the hub to start automatically on login", "로그인 시 허브가 자동으로 켜지도록 등록"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadEnv()
			if err != nil {
				return err
			}
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			if real, err := filepath.EvalSymlinks(bin); err == nil {
				bin = real
			}
			userHome, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			logPath := filepath.Join(e.home, config.LogDir, HubLogFile)
			if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
				return err
			}
			svcPath, content, err := autostartServiceSpec(runtime.GOOS, userHome, bin, e.home, logPath)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(svcPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(svcPath, []byte(content), 0o644); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, tr("Saved auto-start config: %s\n", "자동 시작 설정을 저장했습니다: %s\n"), svcPath)
			if noLoad {
				return nil
			}
			if err := loadAutostart(runtime.GOOS, svcPath); err != nil {
				return fmt.Errorf(tr("service file written, but failed to enable: %w", "서비스 등록은 완료했지만 활성화에 실패했습니다: %w"), err)
			}
			fmt.Fprintln(out, tr("Enabled auto-start on login.", "로그인 자동 시작을 활성화했습니다."))
			return nil
		},
	}
	cmd.Flags().BoolVar(&noLoad, "no-load", false, tr("Write config file only without enabling launchctl/systemctl", "설정 파일만 만들고 launchctl/systemctl 활성화는 건너뜀"))
	return cmd
}

func newAutostartUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: tr("Remove auto-start on login", "로그인 자동 시작 해제"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			userHome, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			svcPath, err := autostartServicePath(runtime.GOOS, userHome)
			if err != nil {
				return err
			}
			if _, err := os.Stat(svcPath); errors.Is(err, os.ErrNotExist) {
				fmt.Fprintln(cmd.OutOrStdout(), tr("No auto-start configuration found.", "등록된 자동 시작 설정이 없습니다."))
				return nil
			}
			_ = unloadAutostart(runtime.GOOS, svcPath)
			if err := os.Remove(svcPath); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), tr("Removed auto-start config: %s\n", "자동 시작 설정을 삭제했습니다: %s\n"), svcPath)
			return nil
		},
	}
}

func newAutostartStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: tr("Check auto-start registration status", "자동 시작 등록 상태 확인"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			userHome, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			svcPath, err := autostartServicePath(runtime.GOOS, userHome)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if _, err := os.Stat(svcPath); errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(out, tr("Auto-start: not installed (%s)\n", "자동 시작: 미등록 (%s)\n"), svcPath)
			} else if err != nil {
				return err
			} else {
				fmt.Fprintf(out, tr("Auto-start: installed (%s)\n", "자동 시작: 등록됨 (%s)\n"), svcPath)
			}
			if e, err := loadEnv(); err == nil {
				if e.hubRunning(cmd.Context()) {
					fmt.Fprintf(out, tr("Hub status: running (%s)\n", "허브 상태: 실행 중 (%s)\n"), e.socket)
				} else {
					fmt.Fprintln(out, tr("Hub status: stopped", "허브 상태: 중지됨"))
				}
			}
			return nil
		},
	}
}

func autostartServicePath(goos, userHome string) (string, error) {
	switch goos {
	case "darwin":
		return filepath.Join(userHome, "Library", "LaunchAgents", launchdLabel+".plist"), nil
	case "linux":
		return filepath.Join(userHome, ".config", "systemd", "user", systemdUnit), nil
	default:
		return "", fmt.Errorf(tr("auto-start is not yet supported on %s (macOS and Linux supported)", "%s 환경은 아직 자동 시작을 지원하지 않습니다 (macOS, Linux 지원)"), goos)
	}
}

func autostartServiceSpec(goos, userHome, bin, axpaceHome, logPath string) (path, content string, err error) {
	path, err = autostartServicePath(goos, userHome)
	if err != nil {
		return "", "", err
	}
	switch goos {
	case "darwin":
		return path, renderLaunchdPlist(bin, axpaceHome, logPath), nil
	case "linux":
		return path, renderSystemdUnit(bin, axpaceHome), nil
	default:
		return "", "", fmt.Errorf(tr("unsupported OS: %s", "지원하지 않는 OS: %s"), goos)
	}
}

func renderLaunchdPlist(bin, axpaceHome, logPath string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>AXPACE_HOME</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, launchdLabel, esc(bin), esc(axpaceHome), esc(logPath), esc(logPath))
}

func renderSystemdUnit(bin, axpaceHome string) string {
	return fmt.Sprintf(`[Unit]
Description=Axpace Local Hub
After=network-online.target

[Service]
Type=simple
Environment="AXPACE_HOME=%s"
ExecStart=%q serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, axpaceHome, bin)
}

func loadAutostart(goos, svcPath string) error {
	switch goos {
	case "darwin":
		_ = exec.Command("launchctl", "unload", svcPath).Run()
		return exec.Command("launchctl", "load", "-w", svcPath).Run()
	case "linux":
		if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
			return err
		}
		return exec.Command("systemctl", "--user", "enable", "--now", systemdUnit).Run()
	default:
		return fmt.Errorf(tr("unsupported OS: %s", "지원하지 않는 OS: %s"), goos)
	}
}

func unloadAutostart(goos, svcPath string) error {
	switch goos {
	case "darwin":
		return exec.Command("launchctl", "unload", "-w", svcPath).Run()
	case "linux":
		return exec.Command("systemctl", "--user", "disable", "--now", systemdUnit).Run()
	default:
		return nil
	}
}
