-- 0010_provider_fixes: per-account/per-provider settings for the
-- v0.3.0 provider/quota/pricing fixes (B03-B05, B10-B12).
--
-- provider_accounts gains a per-account default model, a Thinking
-- level, and a manual quota limit (with its reset time) so quota
-- bars/warnings can work for providers that expose no quota API.
-- providers gains a provider-level Thinking level (Advanced page).
-- smart_combos + combo_members back Smart Combos as real DB rows.
-- Idempotent: every statement uses IF NOT EXISTS.

ALTER TABLE provider_accounts ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE provider_accounts ADD COLUMN thinking_level TEXT NOT NULL DEFAULT '';
ALTER TABLE provider_accounts ADD COLUMN manual_quota_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE provider_accounts ADD COLUMN manual_quota_reset TEXT NOT NULL DEFAULT '';

ALTER TABLE providers ADD COLUMN thinking_level TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS smart_combos (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS combo_members (
    combo_id    TEXT NOT NULL REFERENCES smart_combos(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL DEFAULT 0,
    provider_id TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (combo_id, position)
);
CREATE INDEX IF NOT EXISTS idx_combo_members_combo ON combo_members(combo_id);
