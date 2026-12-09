package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
