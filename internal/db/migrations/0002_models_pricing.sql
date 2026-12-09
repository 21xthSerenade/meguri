-- 0002_models_pricing: synced model lists, live prices, FX rates.

CREATE TABLE IF NOT EXISTS models (
    id           TEXT PRIMARY KEY,
    provider_id  TEXT NOT NULL REFERENCES providers(id),
    name         TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    context_size INTEGER NOT NULL DEFAULT 0,
    is_free      INTEGER NOT NULL DEFAULT 0,
    deprecated   INTEGER NOT NULL DEFAULT 0,
    capabilities TEXT NOT NULL DEFAULT '[]',
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (provider_id, name)
);
CREATE INDEX IF NOT EXISTS idx_models_provider ON models(provider_id);

CREATE TABLE IF NOT EXISTS model_pricing (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    model_id            TEXT NOT NULL REFERENCES models(id),
    input_per_1m        REAL NOT NULL,
    cached_input_per_1m REAL NOT NULL DEFAULT 0,
    output_per_1m       REAL NOT NULL,
    currency            TEXT NOT NULL DEFAULT 'USD',
    source              TEXT NOT NULL DEFAULT '',
    updated_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (model_id)
);

CREATE TABLE IF NOT EXISTS fx_rates (
    currency_pair TEXT PRIMARY KEY,
    rate          REAL NOT NULL,
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
