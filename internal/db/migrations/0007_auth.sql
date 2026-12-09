-- 0007_auth: local auth sessions + device-pairing tokens (Auth/Sync slice).
-- Local auth only: no central server. Sessions are random tokens stored
-- hashed (SHA-256); pair tokens are one 6-digit code + QR payload, one
-- active token per user, 5-minute TTL, single use, wrong code burns the
-- token (the server auto-generates a fresh one on the next status check).
-- Idempotent: every statement uses IF NOT EXISTS so a re-run is safe.

CREATE TABLE IF NOT EXISTS auth_sessions (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES local_users(id),
    token_hash    TEXT NOT NULL UNIQUE,
    device_label  TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    expires_at    TEXT NOT NULL,
    last_seen_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_user ON auth_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_token ON auth_sessions(token_hash);

CREATE TABLE IF NOT EXISTS auth_pair_tokens (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES local_users(id),
    code_hash  TEXT NOT NULL,
    token      TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    expires_at TEXT NOT NULL,
    used_at    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_auth_pair_tokens_user ON auth_pair_tokens(user_id);
