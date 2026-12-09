package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

func testService(t *testing.T) *Service {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return NewService(database, t.TempDir())
}

func TestCreateChatRefusesIncognito(t *testing.T) {
	svc := testService(t)
	if _, err := svc.CreateChat(context.Background(), db.Chat{ID: "chat-inc", Incognito: true}); err != ErrIncognito {
		t.Fatalf("err = %v, want ErrIncognito", err)
	}
	if _, err := svc.GetChat(context.Background(), "chat-inc"); err == nil {
		t.Fatal("incognito chat must not exist in the database")
	}
}

func TestAddMessageAutoTitles(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMessage(ctx, db.ChatMessage{
		ChatID: "chat-1", Role: "user",
		Content: "What is the capital of France?\nSecond line here.",
	}); err != nil {
		t.Fatal(err)
	}
	chat, err := svc.GetChat(ctx, "chat-1")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Title != "What is the capital of France?" {
		t.Fatalf("title = %q", chat.Title)
	}
	// A second user message does not retitle.
	if _, err := svc.AddMessage(ctx, db.ChatMessage{
		ChatID: "chat-1", Role: "user", Content: "And of Germany?",
	}); err != nil {
		t.Fatal(err)
	}
	chat, _ = svc.GetChat(ctx, "chat-1")
	if chat.Title != "What is the capital of France?" {
		t.Fatalf("title changed to %q", chat.Title)
	}
	// Long first line is cut at 42 runes.
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMessage(ctx, db.ChatMessage{
		ChatID: "chat-2", Role: "user",
		Content: "This is a very long first message that goes on and on past forty-two runes",
	}); err != nil {
		t.Fatal(err)
	}
	chat, _ = svc.GetChat(ctx, "chat-2")
	if chat.Title != "This is a very long first message that goe…" {
		t.Fatalf("title = %q", chat.Title)
	}
}

func TestUploadTextAttachment(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	att, err := svc.UploadAttachment(ctx, "chat-1", "notes.txt", "text/plain", []byte("hello\nworld"))
	if err != nil {
		t.Fatal(err)
	}
	if att.TextExtract != "hello\nworld" {
		t.Fatalf("text_extract = %q", att.TextExtract)
	}
	if _, err := os.Stat(att.Path); err != nil {
		t.Fatalf("file on disk: %v", err)
	}
	if !strings.HasPrefix(att.Path, svc.AttachDir+string(filepath.Separator)+"chat-1"+string(filepath.Separator)) {
		t.Fatalf("path = %q, want under the chat dir", att.Path)
	}
	// The file must never land in the repo: path is under AttachDir.
	if strings.Contains(att.Path, "meguri-build") {
		t.Fatalf("path = %q, must not be in the repo", att.Path)
	}
}

func TestUploadImageAttachment(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	// 1x1 transparent PNG.
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	att, err := svc.UploadAttachment(ctx, "chat-1", "shot.png", "image/png", png)
	if err != nil {
		t.Fatal(err)
	}
	if att.TextExtract != "" {
		t.Fatalf("image text_extract = %q, want empty", att.TextExtract)
	}
	text, images, err := svc.AttachmentContext(ctx, "chat-1", []string{att.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || !strings.HasPrefix(images[0].ImageURL, "data:image/png;base64,") {
		t.Fatalf("images = %+v", images)
	}
	if !strings.Contains(text, "[Image attached: shot.png]") {
		t.Fatalf("text context = %q, want image note line", text)
	}
}

func TestUploadPDFAttachment(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	pdf := buildPDF(t, [][]byte{
		[]byte("BT (Quarterly report)Tj ET"),
	}, true)
	att, err := svc.UploadAttachment(ctx, "chat-1", "report.pdf", "application/pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	if att.TextExtract != "Quarterly report" {
		t.Fatalf("text_extract = %q", att.TextExtract)
	}
	text, images, err := svc.AttachmentContext(ctx, "chat-1", []string{att.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 0 {
		t.Fatalf("images = %d, want 0", len(images))
	}
	if !strings.Contains(text, "Quarterly report") {
		t.Fatalf("text context = %q", text)
	}
}

func TestUploadPDFUnparsableFallback(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	// A "PDF" with no extractable text at all.
	att, err := svc.UploadAttachment(ctx, "chat-1", "scan.pdf", "application/pdf",
		[]byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n"))
	if err != nil {
		t.Fatal(err)
	}
	if att.TextExtract != PDFExtractFallback {
		t.Fatalf("text_extract = %q, want fallback", att.TextExtract)
	}
}

func TestUploadRejects(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UploadAttachment(ctx, "chat-1", "evil.exe", "application/octet-stream", []byte("MZ")); err == nil {
		t.Fatal("exe upload must be rejected")
	}
	big := make([]byte, MaxAttachmentBytes+1)
	if _, err := svc.UploadAttachment(ctx, "chat-1", "big.txt", "text/plain", big); err == nil {
		t.Fatal("over-cap upload must be rejected")
	}
	if _, err := svc.UploadAttachment(ctx, "chat-missing", "a.txt", "text/plain", []byte("x")); err == nil {
		t.Fatal("upload to a missing chat must fail")
	}
	// Path traversal in the filename is sanitized, never escapes.
	att, err := svc.UploadAttachment(ctx, "chat-1", "../../etc/passwd.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(att.Path, svc.AttachDir+string(filepath.Separator)+"chat-1"+string(filepath.Separator)) {
		t.Fatalf("path = %q escaped the chat dir", att.Path)
	}
}

func TestUploadTruncatesLongText(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	big := []byte(strings.Repeat("a", MaxTextContextBytes+100))
	att, err := svc.UploadAttachment(ctx, "chat-1", "big.txt", "text/plain", big)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(att.TextExtract, "[truncated at 100 KB]") {
		t.Fatalf("text_extract tail = %q", att.TextExtract[len(att.TextExtract)-40:])
	}
}

func TestDeleteChatRemovesFiles(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	att, err := svc.UploadAttachment(ctx, "chat-1", "a.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteChat(ctx, "chat-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(att.Path); !os.IsNotExist(err) {
		t.Fatalf("attachment file still on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(svc.AttachDir, "chat-1")); !os.IsNotExist(err) {
		t.Fatalf("chat dir still on disk: %v", err)
	}
}

func TestCleanupUnlinkedAttachments(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	old, err := svc.UploadAttachment(ctx, "chat-1", "old.txt", "text/plain", []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := svc.UploadAttachment(ctx, "chat-1", "fresh.txt", "text/plain", []byte("fresh"))
	if err != nil {
		t.Fatal(err)
	}
	linked, err := svc.UploadAttachment(ctx, "chat-1", "linked.txt", "text/plain", []byte("linked"))
	if err != nil {
		t.Fatal(err)
	}
	// Link one upload to a message, then backdate it past 24h too:
	// linked attachments must survive regardless of age.
	if _, err := svc.AddMessage(ctx, db.ChatMessage{
		ChatID: "chat-1", Role: "user", Content: "hi", Attachments: []string{linked.ID},
	}); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)
	for _, id := range []string{old.ID, linked.ID} {
		if _, err := svc.DB.SQL().ExecContext(ctx, `UPDATE attachments SET created_at = ? WHERE id = ?`, past, id); err != nil {
			t.Fatal(err)
		}
	}
	// C32: only the old UNLINKED upload goes.
	n, err := svc.CleanupUnlinkedAttachments(ctx, UnlinkedAttachmentMaxAge)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if n != 1 {
		t.Fatalf("cleanup removed %d, want 1 (the old unlinked upload)", n)
	}
	if _, err := svc.GetAttachment(ctx, old.ID); err == nil {
		t.Fatal("old unlinked attachment row survived cleanup")
	}
	if _, err := os.Stat(filepath.Join(svc.AttachDir, "chat-1", old.ID+"-old.txt")); !os.IsNotExist(err) {
		t.Fatal("old unlinked attachment file survived cleanup")
	}
	if _, err := svc.GetAttachment(ctx, fresh.ID); err != nil {
		t.Fatal("fresh unlinked attachment was removed before 24h")
	}
	if _, err := svc.GetAttachment(ctx, linked.ID); err != nil {
		t.Fatal("old LINKED attachment was removed by cleanup")
	}
	// Second run finds nothing left to do.
	n, err = svc.CleanupUnlinkedAttachments(ctx, UnlinkedAttachmentMaxAge)
	if err != nil || n != 0 {
		t.Fatalf("second cleanup: n=%d err=%v, want 0", n, err)
	}
}

func TestDeleteAttachmentRemovesRowFileAndDetaches(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.CreateChat(ctx, db.Chat{ID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	att, err := svc.UploadAttachment(ctx, "chat-1", "note.txt", "text/plain", []byte("data"))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := svc.AddMessage(ctx, db.ChatMessage{
		ChatID: "chat-1", Role: "user", Content: "hi", Attachments: []string{att.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("message attachments = %v, want [%s]", msg.Attachments, att.ID)
	}
	// C33: row + file go, and the message stops referencing the id.
	deleted, err := svc.DeleteAttachment(ctx, att.ID)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deleted.Filename != "note.txt" {
		t.Fatalf("deleted = %+v", deleted)
	}
	if _, err := svc.GetAttachment(ctx, att.ID); err == nil {
		t.Fatal("attachment row survived delete")
	}
	if _, err := os.Stat(deleted.Path); !os.IsNotExist(err) {
		t.Fatal("attachment file survived delete")
	}
	m2, err := svc.DB.GetMessage(ctx, msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(m2.Attachments) != 0 {
		t.Fatalf("message still references the deleted attachment: %v", m2.Attachments)
	}
	if _, err := svc.DeleteAttachment(ctx, att.ID); err == nil {
		t.Fatal("deleting the same attachment twice succeeded")
	}
}
