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
