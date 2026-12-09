-- 0006_agent: Agent Mode (GOAL.md, mandatory): plan-and-execute runs
-- with a permission gate, and Git integrations for Agent Mode.
--
-- agent_runs stores one run per agent task: the deterministic plan
-- (JSON), the step states (JSON), the files written (JSON), the
-- result summary, and the run status. Nothing is ever executed
-- without a recorded permission decision: permission is a column,
-- not a log line. git_integrations stores one row per Git host
-- (github/gitlab/bitbucket/gitea/codeberg); the token is stored
-- encrypted with the device key (AES-256-GCM, see internal/crypto)
-- and is never returned by any API.
-- Idempotent: every statement uses IF NOT EXISTS.

CREATE TABLE IF NOT EXISTS agent_runs (
    id               TEXT PRIMARY KEY,
    chat_id          TEXT NOT NULL DEFAULT '',
    kind             TEXT NOT NULL DEFAULT 'generic',
    title            TEXT NOT NULL DEFAULT '',
    prompt           TEXT NOT NULL DEFAULT '',
    model            TEXT NOT NULL DEFAULT 'auto',
    git_host         TEXT NOT NULL DEFAULT '',
    auto_activated   INTEGER NOT NULL DEFAULT 0,
    suspicious       INTEGER NOT NULL DEFAULT 0,
    status           TEXT NOT NULL DEFAULT 'awaiting_permission',
    permission       TEXT NOT NULL DEFAULT 'pending',
    plan_json        TEXT NOT NULL DEFAULT '[]',
    steps_json       TEXT NOT NULL DEFAULT '[]',
    files_json       TEXT NOT NULL DEFAULT '[]',
    result           TEXT NOT NULL DEFAULT '',
    error            TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status);
CREATE INDEX IF NOT EXISTS idx_agent_runs_created ON agent_runs(created_at);

CREATE TABLE IF NOT EXISTS git_integrations (
    host             TEXT PRIMARY KEY,
    account_name     TEXT NOT NULL DEFAULT '',
    auth_kind        TEXT NOT NULL DEFAULT 'pat',
    token_encrypted  BLOB NOT NULL,
    base_url         TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
