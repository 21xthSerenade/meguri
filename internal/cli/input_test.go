package cli

import (
	"bytes"
	"os"
	"testing"
)

func readKeys(t *testing.T, input string) []Key {
	t.Helper()
	kr := NewKeyReader(bytes.NewBufferString(input))
	var out []Key
	for {
		k, err := kr.ReadKey()
		if err != nil {
			t.Fatalf("ReadKey: %v", err)
		}
		out = append(out, k)
		if k.Kind == KeyEOF {
			return out
		}
		if len(out) > 64 {
			t.Fatal("too many keys, reader did not hit EOF")
		}
	}
}

func TestKeyReaderRunes(t *testing.T) {
	keys := readKeys(t, "aé\n")
	if len(keys) != 4 { // a, é, Enter, EOF
		t.Fatalf("got %d keys: %+v", len(keys), keys)
	}
	if keys[0].Kind != KeyRune || keys[0].Rune != 'a' {
		t.Errorf("keys[0] = %+v", keys[0])
	}
	if keys[1].Kind != KeyRune || keys[1].Rune != 'é' {
		t.Errorf("keys[1] = %+v", keys[1])
	}
	if keys[2].Kind != KeyEnter {
		t.Errorf("keys[2] = %+v", keys[2])
	}
}

func TestKeyReaderArrows(t *testing.T) {
	keys := readKeys(t, "\x1b[A\x1b[B\x1b[C\x1b[D")
	want := []KeyKind{KeyUp, KeyDown, KeyRight, KeyLeft, KeyEOF}
	if len(keys) != len(want) {
		t.Fatalf("got %d keys: %+v", len(keys), keys)
	}
	for i, w := range want {
		if keys[i].Kind != w {
			t.Errorf("keys[%d] = %v, want %v", i, keys[i].Kind, w)
		}
	}
}

func TestKeyReaderModifiedArrow(t *testing.T) {
	// Ctrl+Up (ESC [ 1;5A) and SS3 Up (ESC O A) both read as Up.
	keys := readKeys(t, "\x1b[1;5A\x1bOA")
	if len(keys) != 3 || keys[0].Kind != KeyUp || keys[1].Kind != KeyUp {
		t.Errorf("got %+v", keys)
	}
}

func TestKeyReaderControlKeys(t *testing.T) {
	keys := readKeys(t, "\x7f\x03\x04\t")
	want := []KeyKind{KeyBackspace, KeyCtrlC, KeyCtrlD, KeyTab, KeyEOF}
	if len(keys) != len(want) {
		t.Fatalf("got %d keys: %+v", len(keys), keys)
	}
	for i, w := range want {
		if keys[i].Kind != w {
			t.Errorf("keys[%d] = %v, want %v", i, keys[i].Kind, w)
		}
	}
}

func TestKeyReaderLoneEscape(t *testing.T) {
	keys := readKeys(t, "\x1b")
	if len(keys) != 2 || keys[0].Kind != KeyEsc {
		t.Errorf("got %+v, want a lone Esc then EOF", keys)
	}
}

func TestIsTerminalOnPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r) {
		t.Error("IsTerminal(pipe) = true")
	}
	if _, _, err := TerminalSize(r); err == nil {
		t.Error("TerminalSize(pipe) unexpectedly succeeded")
	}
	if _, err := MakeRaw(r); err == nil {
		t.Error("MakeRaw(pipe) unexpectedly succeeded")
	}
}
