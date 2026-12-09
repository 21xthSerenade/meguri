-- 0008_chats: persisted chats, messages and attachments (Gap 5).
--
-- Chat history used to live only in browser localStorage; this
-- migration makes the server the source of truth so chats survive a
-- browser clear and a server restart (SQLite file). Incognito chats
-- are NEVER written here: the chat service refuses to create or
-- store a chat with incognito=1, so the column only ever holds 0
-- for rows that exist. Messages carry an attachments JSON array of
-- attachment ids (the files live under <data>/attachments/<chat-id>/
-- on disk, never in the repo); text_extract on attachments holds the
-- extracted text the model actually saw, so a re-read never
-- re-extracts. Idempotent: every statement uses IF NOT EXISTS.

CREATE TABLE IF NOT EXISTS chats (
    id         TEXT PRIMARY KEY,
    title      TEXT NOT NULL DEFAULT '',
    folder     TEXT NOT NULL DEFAULT '',
    model      TEXT NOT NULL DEFAULT '',
    agent_mode TEXT NOT NULL DEFAULT 'auto',
    incognito  INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_chats_updated ON chats(updated_at);

CREATE TABLE IF NOT EXISTS messages (
    id          TEXT PRIMARY KEY,
    chat_id     TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    role        TEXT NOT NULL,
    content     TEXT NOT NULL DEFAULT '',
    provider    TEXT NOT NULL DEFAULT '',
    account_id  TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL DEFAULT '',
    attachments TEXT NOT NULL DEFAULT '[]',
    pinned      INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_messages_chat ON messages(chat_id, created_at);

CREATE TABLE IF NOT EXISTS attachments (
    id           TEXT PRIMARY KEY,
    chat_id      TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    message_id   TEXT NOT NULL DEFAULT '',
    filename     TEXT NOT NULL,
    mime         TEXT NOT NULL DEFAULT '',
    size         INTEGER NOT NULL DEFAULT 0,
    path         TEXT NOT NULL,
    text_extract TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_attachments_chat ON attachments(chat_id);
CREATE INDEX IF NOT EXISTS idx_attachments_message ON attachments(message_id);
