package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestChatsCRUD(t *testing.T) {
	ctx := context.Background()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if v, err := database.SchemaVersion(ctx); err != nil || v < 8 {
		t.Fatalf("schema version = %d, err = %v, want >= 8", v, err)
	}

	chat, err := database.CreateChat(ctx, Chat{ID: "chat-test", Title: "Hello", Model: "m1", AgentMode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if chat.ID != "chat-test" {
		t.Fatalf("chat id = %q, want chat-test", chat.ID)
	}

	got, err := database.GetChat(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Hello" || got.Model != "m1" {
		t.Fatalf("got %+v", got)
	}

	msg, err := database.CreateMessage(ctx, ChatMessage{
		ChatID: "chat-test", Role: "user", Content: "hi there",
		Attachments: []string{"att_1", "att_2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID == "" {
		t.Fatal("message id not generated")
	}
	if _, err := database.CreateMessage(ctx, ChatMessage{
		ChatID: "chat-test", Role: "assistant", Content: "hello",
		Provider: "fake", AccountID: "a1", Model: "m1",
	}); err != nil {
		t.Fatal(err)
	}

	msgs, err := database.ListMessages(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Content != "hi there" {
		t.Fatalf("first message = %+v", msgs[0])
	}
	if len(msgs[0].Attachments) != 2 || msgs[0].Attachments[1] != "att_2" {
		t.Fatalf("attachments = %v", msgs[0].Attachments)
	}

	if err := database.SetMessagePinned(ctx, msgs[1].ID, true); err != nil {
		t.Fatal(err)
	}
	pinned, err := database.GetMessage(ctx, msgs[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !pinned.Pinned {
		t.Fatal("message should be pinned")
	}

	// Update: title + folder + model + agent_mode.
	got.Title = "Renamed"
	got.Folder = "work"
	got.Model = "m2"
	got.AgentMode = "off"
	if err := database.UpdateChat(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = database.GetChat(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Renamed" || got.Folder != "work" || got.Model != "m2" || got.AgentMode != "off" {
		t.Fatalf("updated chat = %+v", got)
	}

	// Attachments.
	att, err := database.CreateAttachment(ctx, Attachment{
		ChatID: "chat-test", Filename: "notes.txt", MIME: "text/plain",
		Size: 5, Path: "/data/attachments/chat-test/att_x-notes.txt", TextExtract: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetAttachmentMessageID(ctx, att.ID, msg.ID); err != nil {
		t.Fatal(err)
	}
	atts, err := database.ListAttachments(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 1 || atts[0].MessageID != msg.ID || atts[0].TextExtract != "hello" {
		t.Fatalf("attachments = %+v", atts)
	}

	// List order: most recently updated first.
	if _, err := database.CreateChat(ctx, Chat{ID: "chat-newer", Title: "Second"}); err != nil {
		t.Fatal(err)
	}
	chats, err := database.ListChats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 2 || chats[0].ID != "chat-newer" {
		t.Fatalf("chats order = %v", chats)
	}

	// Delete cascades to messages + attachments rows.
	if err := database.DeleteChat(ctx, "chat-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.GetChat(ctx, "chat-test"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("get deleted chat err = %v, want ErrNoRows", err)
	}
	msgs, err = database.ListMessages(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("messages after delete = %d, want 0", len(msgs))
	}
	atts, err = database.ListAttachments(ctx, "chat-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 0 {
		t.Fatalf("attachments after delete = %d, want 0", len(atts))
	}
	if err := database.DeleteChat(ctx, "chat-test"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("delete missing chat err = %v, want ErrNoRows", err)
	}
}

// Template & persona (migration 0015): system_prompt + template_name
// round-trip through create/get/update.
func TestChatTemplatePersists(t *testing.T) {
	ctx := context.Background()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.CreateChat(ctx, Chat{ID: "chat-tpl", Title: "T", SystemPrompt: "You are a tutor.", TemplateName: "Tutor"}); err != nil {
		t.Fatal(err)
	}
	got, err := database.GetChat(ctx, "chat-tpl")
	if err != nil {
		t.Fatal(err)
	}
	if got.SystemPrompt != "You are a tutor." || got.TemplateName != "Tutor" {
		t.Fatalf("got system_prompt=%q template=%q", got.SystemPrompt, got.TemplateName)
	}
	got.SystemPrompt, got.TemplateName = "", ""
	if err := database.UpdateChat(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = database.GetChat(ctx, "chat-tpl")
	if err != nil {
		t.Fatal(err)
	}
	if got.SystemPrompt != "" || got.TemplateName != "" {
		t.Fatalf("after clear: system_prompt=%q template=%q", got.SystemPrompt, got.TemplateName)
	}
}
