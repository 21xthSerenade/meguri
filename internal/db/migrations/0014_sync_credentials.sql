-- 0014_sync_credentials: long-lived sync credentials + peer records (C24).
--
-- The 6-digit pair code stays single-use (5 minutes), so after pairing
-- the devices need a credential that survives: a per-device sync
-- credential. sync_credentials lives on the device that ISSUED it (the
-- old device): one row per paired device, the 32-byte secret stored
-- encrypted with this device's device key (never plaintext, never
-- hashed-only — the server must be able to use it as the delta
-- encryption key), revocable by the user at any time. sync_peers lives
-- on the device that HOLDS the credential (the new device): the peer
-- origin to pull from / push to, the same secret encrypted with this
-- device's device key, and the pull/push watermarks. Neither table
-- leaves the device except inside an encrypted snapshot (the grant is
-- embedded in the pair snapshot, encrypted with the pair key).
-- Idempotent: every statement uses IF NOT EXISTS.
CREATE TABLE IF NOT EXISTS sync_credentials (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL REFERENCES local_users(id),
    device_label     TEXT NOT NULL DEFAULT '',
    secret_encrypted BLOB NOT NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    last_used_at     TEXT NOT NULL DEFAULT '',
    revoked_at       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sync_credentials_user ON sync_credentials(user_id);
CREATE TABLE IF NOT EXISTS sync_peers (
    credential_id    TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL REFERENCES local_users(id),
    origin           TEXT NOT NULL,
    device_label     TEXT NOT NULL DEFAULT '',
    secret_encrypted BLOB NOT NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    last_pull_at     TEXT NOT NULL DEFAULT '',
    last_push_at     TEXT NOT NULL DEFAULT '',
    last_sync_at     TEXT NOT NULL DEFAULT '',
    last_error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sync_peers_user ON sync_peers(user_id);
