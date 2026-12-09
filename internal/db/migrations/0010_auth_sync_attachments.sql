-- 0010_auth_sync_attachments: index for the unlinked-attachment
-- cleanup (C32). The cleanup finds attachments with no message_id
-- older than 24h; the (message_id, created_at) index keeps that
-- scan cheap as uploads accumulate. Idempotent, adds no columns and
-- drops no data.
CREATE INDEX IF NOT EXISTS idx_attachments_unlinked ON attachments(message_id, created_at);
