-- 0005_m6_features.sql: Subscription local overrides, override hit stats, and script version locking.

ALTER TABLE subscriptions ADD COLUMN encrypted_overrides BLOB;
ALTER TABLE previews ADD COLUMN override_hits_json TEXT NOT NULL DEFAULT '[]';

CREATE TABLE IF NOT EXISTS script_snapshots (
    id TEXT PRIMARY KEY,
    url_hash TEXT NOT NULL,
    encrypted_url BLOB NOT NULL,
    sha256 TEXT NOT NULL UNIQUE,
    encrypted_body BLOB NOT NULL,
    content_type TEXT NOT NULL DEFAULT 'application/javascript; charset=utf-8',
    size_bytes INTEGER NOT NULL DEFAULT 0,
    key_version INTEGER NOT NULL DEFAULT 1,
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS subscription_script_locks (
    id TEXT PRIMARY KEY,
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    script_name TEXT NOT NULL,
    original_url TEXT NOT NULL,
    snapshot_id TEXT NOT NULL REFERENCES script_snapshots(id) ON DELETE RESTRICT,
    sha256 TEXT NOT NULL,
    locked_by TEXT NOT NULL DEFAULT 'admin',
    locked_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (subscription_id, original_url)
);

CREATE INDEX IF NOT EXISTS idx_script_locks_subscription_id ON subscription_script_locks(subscription_id);
