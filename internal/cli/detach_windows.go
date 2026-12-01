//go:build windows

package cli

import (
	"os/exec"
	"syscall"
)

// detachProcess detaches the auto-started server from the console so
// closing the terminal does not send it a close event. DETACHED_PROCESS
// (0x8) is not in Go's syscall package, hence the literal.
func detachProcess(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP,
	}
}
