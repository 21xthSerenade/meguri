package chat

import (
	"bytes"
	"compress/flate"
	"testing"
)

// buildPDF wraps content-stream bodies in a minimal PDF: one object
// per stream, flate-compressed when asked.
func buildPDF(t *testing.T, streams [][]byte, flateEncode bool) []byte {
	t.Helper()
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	for _, body := range streams {
		raw := body
		filter := ""
		if flateEncode {
			var buf bytes.Buffer
			w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
			_, _ = w.Write(body)
			_ = w.Close()
			raw = buf.Bytes()
			filter = " /Filter /FlateDecode"
		}
		out.WriteString("1 0 obj\n<< /Length " + itoa(len(raw)) + filter + " >>\nstream\n")
		out.Write(raw)
		out.WriteString("\nendstream\nendobj\n")
	}
	out.WriteString("%%EOF\n")
	return out.Bytes()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestExtractPDFTextPlain(t *testing.T) {
	pdf := buildPDF(t, [][]byte{
		[]byte("BT /F1 12 Tf 72 720 Td (Hello )Tj (world)Tj ET"),
	}, false)
	got := extractPDFText(pdf)
	if got != "Hello world" {
		t.Fatalf("got %q, want %q", got, "Hello world")
	}
}

func TestExtractPDFTextTJArray(t *testing.T) {
	pdf := buildPDF(t, [][]byte{
		[]byte("BT [(Hel) -200 (lo) ( world)]TJ ET"),
	}, false)
	got := extractPDFText(pdf)
	// Fragments join directly; the -200 adjustment is a word gap.
	if got != "Hel lo world" {
		t.Fatalf("got %q, want %q", got, "Hel lo world")
	}
}

func TestExtractPDFTextFlate(t *testing.T) {
	pdf := buildPDF(t, [][]byte{
		[]byte("BT (Compressed )Tj (text here)Tj ET"),
	}, true)
	got := extractPDFText(pdf)
	if got != "Compressed text here" {
		t.Fatalf("got %q, want %q", got, "Compressed text here")
	}
}

func TestExtractPDFTextEscapes(t *testing.T) {
	pdf := buildPDF(t, [][]byte{
		[]byte(`BT (a \(paren\) and \\ backslash)Tj ET`),
	}, false)
	got := extractPDFText(pdf)
	if got != `a (paren) and \ backslash` {
		t.Fatalf("got %q", got)
	}
}

func TestExtractPDFTextNoText(t *testing.T) {
	// A PDF with no content stream at all: nothing to extract.
	pdf := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	if got := extractPDFText(pdf); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	// A stream with no BT operator (e.g. an image XObject) is skipped.
	pdf = buildPDF(t, [][]byte{
		[]byte("\x89PNG\r\n\x1a\n(fake binary with (Tj) inside)"),
	}, false)
	if got := extractPDFText(pdf); got != "" {
		t.Fatalf("got %q, want empty (non-content stream skipped)", got)
	}
}
