-- 0005_memory: shared memory owned by the app (GOAL.md: front AI
-- writes it, a separate back/keeper AI tidies it).
--
-- Three tiers in spirit (raw -> summary -> fact) live in one table
-- here: kind distinguishes facts, preferences, projects, people and
-- decisions; nothing is ever hard-deleted, only superseded or
-- archived, and every change is written to memory_events so the user
-- can review what the keeper did. Real app starts empty: no seed rows.
-- Idempotent: every statement uses IF NOT EXISTS.

CREATE TABLE IF NOT EXISTS memories (
    id               TEXT PRIMARY KEY,
    kind             TEXT NOT NULL DEFAULT 'fact',
    content          TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL DEFAULT 'user',
    source_detail    TEXT NOT NULL DEFAULT '',
    importance       REAL NOT NULL DEFAULT 0.5,
    pinned           INTEGER NOT NULL DEFAULT 0,
    status           TEXT NOT NULL DEFAULT 'active',
    last_accessed_at TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_memories_status ON memories(status);
CREATE INDEX IF NOT EXISTS idx_memories_kind ON memories(kind);
CREATE INDEX IF NOT EXISTS idx_memories_created ON memories(created_at);

CREATE TABLE IF NOT EXISTS memory_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    memory_id   TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL DEFAULT 'create',
    actor       TEXT NOT NULL DEFAULT 'user',
    before_text TEXT NOT NULL DEFAULT '',
    after_text  TEXT NOT NULL DEFAULT '',
    reason      TEXT NOT NULL DEFAULT '',
    reviewed    INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_memory_events_memory ON memory_events(memory_id);
CREATE INDEX IF NOT EXISTS idx_memory_events_created ON memory_events(created_at);

CREATE TABLE IF NOT EXISTS keeper_runs (
    id          TEXT PRIMARY KEY,
    mode        TEXT NOT NULL DEFAULT 'rules',
    model       TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'ok',
    merged      INTEGER NOT NULL DEFAULT 0,
    superseded  INTEGER NOT NULL DEFAULT 0,
    proposals   INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    finished_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_keeper_runs_started ON keeper_runs(started_at);
