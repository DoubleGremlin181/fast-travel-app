//go:build !windows

// Package proc holds the small OS-specific pieces of running child processes.
package proc

import "os/exec"

// Hide is a no-op outside Windows, where child processes have no window.
func Hide(*exec.Cmd) {}
