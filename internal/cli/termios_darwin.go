//go:build darwin

package cli

import "syscall"

// ioctl numbers for getting/setting the terminal mode on macOS.
const (
	ioctlGetTermios = syscall.TIOCGETA
	ioctlSetTermios = syscall.TIOCSETA
)
