-- 0006_script_lock_url_encryption.sql: Encrypt script lock URLs at rest.

ALTER TABLE subscription_script_locks ADD COLUMN encrypted_url BLOB;
ALTER TABLE subscription_script_locks ADD COLUMN url_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE subscription_script_locks ADD COLUMN key_version INTEGER NOT NULL DEFAULT 1;
