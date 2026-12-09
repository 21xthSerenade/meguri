-- 0009_keeper_attempts: record how many model attempts an LLM keeper
-- run made (Gap 6 rotation: the keeper retries with the next model
-- when quota/auth fails, max 3 attempts; the serving model is the
-- keeper_runs.model column). Idempotent: ADD COLUMN guarded by a
-- check that the column does not exist yet is not possible in plain
-- SQLite, so this migration runs once via schema_migrations like
-- the others.

ALTER TABLE keeper_runs ADD COLUMN attempts INTEGER NOT NULL DEFAULT 1;
