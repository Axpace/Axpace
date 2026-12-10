//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// detach puts the process in its own session, so it keeps running when the terminal closes.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
