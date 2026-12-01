//go:build unix

package cli

import (
	"os/exec"
	"syscall"
)

// detachProcess puts the auto-started server in its own session so it
// has no controlling terminal: when the terminal (or the menu that
// started it) exits, the kernel's SIGHUP to the terminal's foreground
// process group must not take the server down with it.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
