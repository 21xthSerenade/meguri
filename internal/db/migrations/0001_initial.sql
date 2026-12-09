-- 0001_initial: foundation carried over from v0.2.1 into SQLite.
-- Providers, provider accounts, OAuth tokens, settings, local users.
-- Idempotent: every statement uses IF NOT EXISTS so a re-run is safe.

CREATE TABLE IF NOT EXISTS providers (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    tier             TEXT NOT NULL DEFAULT 'free',
    auth_kind        TEXT NOT NULL DEFAULT 'api_key',
    base_url         TEXT NOT NULL DEFAULT '',
    custom_endpoint  TEXT NOT NULL DEFAULT '',
    custom_headers   TEXT NOT NULL DEFAULT '{}',
    enabled          INTEGER NOT NULL DEFAULT 1,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS provider_accounts (
    id                 TEXT PRIMARY KEY,
    provider_id        TEXT NOT NULL REFERENCES providers(id),
    name               TEXT NOT NULL DEFAULT '',
    email              TEXT NOT NULL DEFAULT '',
    nickname           TEXT NOT NULL DEFAULT '',
    auth_kind          TEXT NOT NULL DEFAULT 'api_key',
    api_key_encrypted  BLOB,
    enabled            INTEGER NOT NULL DEFAULT 1,
    round_robin_order  INTEGER NOT NULL DEFAULT 0,
    created_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_provider_accounts_provider ON provider_accounts(provider_id);

CREATE TABLE IF NOT EXISTS oauth_tokens (
    id                      TEXT PRIMARY KEY,
    account_id              TEXT NOT NULL REFERENCES provider_accounts(id),
    provider_id             TEXT NOT NULL REFERENCES providers(id),
    access_token_encrypted  BLOB,
    refresh_token_encrypted BLOB,
    expires_at              TEXT NOT NULL DEFAULT '',
    token_type              TEXT NOT NULL DEFAULT 'Bearer',
    scope                   TEXT NOT NULL DEFAULT '',
    created_at              TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at              TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_oauth_tokens_account ON oauth_tokens(account_id);

CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS local_users (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL DEFAULT '',
    email                 TEXT NOT NULL UNIQUE,
    password_hash         TEXT NOT NULL,
    seed_phrase_encrypted BLOB,
    created_at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
