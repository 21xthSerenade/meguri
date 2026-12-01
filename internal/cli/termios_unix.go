//go:build unix

package cli

import (
	"os"
	"syscall"
	"unsafe"
)

// terminalState is a saved terminal mode, restored on exit.
type terminalState struct {
	old syscall.Termios
}

// IsTerminal reports whether f is a terminal (an ioctl that only
// terminals answer).
func IsTerminal(f *os.File) bool {
	var old syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(),
		uintptr(ioctlGetTermios), uintptr(unsafe.Pointer(&old)))
	return errno == 0
}

// MakeRaw puts the terminal into raw mode: input arrives byte by byte
// with no echo and no line buffering, and Ctrl+C arrives as a byte
// (0x03) instead of a signal, so the REPL controls it. It returns the
// previous mode for RestoreTerminal. Output processing stays on, so
// printing "\n" still moves to the next line.
func MakeRaw(f *os.File) (*terminalState, error) {
	fd := f.Fd()
	var old syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd,
		uintptr(ioctlGetTermios), uintptr(unsafe.Pointer(&old))); errno != 0 {
		return nil, errno
	}
	raw := old
	raw.Iflag &^= syscall.IXON | syscall.ICRNL | syscall.BRKINT | syscall.INPCK | syscall.ISTRIP
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.PARENB | syscall.CSIZE
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd,
		uintptr(ioctlSetTermios), uintptr(unsafe.Pointer(&raw))); errno != 0 {
		return nil, errno
	}
	return &terminalState{old: old}, nil
}

// RestoreTerminal puts the terminal back the way MakeRaw found it.
func RestoreTerminal(f *os.File, st *terminalState) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(),
		uintptr(ioctlSetTermios), uintptr(unsafe.Pointer(&st.old)))
	if errno != 0 {
		return errno
	}
	return nil
}

// winsize is the kernel's terminal size struct (TIOCGWINSZ): rows,
// columns, and pixel size. The stdlib syscall package has no Winsize
// type, so it is defined here with the kernel layout.
type winsize struct {
	Row, Col, Xpixel, Ypixel uint16
}

// TerminalSize returns the terminal width and height in characters.
func TerminalSize(f *os.File) (width, height int, err error) {
	var ws winsize
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(),
		uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return 0, 0, errno
	}
	return int(ws.Col), int(ws.Row), nil
}
