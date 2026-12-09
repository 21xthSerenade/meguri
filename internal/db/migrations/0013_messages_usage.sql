-- 0013_messages_usage: persist token usage + quota percent on messages (A5).
--
-- Before this, the 80-90% quota warning and token counts only lived
-- in the live SSE/chat response. After a reload the server re-read
-- messages that carried neither, so the warning vanished. Now the
-- assistant turn stores the real usage from the provider response
-- and the serving account's quota percent at serve time, so a
-- reloaded chat shows exactly what the live reply showed.
-- quota_percent: -1 = unknown (no limit reported), 0-100 otherwise.
-- Idempotent: every statement uses IF NOT EXISTS / guarded ALTER.
ALTER TABLE messages ADD COLUMN prompt_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN completion_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN total_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN quota_percent REAL NOT NULL DEFAULT -1;
