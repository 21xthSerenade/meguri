// Package chat is the thin chat-persistence service (Gap 5): chats,
// messages and attachments over internal/db, plus the attachment
// context the /v1 send path includes in a chat request.
//
// Rules enforced here, not in the API layer:
//   - Incognito chats are NEVER persisted (CreateChat refuses them;
//     the UI keeps them in memory only).
//   - Attachment files live under <data>/attachments/<chat-id>/,
//     never in the repo.
//   - PDF text extraction is best-effort pure Go (no new dependency);
//     when nothing can be extracted the caller gets the honest
//     fallback string, never invented text.
package chat

import (
	"bytes"
	"compress/flate"
	"io"
	"strconv"
	"strings"
)

// extractPDFText pulls readable text out of a PDF: every content
// stream (flate-decoded when /FlateDecode is set, raw otherwise) is
// scanned for the Tj / TJ text-showing operators. Streams that do
// not look like content (no BT operator) are skipped, so object and
// xref streams do not leak binary garbage into the result. Returns
// "" when no text was found; the caller turns that into the honest
// fallback message.
func extractPDFText(data []byte) string {
	var out strings.Builder
	// Cap the work: a hostile PDF can hide megabytes of streams.
	const maxStreams = 200
	streams := 0
	for i := 0; i < len(data) && streams < maxStreams; {
		idx := bytes.Index(data[i:], []byte("stream"))
		if idx < 0 {
			break
		}
		start := i + idx + len("stream")
		// "stream" must be followed by CRLF or LF (PDF spec); the
		// word "stream" inside other data is not a stream start.
		if start < len(data) && data[start] == '\r' {
			start++
		}
		if start < len(data) && data[start] == '\n' {
			start++
		} else if start < len(data) && data[start] == '\r' {
			start++
		} else {
			// Not a real stream keyword: skip past this occurrence.
			i = start
			continue
		}
		end := bytes.Index(data[start:], []byte("endstream"))
		if end < 0 {
			break
		}
		raw := data[start : start+end]
		// The stream dictionary sits just before "stream": look for
		// /FlateDecode in the previous 2 KB.
		dictStart := i + idx - 2048
		if dictStart < 0 {
			dictStart = 0
		}
		dict := data[dictStart : i+idx]
		content := raw
		if bytes.Contains(dict, []byte("/FlateDecode")) {
			if decoded, err := flateDecode(raw); err == nil {
				content = decoded
			} else {
				// Undecodable flate stream: skip it rather than
				// guessing at the raw bytes.
				i = start + end
				continue
			}
		}
		streams++
		if bytes.Contains(content, []byte("BT")) {
			extractTextOperators(content, &out)
		}
		i = start + end
	}
	return strings.TrimSpace(out.String())
}

func flateDecode(raw []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(raw))
	defer r.Close()
	// A single content stream is small; 8 MB is a generous cap.
	return io.ReadAll(io.LimitReader(r, 8<<20))
}

// extractTextOperators scans one decoded content stream for Tj and
// TJ and appends the shown strings. Literal strings handle PDF
// escapes (\n \r \t \b \f \( \) \\ and octal \ddd) and nested
// parens; TJ arrays join their strings, inserting a space where a
// large negative adjustment separates words.
func extractTextOperators(content []byte, out *strings.Builder) {
	i := 0
	needSep := false
	emit := func(s string) {
		if s == "" {
			return
		}
		if needSep && out.Len() > 0 {
			last := out.String()
			if c := last[len(last)-1]; c != ' ' && c != '\n' && c != '\t' {
				out.WriteByte(' ')
			}
		}
		out.WriteString(s)
		needSep = true
	}
	for i < len(content) {
		c := content[i]
		switch {
		case c == '(':
			s, next := parseLiteralString(content, i)
			if next < 0 {
				i++
				continue
			}
			i = next
			// Skip whitespace, then expect Tj.
			j := i
			for j < len(content) && isPDFSpace(content[j]) {
				j++
			}
			if j+1 < len(content) && content[j] == 'T' && content[j+1] == 'j' {
				emit(s)
				i = j + 2
			}
		case c == '[':
			strs, next := parseTJArray(content, i)
			if next < 0 {
				i++
				continue
			}
			i = next
			j := i
			for j < len(content) && isPDFSpace(content[j]) {
				j++
			}
			if j+1 < len(content) && content[j] == 'T' && content[j+1] == 'J' {
				// Inside one TJ array the fragments join directly;
				// an empty-string marker is a word gap from a large
				// negative adjustment.
				var joined strings.Builder
				for _, s := range strs {
					if s == "" {
						joined.WriteByte(' ')
					} else {
						joined.WriteString(s)
					}
				}
				emit(strings.TrimSpace(joined.String()))
				i = j + 2
			}
		default:
			i++
		}
	}
}

func isPDFSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == 0
}

// parseLiteralString parses a PDF literal string starting at the '('
// at pos. Returns the decoded string and the index just past the
// closing ')', or ("", -1) when unterminated.
func parseLiteralString(b []byte, pos int) (string, int) {
	var sb strings.Builder
	depth := 0
	i := pos
	for i < len(b) {
		c := b[i]
		switch c {
		case '(':
			depth++
			if depth > 1 {
				sb.WriteByte(c)
			}
			i++
		case ')':
			depth--
			if depth == 0 {
				return sb.String(), i + 1
			}
			sb.WriteByte(c)
			i++
		case '\\':
			if i+1 >= len(b) {
				return "", -1
			}
			n := b[i+1]
			switch n {
			case 'n':
				sb.WriteByte('\n')
				i += 2
			case 'r':
				sb.WriteByte('\r')
				i += 2
			case 't':
				sb.WriteByte('\t')
				i += 2
			case 'b':
				sb.WriteByte('\b')
				i += 2
			case 'f':
				sb.WriteByte('\f')
				i += 2
			case '(', ')', '\\':
				sb.WriteByte(n)
				i += 2
			case '\n':
				i += 2 // line continuation
			case '\r':
				i += 2
				if i < len(b) && b[i] == '\n' {
					i++
				}
			default:
				if n >= '0' && n <= '7' {
					// Octal escape: up to 3 digits.
					j := i + 1
					val := 0
					for j < len(b) && j < i+4 && b[j] >= '0' && b[j] <= '7' {
						val = val*8 + int(b[j]-'0')
						j++
					}
					sb.WriteByte(byte(val))
					i = j
				} else {
					// Unknown escape: the character itself.
					sb.WriteByte(n)
					i += 2
				}
			}
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return "", -1
}

// parseTJArray parses a TJ array starting at the '[' at pos and
// returns its string elements (in order) and the index just past the
// closing ']'. Numbers are dropped except that a large negative
// adjustment inserts a "" marker the caller renders as a word space;
// here it is represented by emitting the strings with a space
// separator handled by the caller via a sentinel empty string.
func parseTJArray(b []byte, pos int) ([]string, int) {
	var strs []string
	i := pos + 1
	for i < len(b) {
		c := b[i]
		switch {
		case c == ']':
			return strs, i + 1
		case c == '(':
			s, next := parseLiteralString(b, i)
			if next < 0 {
				return strs, -1
			}
			strs = append(strs, s)
			i = next
		case c == '-' || (c >= '0' && c <= '9') || c == '.' || c == '+':
			// A number: parse it; a large negative adjustment
			// (word gap) becomes a separator marker.
			j := i
			for j < len(b) && (b[j] == '-' || b[j] == '+' || b[j] == '.' || (b[j] >= '0' && b[j] <= '9')) {
				j++
			}
			if v, err := strconv.ParseFloat(string(b[i:j]), 64); err == nil && v <= -100 {
				strs = append(strs, "")
			}
			i = j
		default:
			i++
		}
	}
	return strs, -1
}
