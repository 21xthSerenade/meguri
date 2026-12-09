-- 0004_budgets: monthly budgets and per-provider sub-budgets.
-- scope is 'monthly' (whole app) or 'provider' (provider_id set).

CREATE TABLE IF NOT EXISTS budgets (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    scope       TEXT NOT NULL DEFAULT 'monthly',
    provider_id TEXT NOT NULL DEFAULT '',
    amount      REAL NOT NULL,
    currency    TEXT NOT NULL DEFAULT 'USD',
    period      TEXT NOT NULL DEFAULT 'monthly',
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_budgets_provider ON budgets(provider_id);
