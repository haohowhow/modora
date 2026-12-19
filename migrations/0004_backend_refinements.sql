-- 0004_backend_refinements.sql: Manual draft tracking and source retry backoff.

ALTER TABLE subscriptions ADD COLUMN manual_draft INTEGER NOT NULL DEFAULT 0;

ALTER TABLE sources ADD COLUMN consecutive_failures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sources ADD COLUMN next_check_at TEXT;
ALTER TABLE sources ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
