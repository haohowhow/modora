package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modora.local/server/internal/secret"
)

const (
	keyCanarySettingKey = "master_key_canary"
	keyCanaryPlaintext  = "modora-key-canary-v1"
)

// ErrKeyMismatch indicates the configured master encryption key cannot decrypt the database canary or existing records.
var ErrKeyMismatch = errors.New("master encryption key does not match database")

type keyCanaryPayload struct {
	V    int    `json:"v"`
	Data string `json:"data"`
}

// ActiveReleaseSummary records an active subscription release in VerifyReport.
type ActiveReleaseSummary struct {
	Slug   string `json:"slug"`
	Seq    int    `json:"seq"`
	SHA256 string `json:"sha256"`
}

// VerifyReport summarizes database integrity, schema, key verification, and record counts.
type VerifyReport struct {
	DBPath                   string                 `json:"db_path"`
	IntegrityOK              bool                   `json:"integrity_ok"`
	SchemaVersion            string                 `json:"schema_version"`
	KeyChecked               bool                   `json:"key_checked"`
	KeyValid                 bool                   `json:"key_valid"`
	InstanceCount            int                    `json:"instance_count"`
	SubscriptionCount        int                    `json:"subscription_count"`
	ActiveSubscriptionTokens int                    `json:"active_subscription_tokens"`
	ActiveAPITokens          int                    `json:"active_api_tokens"`
	ActiveReleases           []ActiveReleaseSummary `json:"active_releases"`
}

// VerifyKeyCanary checks that box can decrypt the stored canary (or an existing encrypted
// record when upgrading from a pre-canary database).
func (s *Store) VerifyKeyCanary(ctx context.Context, box *secret.Box) error {
	if box == nil {
		return nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE key = ?`, keyCanarySettingKey).Scan(&raw)
	if err == nil {
		var payload keyCanaryPayload
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return fmt.Errorf("%w: invalid canary payload", ErrKeyMismatch)
		}
		cipherBytes, err := base64.StdEncoding.DecodeString(payload.Data)
		if err != nil {
			return fmt.Errorf("%w: invalid canary encoding", ErrKeyMismatch)
		}
		plain, err := box.Decrypt(cipherBytes)
		if err != nil || string(plain) != keyCanaryPlaintext {
			return ErrKeyMismatch
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read key canary: %w", err)
	}

	// Pre-canary database: try decrypting one existing encrypted row if any exist.
	queries := []string{
		`SELECT encrypted_raw FROM source_versions LIMIT 1`,
		`SELECT encrypted_artifact FROM releases LIMIT 1`,
		`SELECT encrypted_value FROM argument_values LIMIT 1`,
		`SELECT encrypted_url FROM sources WHERE encrypted_url IS NOT NULL AND length(encrypted_url) > 0 LIMIT 1`,
	}
	for _, q := range queries {
		var blob []byte
		qErr := s.db.QueryRowContext(ctx, q).Scan(&blob)
		if errors.Is(qErr, sql.ErrNoRows) {
			continue
		}
		if qErr != nil {
			return fmt.Errorf("probe encrypted data: %w", qErr)
		}
		if len(blob) == 0 {
			continue
		}
		if _, decErr := box.Decrypt(blob); decErr != nil {
			return ErrKeyMismatch
		}
		return nil
	}
	return nil
}

// VerifyOrInitKeyCanary verifies the master key against existing data and, when
// persistent is true and no canary row exists yet, writes one.
func (s *Store) VerifyOrInitKeyCanary(ctx context.Context, box *secret.Box, persistent bool) error {
	if box == nil {
		return nil
	}
	if err := s.VerifyKeyCanary(ctx, box); err != nil {
		return err
	}
	if !persistent {
		return nil
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM settings WHERE key = ?`, keyCanarySettingKey).Scan(&exists); err != nil {
		return fmt.Errorf("check key canary: %w", err)
	}
	if exists > 0 {
		return nil
	}
	cipherBytes, err := box.Encrypt([]byte(keyCanaryPlaintext))
	if err != nil {
		return fmt.Errorf("encrypt key canary: %w", err)
	}
	encoded, err := json.Marshal(keyCanaryPayload{
		V:    box.KeyVersion(),
		Data: base64.StdEncoding.EncodeToString(cipherBytes),
	})
	if err != nil {
		return fmt.Errorf("encode key canary: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, `
INSERT INTO settings (key, value_json, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO NOTHING`, keyCanarySettingKey, string(encoded), now)
	if err != nil {
		return fmt.Errorf("store key canary: %w", err)
	}
	return nil
}

// IntegrityCheck runs SQLite PRAGMA integrity_check and fails unless the single result is "ok".
func (s *Store) IntegrityCheck(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `PRAGMA integrity_check;`)
	if err != nil {
		return fmt.Errorf("integrity_check: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("scan integrity_check: %w", err)
		}
		results = append(results, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate integrity_check: %w", err)
	}
	if len(results) != 1 || results[0] != "ok" {
		return fmt.Errorf("integrity_check failed: %v", results)
	}
	return nil
}

// Backup writes a consistent online SQLite snapshot to destPath (refusing to overwrite
// an existing file), verifies its integrity, sets 0600 permissions, and atomically moves it in place.
func (s *Store) Backup(ctx context.Context, destPath string) error {
	if destPath == "" {
		return errors.New("backup destination path must not be empty")
	}
	if _, err := os.Stat(destPath); err == nil {
		return fmt.Errorf("backup destination %q already exists", destPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat backup destination %q: %w", destPath, err)
	}
	dir := filepath.Dir(destPath)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create backup directory %q: %w", dir, err)
		}
	}

	tmpFile, err := os.CreateTemp(dir, ".modora-backup-*.db")
	if err != nil {
		return fmt.Errorf("create temp backup file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	// VACUUM INTO requires the destination file to not exist yet.
	_ = os.Remove(tmpPath)
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
			_ = os.Remove(tmpPath + "-wal")
			_ = os.Remove(tmpPath + "-shm")
		}
	}()

	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, tmpPath); err != nil {
		return fmt.Errorf("vacuum backup: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod backup: %w", err)
	}

	checkDB, err := sql.Open("sqlite", "file:"+tmpPath+"?mode=ro&immutable=1")
	if err != nil {
		return fmt.Errorf("open backup snapshot for verification: %w", err)
	}
	checkStore := &Store{db: checkDB}
	checkErr := checkStore.IntegrityCheck(ctx)
	_ = checkStore.Close()
	if checkErr != nil {
		return fmt.Errorf("backup snapshot failed integrity check: %w", checkErr)
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("finalize backup file: %w", err)
	}
	cleanup = false
	return nil
}

// InspectBackupOrDB opens dbPath, verifies SQLite integrity, schema version,
// optional master key canary, and summarizes stored records.
func InspectBackupOrDB(ctx context.Context, dbPath string, box *secret.Box) (VerifyReport, error) {
	report := VerifyReport{
		DBPath:         dbPath,
		ActiveReleases: []ActiveReleaseSummary{},
	}
	st, err := Open(dbPath)
	if err != nil {
		return report, err
	}
	defer func() { _ = st.Close() }()

	if err := st.IntegrityCheck(ctx); err != nil {
		return report, err
	}
	report.IntegrityOK = true

	ver, err := st.SchemaVersion(ctx)
	if err != nil {
		return report, fmt.Errorf("schema version: %w", err)
	}
	report.SchemaVersion = ver

	if box != nil {
		report.KeyChecked = true
		if err := st.VerifyKeyCanary(ctx, box); err != nil {
			return report, err
		}
		report.KeyValid = true
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM instances WHERE archived_at IS NULL`).Scan(&report.InstanceCount)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM subscriptions`).Scan(&report.SubscriptionCount)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM tokens WHERE kind = 'subscription' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at = '' OR expires_at > ?)`, now).Scan(&report.ActiveSubscriptionTokens)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM tokens WHERE kind = 'api' AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at = '' OR expires_at > ?)`, now).Scan(&report.ActiveAPITokens)

	rows, err := st.db.QueryContext(ctx, `
SELECT s.slug, r.seq, r.sha256
FROM subscriptions s
JOIN releases r ON r.id = s.active_release_id
ORDER BY s.slug ASC`)
	if err == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item ActiveReleaseSummary
			if scanErr := rows.Scan(&item.Slug, &item.Seq, &item.SHA256); scanErr == nil {
				report.ActiveReleases = append(report.ActiveReleases, item)
			}
		}
	}
	return report, nil
}
