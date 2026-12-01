//go:build windows

package cli

import (
	"errors"
	"os"
)

// Raw terminal mode is not implemented on Windows: the menus and the
// REPL fall back to line input (type a number + Enter). Everything else
// still works.
type terminalState struct{}

// IsTerminal is always false on Windows: stdin is read line by line.
func IsTerminal(f *os.File) bool { return false }

// MakeRaw always fails on Windows.
func MakeRaw(f *os.File) (*terminalState, error) {
	return nil, errors.New("raw terminal mode is not supported on Windows")
}

// RestoreTerminal is a no-op on Windows.
func RestoreTerminal(f *os.File, st *terminalState) error { return nil }

// TerminalSize always fails on Windows; callers fall back to 80 columns.
func TerminalSize(f *os.File) (width, height int, err error) {
	return 0, 0, errors.New("terminal size is unavailable on Windows")
}
