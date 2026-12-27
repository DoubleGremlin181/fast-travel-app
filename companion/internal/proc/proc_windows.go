// Package proc holds the small OS-specific pieces of running child processes.
package proc

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW: the child gets no console at all.
const createNoWindow = 0x08000000

// Hide keeps a console child process (powershell, reg, es) from flashing a
// window. The companion is built as a GUI program on Windows, so without this
// every search would pop a console.
func Hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// Detach lets a child outlive this process: its own process group, no console.
func Detach(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
	}
}
