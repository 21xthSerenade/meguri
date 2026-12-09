-- 0010_keeper_runs_archived: persist how many memories a keeper run
-- archived (Gap: KeeperRun.Archived was set by RunRules but never
-- written to keeper_runs, so the count was lost on every run).
-- Idempotent pattern like 0009: runs once via schema_migrations.

ALTER TABLE keeper_runs ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
