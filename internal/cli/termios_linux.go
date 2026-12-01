//go:build linux

package cli

import "syscall"

// ioctl numbers for getting/setting the terminal mode on Linux.
const (
	ioctlGetTermios = syscall.TCGETS
	ioctlSetTermios = syscall.TCSETS
)
