//go:build !windows

// Package proc holds the small OS-specific pieces of running child processes.
package proc

import (
	"os/exec"
	"syscall"
)

// Hide is a no-op outside Windows, where child processes have no window.
func Hide(*exec.Cmd) {}

// Detach lets a child outlive this process by giving it its own session.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
