package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// MaxAttachmentBytes is the upload cap (Gap 5: 10 MB default).
const MaxAttachmentBytes = 10 << 20

// MaxTextContextBytes is how much extracted text is inlined as model
// context; past it the text is cut with a marker, never silently.
const MaxTextContextBytes = 100 << 10

// PDFExtractFallback is the honest text stored when a PDF's text
// could not be extracted.
const PDFExtractFallback = "text could not be extracted from this PDF"

// ErrIncognito is returned when a caller tries to persist an
// incognito chat or message: incognito never touches the database.
var ErrIncognito = errors.New("chat: incognito chats are never persisted")

// ErrAttachmentsUnconfigured is returned when the service has no
// attachment directory (serve3 always sets one).
var ErrAttachmentsUnconfigured = errors.New("chat: attachments are not configured on this server")

// ErrUnsupportedType is returned for uploads that are not an image,
// a PDF, or a text/code file.
var ErrUnsupportedType = errors.New("chat: unsupported file type (images png/jpg/webp, PDF, and text/code files only)")

// ErrTooLarge is returned for uploads over MaxAttachmentBytes.
var ErrTooLarge = errors.New("chat: file is over the 10 MB cap")

// UnlinkedAttachmentMaxAge is how long an upload with no message
// may sit around before cleanup removes it (C32): 24 hours. An
// upload is linked to its message the moment the message is sent;
// anything still unlinked a day later was abandoned (upload
// cancelled, tab closed, send failed) and is garbage.
const UnlinkedAttachmentMaxAge = 24 * time.Hour

// AttachmentCleanupInterval is how often the periodic cleanup runs
// (startup + hourly). MaybeCleanupUnlinked throttles handler-driven
// runs to the same interval.
const AttachmentCleanupInterval = time.Hour

// Service is the thin chat facade over the db repository: it owns
// the persistence rules (incognito, auto-titles) and the attachment
// files on disk.
type Service struct {
	DB *db.DB
	// AttachDir is <data>/attachments; files live in
	// <AttachDir>/<chat-id>/, never in the repo.
	AttachDir string

	// cleanupMu guards lastCleanup / cleanupRunning (C32).
	cleanupMu      sync.Mutex
	lastCleanup    time.Time
	cleanupRunning bool
}

// NewService builds a Service over database, storing attachment
// files under attachDir.
func NewService(database *db.DB, attachDir string) *Service {
	return &Service{DB: database, AttachDir: attachDir}
}

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func checkID(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("chat: invalid id %q (letters, digits, - and _ only)", id)
	}
	return nil
}

// CreateChat persists a chat. Incognito chats are refused: they live
// in the browser only.
func (s *Service) CreateChat(ctx context.Context, c db.Chat) (db.Chat, error) {
	if c.Incognito {
		return db.Chat{}, ErrIncognito
	}
	if c.ID != "" {
		if err := checkID(c.ID); err != nil {
			return db.Chat{}, err
		}
	}
	return s.DB.CreateChat(ctx, c)
}

// ListChats returns all persisted chats, most recently updated first.
func (s *Service) ListChats(ctx context.Context) ([]db.Chat, error) {
	return s.DB.ListChats(ctx)
}

// GetChat returns one chat, or sql.ErrNoRows.
func (s *Service) GetChat(ctx context.Context, id string) (db.Chat, error) {
	return s.DB.GetChat(ctx, id)
}

// UpdateChat overwrites a chat's title, folder, model and agent mode.
func (s *Service) UpdateChat(ctx context.Context, c db.Chat) error {
	if err := checkID(c.ID); err != nil {
		return err
	}
	return s.DB.UpdateChat(ctx, c)
}

// DeleteChat removes a chat, its messages and attachment rows, and
// the attachment files on disk.
func (s *Service) DeleteChat(ctx context.Context, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := s.DB.DeleteChat(ctx, id); err != nil {
		return err
	}
	if s.AttachDir != "" {
		_ = os.RemoveAll(filepath.Join(s.AttachDir, id))
	}
	return nil
}

// AddMessage persists one message. A first user message titles an
// untitled chat from its own text (same 42-char rule the UI used
// for local chats). Attachment ids on the message are linked to it.
func (s *Service) AddMessage(ctx context.Context, m db.ChatMessage) (db.ChatMessage, error) {
	if err := checkID(m.ChatID); err != nil {
		return db.ChatMessage{}, err
	}
	if m.ID != "" {
		if err := checkID(m.ID); err != nil {
			return db.ChatMessage{}, err
		}
	}
	chat, err := s.DB.GetChat(ctx, m.ChatID)
	if err != nil {
		return db.ChatMessage{}, err
	}
	if chat.Incognito {
		return db.ChatMessage{}, ErrIncognito
	}
	saved, err := s.DB.CreateMessage(ctx, m)
	if err != nil {
		return db.ChatMessage{}, err
	}
	for _, attID := range m.Attachments {
		// A missing attachment row here means the client sent a stale
		// id; the message is already saved, so link failures are
		// ignored rather than failing the chat turn.
		_ = s.DB.SetAttachmentMessageID(ctx, attID, saved.ID)
	}
	if m.Role == "user" && strings.TrimSpace(chat.Title) == "" {
		title := firstLine(m.Content)
		if title != "" {
			chat.Title = title
			_ = s.DB.UpdateChat(ctx, chat)
		}
	}
	return saved, nil
}

// firstLine titles a chat from its first user message: the first
// line, cut at 42 runes like the UI's local chatTitle.
func firstLine(content string) string {
	line := strings.TrimSpace(strings.SplitN(content, "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > 42 {
		return string(runes[:42]) + "…"
	}
	return line
}

// ListMessages returns a chat's messages in creation order.
func (s *Service) ListMessages(ctx context.Context, chatID string) ([]db.ChatMessage, error) {
	if err := checkID(chatID); err != nil {
		return nil, err
	}
	return s.DB.ListMessages(ctx, chatID)
}

// SetMessagePinned flips a message's pinned flag.
func (s *Service) SetMessagePinned(ctx context.Context, id string, pinned bool) error {
	if err := checkID(id); err != nil {
		return err
	}
	return s.DB.SetMessagePinned(ctx, id, pinned)
}

// GetAttachment returns one attachment row.
func (s *Service) GetAttachment(ctx context.Context, id string) (db.Attachment, error) {
	return s.DB.GetAttachment(ctx, id)
}

// DeleteAttachment removes one attachment (C33): its row, its file
// on disk, and its id from any message that referenced it. The
// message itself stays — only the file goes.
func (s *Service) DeleteAttachment(ctx context.Context, id string) (db.Attachment, error) {
	if err := checkID(id); err != nil {
		return db.Attachment{}, err
	}
	att, err := s.DB.GetAttachment(ctx, id)
	if err != nil {
		return db.Attachment{}, err
	}
	if att.Path != "" {
		_ = os.Remove(att.Path)
	}
	if err := s.DB.DeleteAttachment(ctx, id); err != nil {
		return db.Attachment{}, err
	}
	// Detach even if the row delete raced: a dangling id on a
	// message must never survive its file.
	_ = s.DB.DetachAttachmentFromMessages(ctx, id)
	return att, nil
}

// CleanupUnlinkedAttachments deletes attachments with no message_id
// older than olderThan (C32) — uploads that were never sent —
// removing both the row and the file on disk. Linked attachments
// are never touched, however old they are. It returns how many
// rows were removed.
func (s *Service) CleanupUnlinkedAttachments(ctx context.Context, olderThan time.Duration) (int, error) {
	cutoff := time.Now().Add(-olderThan)
	atts, err := s.DB.ListUnlinkedAttachments(ctx, cutoff)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, a := range atts {
		if a.Path != "" {
			_ = os.Remove(a.Path)
		}
		if err := s.DB.DeleteAttachment(ctx, a.ID); err == nil {
			removed++
		}
	}
	return removed, nil
}

// MaybeCleanupUnlinked runs the 24h unlinked cleanup at most once
// per AttachmentCleanupInterval. Chat handlers call it on the way
// through (list, upload) so cleanup happens on startup +
// periodically without a dedicated goroutine: the first request
// after (re)start cleans up, then at most hourly after that.
func (s *Service) MaybeCleanupUnlinked(ctx context.Context) error {
	s.cleanupMu.Lock()
	if time.Since(s.lastCleanup) < AttachmentCleanupInterval {
		s.cleanupMu.Unlock()
		return nil
	}
	s.lastCleanup = time.Now()
	s.cleanupMu.Unlock()
	_, err := s.CleanupUnlinkedAttachments(ctx, UnlinkedAttachmentMaxAge)
	return err
}

// StartCleanupLoop runs the 24h unlinked cleanup once at startup
// and then every AttachmentCleanupInterval until ctx ends (C32).
// Wire it from serve3 with the server context; handlers already
// call MaybeCleanupUnlinked, so the loop is the belt to that
// braces — either one alone keeps the directory clean.
func (s *Service) StartCleanupLoop(ctx context.Context) {
	s.cleanupMu.Lock()
	if s.cleanupRunning {
		s.cleanupMu.Unlock()
		return
	}
	s.cleanupRunning = true
	s.cleanupMu.Unlock()
	go func() {
		_, _ = s.CleanupUnlinkedAttachments(ctx, UnlinkedAttachmentMaxAge)
		t := time.NewTicker(AttachmentCleanupInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.CleanupUnlinkedAttachments(ctx, UnlinkedAttachmentMaxAge)
			}
		}
	}()
}

// ListAttachments returns a chat's attachments.
func (s *Service) ListAttachments(ctx context.Context, chatID string) ([]db.Attachment, error) {
	if err := checkID(chatID); err != nil {
		return nil, err
	}
	return s.DB.ListAttachments(ctx, chatID)
}

// --- Attachments ---

// AttachmentKind is what the send path does with a file.
type AttachmentKind int

const (
	// KindImage is sent to vision-capable models as an image_url
	// data URI.
	KindImage AttachmentKind = iota
	// KindText is inlined as context (truncated past 100 KB).
	KindText
	// KindPDF is a PDF: best-effort text extraction, honest fallback.
	KindPDF
)

// kindOf classifies an upload by mime, then by extension. Anything
// else is rejected at upload time. Content sniffing is deliberately
// NOT used: DetectContentType calls short binary blobs (e.g. "MZ")
// text/plain, which would let executables through as "text".
func kindOf(filename, mime string) (AttachmentKind, string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
		return KindImage, mime, nil
	case "application/pdf":
		return KindPDF, mime, nil
	}
	switch ext {
	case ".png":
		return KindImage, "image/png", nil
	case ".jpg", ".jpeg":
		return KindImage, "image/jpeg", nil
	case ".webp":
		return KindImage, "image/webp", nil
	case ".pdf":
		return KindPDF, "application/pdf", nil
	case ".txt", ".md", ".markdown", ".json", ".jsonl", ".js", ".mjs", ".cjs",
		".ts", ".tsx", ".jsx", ".py", ".go", ".rs", ".java", ".c", ".h",
		".cpp", ".hpp", ".cc", ".cs", ".rb", ".php", ".html", ".htm",
		".css", ".scss", ".xml", ".yaml", ".yml", ".toml", ".sh",
		".sql", ".csv", ".log", ".ini", ".cfg":
		return KindText, "text/plain", nil
	}
	if strings.HasPrefix(mime, "text/") {
		return KindText, mime, nil
	}
	return 0, "", fmt.Errorf("%w: %q", ErrUnsupportedType, filename)
}

// sanitizeFilename strips directories and unsafe characters so the
// stored name can never escape the chat's attachment directory.
func sanitizeFilename(name string) string {
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		out = "file"
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// UploadAttachment stores a file under <AttachDir>/<chat-id>/,
// extracts its text (text/code inline, PDF best-effort), and records
// the row. The 10 MB cap is enforced here as well as in the handler.
func (s *Service) UploadAttachment(ctx context.Context, chatID, filename, mime string, data []byte) (db.Attachment, error) {
	if s.AttachDir == "" {
		return db.Attachment{}, ErrAttachmentsUnconfigured
	}
	if err := checkID(chatID); err != nil {
		return db.Attachment{}, err
	}
	if len(data) > MaxAttachmentBytes {
		return db.Attachment{}, fmt.Errorf("%w: file is %d bytes", ErrTooLarge, len(data))
	}
	chat, err := s.DB.GetChat(ctx, chatID)
	if err != nil {
		return db.Attachment{}, err
	}
	if chat.Incognito {
		return db.Attachment{}, ErrIncognito
	}
	kind, mime, err := kindOf(filename, mime)
	if err != nil {
		return db.Attachment{}, err
	}
	safe := sanitizeFilename(filename)
	dir := filepath.Join(s.AttachDir, chatID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return db.Attachment{}, fmt.Errorf("chat: create attachment dir: %w", err)
	}
	// The id is generated here so the stored filename embeds it and
	// the row is created once, with its final path and text.
	id := db.NewID("att_")
	path := filepath.Join(dir, id+"-"+safe)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return db.Attachment{}, fmt.Errorf("chat: store attachment: %w", err)
	}
	att, err := s.DB.CreateAttachment(ctx, db.Attachment{
		ID: id, ChatID: chatID, Filename: safe, MIME: mime,
		Size: int64(len(data)), Path: path, TextExtract: extractText(kind, data),
	})
	if err != nil {
		_ = os.Remove(path)
		return db.Attachment{}, err
	}
	return att, nil
}

// extractText produces the stored text for a file: images carry no
// text (the bytes go to the model as a data URI), text/code is
// inlined with a truncation marker past 100 KB, PDFs get best-effort
// extraction with the honest fallback.
func extractText(kind AttachmentKind, data []byte) string {
	switch kind {
	case KindImage:
		return ""
	case KindPDF:
		if text := extractPDFText(data); text != "" {
			return truncateText(text)
		}
		return PDFExtractFallback
	default:
		if !utf8.Valid(data) {
			return "text could not be extracted from this file (not valid UTF-8 text)"
		}
		return truncateText(string(data))
	}
}

// truncateText cuts extracted text at 100 KB with a marker, so the
// model sees the cut instead of silently losing the tail.
func truncateText(text string) string {
	if len(text) <= MaxTextContextBytes {
		return text
	}
	return text[:MaxTextContextBytes] + "\n…[truncated at 100 KB]"
}

// AttachmentContext resolves attachment ids into what a chat request
// needs: the text context block (text/PDF extracts, plus one
// "[Image attached: name]" line per image so text-only backends
// still know an image was there) and the image parts for
// vision-capable models. Only attachments belonging to chatID are
// used, so one chat can never read another chat's files. Unknown or
// foreign ids are skipped, never fatal.
func (s *Service) AttachmentContext(ctx context.Context, chatID string, ids []string) (string, []providers.ContentPart, error) {
	var textParts []string
	var images []providers.ContentPart
	for _, id := range ids {
		att, err := s.DB.GetAttachment(ctx, id)
		if err != nil || att.ChatID != chatID {
			continue
		}
		switch {
		case strings.HasPrefix(att.MIME, "image/"):
			textParts = append(textParts, "[Image attached: "+att.Filename+"]")
			raw, err := os.ReadFile(att.Path)
			if err != nil {
				continue
			}
			images = append(images, providers.ContentPart{
				Type:     "image_url",
				ImageURL: "data:" + att.MIME + ";base64," + base64.StdEncoding.EncodeToString(raw),
				Filename: att.Filename,
			})
		case att.TextExtract != "":
			textParts = append(textParts, "[Attached file: "+att.Filename+"]\n"+att.TextExtract+"\n[/attached file: "+att.Filename+"]")
		}
	}
	return strings.Join(textParts, "\n\n"), images, nil
}
