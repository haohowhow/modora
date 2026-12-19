-- 0003_core.sql: Accounts, sessions, source candidates, preview metadata, idempotency, and settings.

CREATE TABLE IF NOT EXISTS admin_users (
    id TEXT PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS admin_sessions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES admin_users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    scope TEXT NOT NULL,
    key TEXT NOT NULL,
    response_json TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (scope, key)
);

ALTER TABLE sources ADD COLUMN label TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN candidate_version_id TEXT REFERENCES source_versions(id) ON DELETE SET NULL;

ALTER TABLE instances ADD COLUMN sensitive_args_json TEXT NOT NULL DEFAULT '[]';

ALTER TABLE subscriptions ADD COLUMN last_upstream_check_at TEXT;
ALTER TABLE subscriptions ADD COLUMN last_published_at TEXT;
ALTER TABLE subscriptions ADD COLUMN last_downloaded_at TEXT;

ALTER TABLE previews ADD COLUMN change_summary_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE previews ADD COLUMN risks_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE previews ADD COLUMN blocked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE previews ADD COLUMN unchanged_from_active INTEGER NOT NULL DEFAULT 0;

ALTER TABLE audit_events ADD COLUMN target_label TEXT NOT NULL DEFAULT '';
ALTER TABLE tokens ADD COLUMN name TEXT NOT NULL DEFAULT '';
