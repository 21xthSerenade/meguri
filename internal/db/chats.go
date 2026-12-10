// Chat persistence (Gap 5): chats, messages and attachments live in
// SQLite (migration 0008) so history survives a browser clear and a
// server restart. This package only moves rows; internal/chat owns
// the rules (incognito is never persisted, titles, attachment files
// on disk). Attachment ids on a message are stored as a JSON array.
package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Chat is one conversation (row in chats).
type Chat struct {
	ID        string
	Title     string
	Folder    string
	Model     string
	AgentMode string // auto | on | off
	// Template & persona (migration 0015): system_prompt is the
	// preset/custom prompt used only in this chat; TemplateName is
	// the preset name shown in the menu/banner ("" = no template).
	SystemPrompt string
	TemplateName string
	Incognito    bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ChatMessage is one turn (row in messages). Attachments holds the
// attachment ids linked to this message (usually the user turn that
// uploaded them).
type ChatMessage struct {
	ID          string
	ChatID      string
	Role        string // user | assistant | agent | error | system
	Content     string
	Provider    string
	AccountID   string
	Model       string
	Attachments []string
	Pinned      bool
	// Usage + quota at serve time (A5, migration 0013): the real
	// token counts from the provider response, and the serving
	// account's quota percent (-1 = unknown, no limit reported).
	// Stored so the quota warning and token counts survive reload.
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	QuotaPercent     float64
	CreatedAt        time.Time
}

// Attachment is one uploaded file (row in attachments). Path is the
// file on disk under <data>/attachments/<chat-id>/; TextExtract is
// the text the model saw (empty for images, honest fallback string
// for PDFs whose text could not be extracted).
type Attachment struct {
	ID          string
	ChatID      string
	MessageID   string
	Filename    string
	MIME        string
	Size        int64
	Path        string
	TextExtract string
	CreatedAt   time.Time
}

func newChatID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// NewID generates a random id with the given prefix (chat_, msg_,
// att_). Callers that need the id before inserting (attachment
// filenames embed it) generate it here and pass it in.
func NewID(prefix string) string { return newChatID(prefix) }

// CreateChat inserts a chat. ID is generated when empty.
func (d *DB) CreateChat(ctx context.Context, c Chat) (Chat, error) {
	if c.ID == "" {
		c.ID = newChatID("chat_")
	}
	if c.AgentMode == "" {
		c.AgentMode = "auto"
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO chats (id, title, folder, model, agent_mode, system_prompt, template_name, incognito, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Title, c.Folder, c.Model, c.AgentMode, c.SystemPrompt, c.TemplateName, boolToInt(c.Incognito), now, now)
	if err != nil {
		return Chat{}, fmt.Errorf("db: create chat %q: %w", c.ID, err)
	}
	c.CreatedAt, c.UpdatedAt = parseTime(now), parseTime(now)
	return c, nil
}

// GetChat returns one chat by id, or sql.ErrNoRows.
func (d *DB) GetChat(ctx context.Context, id string) (Chat, error) {
	var c Chat
	var incognito int
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, title, folder, model, agent_mode, system_prompt, template_name, incognito, created_at, updated_at
		FROM chats WHERE id = ?`, id).Scan(
		&c.ID, &c.Title, &c.Folder, &c.Model, &c.AgentMode, &c.SystemPrompt, &c.TemplateName, &incognito, &created, &updated)
	if err != nil {
		return Chat{}, fmt.Errorf("db: get chat %q: %w", id, err)
	}
	c.Incognito = incognito != 0
	c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
	return c, nil
}

// ListChats returns all chats, most recently updated first.
func (d *DB) ListChats(ctx context.Context) ([]Chat, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, title, folder, model, agent_mode, system_prompt, template_name, incognito, created_at, updated_at
		FROM chats ORDER BY updated_at DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("db: list chats: %w", err)
	}
	defer rows.Close()
	out := []Chat{}
	for rows.Next() {
		var c Chat
		var incognito int
		var created, updated string
		if err := rows.Scan(&c.ID, &c.Title, &c.Folder, &c.Model, &c.AgentMode, &c.SystemPrompt, &c.TemplateName, &incognito, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan chat: %w", err)
		}
		c.Incognito = incognito != 0
		c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateChat overwrites a chat's mutable fields and bumps updated_at.
func (d *DB) UpdateChat(ctx context.Context, c Chat) error {
	res, err := d.sql.ExecContext(ctx, `
		UPDATE chats SET title = ?, folder = ?, model = ?, agent_mode = ?, system_prompt = ?, template_name = ?, updated_at = ?
		WHERE id = ?`,
		c.Title, c.Folder, c.Model, c.AgentMode, c.SystemPrompt, c.TemplateName, nowUTC(), c.ID)
	if err != nil {
		return fmt.Errorf("db: update chat %q: %w", c.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update chat %q: %w", c.ID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// TouchChat bumps updated_at so a chat with a new message sorts first.
func (d *DB) TouchChat(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE chats SET updated_at = ? WHERE id = ?`, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("db: touch chat %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: touch chat %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteChat removes a chat; its messages and attachments rows go
// with it (ON DELETE CASCADE). The caller removes the files on disk.
func (d *DB) DeleteChat(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM chats WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete chat %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete chat %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RestoreChat inserts one chats row exactly as stored (backup
// restore), keeping its id and timestamps. INSERT OR IGNORE: a chat
// that already exists on this device keeps the local row — a restore
// never overwrites local edits.
func (d *DB) RestoreChat(ctx context.Context, c Chat) error {
	if c.ID == "" {
		return errors.New("db: chat id is required")
	}
	if c.AgentMode == "" {
		c.AgentMode = "auto"
	}
	created, updated := c.CreatedAt.UTC().Format(time.RFC3339), c.UpdatedAt.UTC().Format(time.RFC3339)
	if c.CreatedAt.IsZero() {
		created = nowUTC()
	}
	if c.UpdatedAt.IsZero() {
		updated = created
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT OR IGNORE INTO chats (id, title, folder, model, agent_mode, system_prompt, template_name, incognito, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Title, c.Folder, c.Model, c.AgentMode, c.SystemPrompt, c.TemplateName, boolToInt(c.Incognito), created, updated)
	if err != nil {
		return fmt.Errorf("db: restore chat %q: %w", c.ID, err)
	}
	return nil
}

// RestoreMessage inserts one messages row exactly as stored (backup
// restore), keeping its id and created_at. INSERT OR IGNORE, and it
// does NOT bump the parent chat's updated_at the way CreateMessage
// does — a restore must not reorder the chat list.
func (d *DB) RestoreMessage(ctx context.Context, m ChatMessage) error {
	if m.ID == "" || m.ChatID == "" {
		return errors.New("db: message id and chat_id are required")
	}
	attJSON, err := json.Marshal(m.Attachments)
	if err != nil {
		return fmt.Errorf("db: marshal attachments: %w", err)
	}
	created := m.CreatedAt.UTC().Format(time.RFC3339)
	if m.CreatedAt.IsZero() {
		created = nowUTC()
	}
	_, err = d.sql.ExecContext(ctx, `
		INSERT OR IGNORE INTO messages (id, chat_id, role, content, provider, account_id, model, attachments, pinned, prompt_tokens, completion_tokens, total_tokens, quota_percent, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ChatID, m.Role, m.Content, m.Provider, m.AccountID, m.Model, string(attJSON), boolToInt(m.Pinned), m.PromptTokens, m.CompletionTokens, m.TotalTokens, m.QuotaPercent, created)
	if err != nil {
		return fmt.Errorf("db: restore message %q: %w", m.ID, err)
	}
	return nil
}

// CreateMessage inserts a message. ID is generated when empty. The
// parent chat's updated_at is bumped in the same call so the list
// order follows the latest activity.
func (d *DB) CreateMessage(ctx context.Context, m ChatMessage) (ChatMessage, error) {
	if m.ID == "" {
		m.ID = newChatID("msg_")
	}
	if m.ChatID == "" {
		return ChatMessage{}, errors.New("db: message chat_id is required")
	}
	if m.Role == "" {
		return ChatMessage{}, errors.New("db: message role is required")
	}
	attJSON, err := json.Marshal(m.Attachments)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("db: marshal attachments: %w", err)
	}
	now := nowUTC()
	_, err = d.sql.ExecContext(ctx, `
		INSERT INTO messages (id, chat_id, role, content, provider, account_id, model, attachments, pinned, prompt_tokens, completion_tokens, total_tokens, quota_percent, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ChatID, m.Role, m.Content, m.Provider, m.AccountID, m.Model, string(attJSON), boolToInt(m.Pinned), m.PromptTokens, m.CompletionTokens, m.TotalTokens, m.QuotaPercent, now)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("db: create message %q: %w", m.ID, err)
	}
	m.CreatedAt = parseTime(now)
	if err := d.TouchChat(ctx, m.ChatID); err != nil {
		return ChatMessage{}, fmt.Errorf("db: touch chat for message %q: %w", m.ID, err)
	}
	return m, nil
}

// ListMessages returns a chat's messages in creation order.
func (d *DB) ListMessages(ctx context.Context, chatID string) ([]ChatMessage, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, role, content, provider, account_id, model, attachments, pinned, prompt_tokens, completion_tokens, total_tokens, quota_percent, created_at
		FROM messages WHERE chat_id = ? ORDER BY rowid`, chatID)
	if err != nil {
		return nil, fmt.Errorf("db: list messages: %w", err)
	}
	defer rows.Close()
	out := []ChatMessage{}
	for rows.Next() {
		var m ChatMessage
		var pinned int
		var attJSON, created string
		if err := rows.Scan(&m.ID, &m.ChatID, &m.Role, &m.Content, &m.Provider, &m.AccountID, &m.Model, &attJSON, &pinned, &m.PromptTokens, &m.CompletionTokens, &m.TotalTokens, &m.QuotaPercent, &created); err != nil {
			return nil, fmt.Errorf("db: scan message: %w", err)
		}
		m.Pinned = pinned != 0
		m.CreatedAt = parseTime(created)
		if attJSON != "" {
			if err := json.Unmarshal([]byte(attJSON), &m.Attachments); err != nil {
				return nil, fmt.Errorf("db: unmarshal message attachments: %w", err)
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMessage returns one message by id, or sql.ErrNoRows.
func (d *DB) GetMessage(ctx context.Context, id string) (ChatMessage, error) {
	var m ChatMessage
	var pinned int
	var attJSON, created string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, chat_id, role, content, provider, account_id, model, attachments, pinned, prompt_tokens, completion_tokens, total_tokens, quota_percent, created_at
		FROM messages WHERE id = ?`, id).Scan(
		&m.ID, &m.ChatID, &m.Role, &m.Content, &m.Provider, &m.AccountID, &m.Model, &attJSON, &pinned, &m.PromptTokens, &m.CompletionTokens, &m.TotalTokens, &m.QuotaPercent, &created)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("db: get message %q: %w", id, err)
	}
	m.Pinned = pinned != 0
	m.CreatedAt = parseTime(created)
	if attJSON != "" {
		if err := json.Unmarshal([]byte(attJSON), &m.Attachments); err != nil {
			return ChatMessage{}, fmt.Errorf("db: unmarshal message attachments: %w", err)
		}
	}
	return m, nil
}

// SetMessagePinned flips a message's pinned flag.
func (d *DB) SetMessagePinned(ctx context.Context, id string, pinned bool) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE messages SET pinned = ? WHERE id = ?`, boolToInt(pinned), id)
	if err != nil {
		return fmt.Errorf("db: pin message %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: pin message %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// CreateAttachment inserts an attachment row. ID is generated when
// empty; Path must already point at the stored file on disk.
func (d *DB) CreateAttachment(ctx context.Context, a Attachment) (Attachment, error) {
	if a.ID == "" {
		a.ID = newChatID("att_")
	}
	if a.ChatID == "" {
		return Attachment{}, errors.New("db: attachment chat_id is required")
	}
	if a.Filename == "" {
		return Attachment{}, errors.New("db: attachment filename is required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO attachments (id, chat_id, message_id, filename, mime, size, path, text_extract, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ChatID, a.MessageID, a.Filename, a.MIME, a.Size, a.Path, a.TextExtract, now)
	if err != nil {
		return Attachment{}, fmt.Errorf("db: create attachment %q: %w", a.ID, err)
	}
	a.CreatedAt = parseTime(now)
	return a, nil
}

// GetAttachment returns one attachment by id, or sql.ErrNoRows.
func (d *DB) GetAttachment(ctx context.Context, id string) (Attachment, error) {
	var a Attachment
	var created string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, chat_id, message_id, filename, mime, size, path, text_extract, created_at
		FROM attachments WHERE id = ?`, id).Scan(
		&a.ID, &a.ChatID, &a.MessageID, &a.Filename, &a.MIME, &a.Size, &a.Path, &a.TextExtract, &created)
	if err != nil {
		return Attachment{}, fmt.Errorf("db: get attachment %q: %w", id, err)
	}
	a.CreatedAt = parseTime(created)
	return a, nil
}

// ListAttachments returns a chat's attachments, oldest first.
func (d *DB) ListAttachments(ctx context.Context, chatID string) ([]Attachment, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, message_id, filename, mime, size, path, text_extract, created_at
		FROM attachments WHERE chat_id = ? ORDER BY rowid`, chatID)
	if err != nil {
		return nil, fmt.Errorf("db: list attachments: %w", err)
	}
	defer rows.Close()
	out := []Attachment{}
	for rows.Next() {
		var a Attachment
		var created string
		if err := rows.Scan(&a.ID, &a.ChatID, &a.MessageID, &a.Filename, &a.MIME, &a.Size, &a.Path, &a.TextExtract, &created); err != nil {
			return nil, fmt.Errorf("db: scan attachment: %w", err)
		}
		a.CreatedAt = parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteAttachment removes one attachment row. The caller removes
// the file on disk and detaches the id from messages (see
// internal/chat DeleteAttachment).
func (d *DB) DeleteAttachment(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM attachments WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete attachment %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete attachment %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListUnlinkedAttachments returns attachments with no message_id
// created before cutoff: uploads that were never sent (C32). The
// caller deletes their files too.
func (d *DB) ListUnlinkedAttachments(ctx context.Context, cutoff time.Time) ([]Attachment, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, message_id, filename, mime, size, path, text_extract, created_at
		FROM attachments WHERE message_id = '' AND created_at < ? ORDER BY created_at`, formatTime(cutoff))
	if err != nil {
		return nil, fmt.Errorf("db: list unlinked attachments: %w", err)
	}
	defer rows.Close()
	out := []Attachment{}
	for rows.Next() {
		var a Attachment
		var created string
		if err := rows.Scan(&a.ID, &a.ChatID, &a.MessageID, &a.Filename, &a.MIME, &a.Size, &a.Path, &a.TextExtract, &created); err != nil {
			return nil, fmt.Errorf("db: scan attachment: %w", err)
		}
		a.CreatedAt = parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// DetachAttachmentFromMessages strips one attachment id from every
// message's attachments JSON array (per-item delete, C33): a deleted
// file must not linger as a dangling id on its message.
func (d *DB) DetachAttachmentFromMessages(ctx context.Context, id string) error {
	rows, err := d.sql.QueryContext(ctx, `SELECT id, attachments FROM messages`)
	if err != nil {
		return fmt.Errorf("db: list message attachments: %w", err)
	}
	type pending struct {
		msgID string
		atts  []string
	}
	var updates []pending
	for rows.Next() {
		var msgID, attJSON string
		if err := rows.Scan(&msgID, &attJSON); err != nil {
			rows.Close()
			return fmt.Errorf("db: scan message attachments: %w", err)
		}
		var atts []string
		if attJSON != "" {
			if err := json.Unmarshal([]byte(attJSON), &atts); err != nil {
				continue
			}
		}
		kept := atts[:0]
		changed := false
		for _, a := range atts {
			if a == id {
				changed = true
				continue
			}
			kept = append(kept, a)
		}
		if changed {
			updates = append(updates, pending{msgID: msgID, atts: kept})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("db: list message attachments: %w", err)
	}
	for _, u := range updates {
		raw, err := json.Marshal(u.atts)
		if err != nil {
			return fmt.Errorf("db: marshal attachments: %w", err)
		}
		if _, err := d.sql.ExecContext(ctx, `UPDATE messages SET attachments = ? WHERE id = ?`, string(raw), u.msgID); err != nil {
			return fmt.Errorf("db: detach attachment %q from message %q: %w", id, u.msgID, err)
		}
	}
	return nil
}

// RestoreAttachment inserts one attachments row exactly as stored
// (backup restore, C25), keeping its id and timestamps. INSERT OR
// IGNORE: an attachment that already exists on this device keeps the
// local row (and its local file).
func (d *DB) RestoreAttachment(ctx context.Context, a Attachment) error {
	if a.ID == "" || a.ChatID == "" {
		return errors.New("db: attachment id and chat_id are required")
	}
	created := a.CreatedAt.UTC().Format(time.RFC3339)
	if a.CreatedAt.IsZero() {
		created = nowUTC()
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT OR IGNORE INTO attachments (id, chat_id, message_id, filename, mime, size, path, text_extract, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ChatID, a.MessageID, a.Filename, a.MIME, a.Size, a.Path, a.TextExtract, created)
	if err != nil {
		return fmt.Errorf("db: restore attachment %q: %w", a.ID, err)
	}
	return nil
}

// SetAttachmentMessageID links an attachment to the message that sent
// it (set when the user message is persisted).
func (d *DB) SetAttachmentMessageID(ctx context.Context, id, messageID string) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE attachments SET message_id = ? WHERE id = ?`, messageID, id)
	if err != nil {
		return fmt.Errorf("db: link attachment %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: link attachment %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
