// Chat history: every message of every Terminal Chat session is
// written to data/meguri-chats.jsonl the moment it happens
// (write-through), so a crash or a closed terminal loses nothing. On
// entering chat, the last session can be resumed from this file.
//
// The file is local-only, next to meguri-state.json (both gitignored),
// and is never sent anywhere.
package cli

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/21xthSerenade/meguri/internal/provider"
)

// HistoryPath is where chat history lives, relative to the working
// directory (same folder as the server state file).
const HistoryPath = "data/meguri-chats.jsonl"

// Record is one line of the history file.
type Record struct {
	Session string    `json:"session"`
	Time    time.Time `json:"ts"`
	Role    string    `json:"role"` // "user" or "assistant"
	Model   string    `json:"model"`
	Content string    `json:"content"`
	// Usage and Cost are set on assistant records only.
	Usage *Usage  `json:"usage,omitempty"`
	Cost  float64 `json:"cost_usd,omitempty"`
}

// Session is one chat session rebuilt from the history file.
type Session struct {
	ID string
	// Started is the time of the session's first message.
	Started time.Time
	// Messages are the session's turns in order, for sending back to
	// the server as context when resuming.
	Messages []provider.Message
	// Tokens and Cost are the session's totals so far, so a resumed
	// session's footer continues where it left off.
	Tokens int
	Cost   float64
	// Count is the number of messages in the session.
	Count int
}

// NewSessionID makes a unique session id from the current time. The
// random suffix matters: a /reset within the same second as the session
// start must not reuse the id, or the old messages would come back on
// resume (LastSession groups by id).
func NewSessionID(now time.Time) string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return now.Format("20060102-150405") + fmt.Sprintf("-%d", now.Nanosecond())
	}
	return now.Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// History is a JSONL history file.
type History struct {
	Path string
	now  func() time.Time // tests override this; defaults to time.Now
}

// NewHistory opens the history file at path.
func NewHistory(path string) *History {
	return &History{Path: path, now: time.Now}
}

// Append writes one record immediately. The file is opened, written and
// closed on every call: slow paths are fine here, losing a message is
// not.
func (h *History) Append(rec Record) error {
	if err := os.MkdirAll(filepath.Dir(h.Path), 0o755); err != nil {
		return fmt.Errorf("history dir: %w", err)
	}
	f, err := os.OpenFile(h.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("history file: %w", err)
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(rec); err != nil {
		return fmt.Errorf("history write: %w", err)
	}
	return nil
}

// LastSession rebuilds the most recent session from the file. It
// returns (nil, nil) when there is no history yet. A corrupt line is
// skipped, never fatal: history is best-effort, chat must not break
// because an old line is malformed.
func (h *History) LastSession() (*Session, error) {
	f, err := os.Open(h.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("history file: %w", err)
	}
	defer f.Close()

	var last *Session
	var lastID string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var rec Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Session == "" || (rec.Role != "user" && rec.Role != "assistant") {
			continue
		}
		if last == nil || rec.Session != lastID {
			last = &Session{ID: rec.Session, Started: rec.Time}
			lastID = rec.Session
		}
		last.Messages = append(last.Messages, provider.Message{Role: rec.Role, Content: rec.Content})
		last.Count++
		if rec.Role == "assistant" {
			if rec.Usage != nil {
				last.Tokens += rec.Usage.TotalTokens
			}
			last.Cost += rec.Cost
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("history read: %w", err)
	}
	return last, nil
}
