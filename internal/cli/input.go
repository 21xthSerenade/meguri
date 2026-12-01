// Key input for the terminal UI: arrow keys, escape sequences and
// control keys, read one key at a time from a byte stream.
//
// The parser works on any byte stream — a terminal in raw mode or a pipe
// (scripted input). Raw mode itself lives in termios_*.go: it only
// changes *when* bytes arrive (immediately instead of after Enter), never
// what the parser sees.
package cli

import (
	"bufio"
	"io"
	"time"
	"unicode/utf8"
)

// KeyKind is what a key press means.
type KeyKind int

const (
	KeyRune KeyKind = iota // a printable character (Key.Rune)
	KeyEnter
	KeyBackspace
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyEsc   // a lone Escape press
	KeyCtrlC // Ctrl+C (0x03)
	KeyCtrlD // Ctrl+D (0x04)
	KeyTab   // Tab (0x09)
	KeyEOF   // end of input
	KeyOther // something recognised but uninteresting (e.g. Home)
)

// Key is one key press.
type Key struct {
	Kind KeyKind
	Rune rune // only for KeyRune
}

// escWait is how long to wait for more bytes after an Escape before
// deciding it was a lone Esc press rather than the start of a sequence.
const escWait = 60 * time.Millisecond

type byteResult struct {
	b   byte
	err error
}

// KeyReader turns a byte stream into keys. It reads ahead in a goroutine
// so a lone Escape can be told apart from an escape sequence with a
// short timeout, and so reads never block the caller forever.
type KeyReader struct {
	ch chan byteResult
}

// NewKeyReader wraps rd (usually os.Stdin) in a KeyReader.
func NewKeyReader(rd io.Reader) *KeyReader {
	k := &KeyReader{ch: make(chan byteResult, 256)}
	go func() {
		br := bufio.NewReader(rd)
		defer close(k.ch) // closed after the final (error) result, so
		// later reads return EOF at once instead of blocking
		for {
			b, err := br.ReadByte()
			k.ch <- byteResult{b: b, err: err}
			if err != nil {
				return
			}
		}
	}()
	return k
}

// nextByte blocks for the next byte.
func (k *KeyReader) nextByte() (byte, error) {
	res, ok := <-k.ch
	if !ok {
		return 0, io.EOF
	}
	return res.b, res.err
}

// nextByteTimeout waits up to d for the next byte.
func (k *KeyReader) nextByteTimeout(d time.Duration) (byte, bool) {
	select {
	case res, ok := <-k.ch:
		if !ok || res.err != nil {
			return 0, false
		}
		return res.b, true
	case <-time.After(d):
		return 0, false
	}
}

// ReadKey reads one key press.
func (k *KeyReader) ReadKey() (Key, error) {
	b, err := k.nextByte()
	if err != nil {
		return Key{Kind: KeyEOF}, nil
	}
	switch b {
	case 0x03:
		return Key{Kind: KeyCtrlC}, nil
	case 0x04:
		return Key{Kind: KeyCtrlD}, nil
	case '\r', '\n':
		return Key{Kind: KeyEnter}, nil
	case 0x7f, 0x08:
		return Key{Kind: KeyBackspace}, nil
	case '\t':
		return Key{Kind: KeyTab}, nil
	case 0x1b:
		return k.readEscape()
	}
	if b < 0x80 {
		return Key{Kind: KeyRune, Rune: rune(b)}, nil
	}
	// Multi-byte UTF-8 rune: read the continuation bytes.
	n := 1
	switch {
	case b >= 0xf0:
		n = 4
	case b >= 0xe0:
		n = 3
	case b >= 0xc0:
		n = 2
	}
	buf := []byte{b}
	for i := 1; i < n; i++ {
		cb, err := k.nextByte()
		if err != nil {
			break
		}
		buf = append(buf, cb)
	}
	r, _ := utf8.DecodeRune(buf)
	return Key{Kind: KeyRune, Rune: r}, nil
}

// readEscape is called after an Escape byte: it decides between a lone
// Esc press and an escape sequence (CSI "ESC [" or SS3 "ESC O").
func (k *KeyReader) readEscape() (Key, error) {
	b, ok := k.nextByteTimeout(escWait)
	if !ok {
		return Key{Kind: KeyEsc}, nil
	}
	switch b {
	case '[', 'O':
		return k.readCSI()
	default:
		// Alt+key: treat as the key itself.
		return Key{Kind: KeyRune, Rune: rune(b)}, nil
	}
}

// readCSI reads the rest of a CSI/SS3 sequence and returns the arrow
// key it names. Parameter bytes (digits, ';') are skipped, so
// modified arrows like ESC [ 1;5A still read as Up.
func (k *KeyReader) readCSI() (Key, error) {
	for {
		b, ok := k.nextByteTimeout(escWait)
		if !ok {
			return Key{Kind: KeyOther}, nil
		}
		switch b {
		case 'A':
			return Key{Kind: KeyUp}, nil
		case 'B':
			return Key{Kind: KeyDown}, nil
		case 'C':
			return Key{Kind: KeyRight}, nil
		case 'D':
			return Key{Kind: KeyLeft}, nil
		case 'H', 'F', '~':
			return Key{Kind: KeyOther}, nil
		default:
			// Parameter/intermediate byte: keep reading.
			continue
		}
	}
}
