package release

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/surge"
)

const scriptAssetTokenPurpose = "script-asset"

func (s *Service) scriptAssetURL(sha256Hex string) string {
	token := s.box.SignToken(scriptAssetTokenPurpose, sha256Hex)
	return s.publicURL + "/sub-asset/" + token + "/" + sha256Hex + ".js"
}

func (s *Service) loadLockedScriptMapWith(ctx context.Context, q dbQueryer, subscriptionID string) (map[string]string, map[string]ScriptLockRecord, error) {
	rows, err := q.QueryContext(ctx, `
SELECT l.id, l.subscription_id, l.script_name, l.original_url, l.encrypted_url, l.snapshot_id, l.sha256, l.locked_by, l.locked_at,
       COALESCE(sn.size_bytes, 0)
FROM subscription_script_locks l
LEFT JOIN script_snapshots sn ON sn.id = l.snapshot_id
WHERE l.subscription_id = ?
ORDER BY l.original_url ASC, l.id ASC`, subscriptionID)
	if err != nil {
		return nil, nil, internalError(err)
	}
	defer func() { _ = rows.Close() }()

	urlMap := make(map[string]string)
	byURL := make(map[string]ScriptLockRecord)
	for rows.Next() {
		var rec ScriptLockRecord
		var encURL []byte
		if err := rows.Scan(&rec.ID, &rec.SubscriptionID, &rec.ScriptName, &rec.OriginalURL, &encURL, &rec.SnapshotID, &rec.SHA256, &rec.LockedBy, &rec.LockedAt, &rec.SizeBytes); err != nil {
			return nil, nil, internalError(err)
		}
		if len(encURL) > 0 {
			if plainURL, decErr := s.decryptString(encURL); decErr == nil && plainURL != "" {
				rec.OriginalURL = plainURL
			}
		}
		rec.LockedAt = normalizeTime(rec.LockedAt)
		rec.PinnedURL = s.scriptAssetURL(rec.SHA256)
		urlMap[rec.OriginalURL] = rec.PinnedURL
		byURL[rec.OriginalURL] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, nil, internalError(err)
	}
	return urlMap, byURL, nil
}

// ListSubscriptionScripts returns all external HTTPS scripts referenced by the
// subscription's enabled draft modules joined with any active lock records.
func (s *Service) ListSubscriptionScripts(ctx context.Context, subscriptionID string) ([]SubscriptionScriptView, error) {
	row, err := s.loadSubscriptionRow(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	inputs, err := s.loadPreviewInputsWith(ctx, s.db, row)
	if err != nil {
		return nil, err
	}
	refs := surge.ExtractScriptRefs(inputs.compileModules)
	_, byURL, err := s.loadLockedScriptMapWith(ctx, s.db, subscriptionID)
	if err != nil {
		return nil, err
	}

	views := make([]SubscriptionScriptView, 0, len(refs)+len(byURL))
	seenURL := make(map[string]bool, len(refs))
	for _, ref := range refs {
		view := SubscriptionScriptView{
			ScriptName:    ref.ScriptName,
			OriginalURL:   ref.URL,
			InstanceID:    ref.InstanceID,
			InstanceAlias: ref.InstanceAlias,
		}
		if lock, ok := byURL[ref.URL]; ok {
			view.Locked = true
			view.LockID = lock.ID
			view.SHA256 = lock.SHA256
			view.PinnedURL = lock.PinnedURL
			view.SizeBytes = lock.SizeBytes
			view.LockedAt = lock.LockedAt
			seenURL[ref.URL] = true
		}
		views = append(views, view)
	}
	// Surface orphan locks so users can still inspect or unlock them.
	for _, lock := range byURL {
		if seenURL[lock.OriginalURL] {
			continue
		}
		views = append(views, SubscriptionScriptView{
			ScriptName:  lock.ScriptName,
			OriginalURL: lock.OriginalURL,
			Locked:      true,
			LockID:      lock.ID,
			SHA256:      lock.SHA256,
			PinnedURL:   lock.PinnedURL,
			SizeBytes:   lock.SizeBytes,
			LockedAt:    lock.LockedAt,
		})
	}
	return views, nil
}

// LockSubscriptionScript fetches an external HTTPS script outside any DB
// transaction, persists an encrypted immutable snapshot, and pins it for the
// subscription.
func (s *Service) LockSubscriptionScript(ctx context.Context, actor, subscriptionID, scriptName, originalURL string) (ScriptLockRecord, error) {
	originalURL = strings.TrimSpace(originalURL)
	if err := fetch.ValidateURL(originalURL); err != nil {
		return ScriptLockRecord{}, mapFetchError(err)
	}
	row, err := s.loadSubscriptionRow(ctx, subscriptionID)
	if err != nil {
		return ScriptLockRecord{}, err
	}
	scriptName = strings.TrimSpace(scriptName)
	if scriptName == "" {
		scriptName = originalURL
	}

	resp, err := s.fetcher.Fetch(ctx, fetch.Request{URL: originalURL})
	if err != nil {
		return ScriptLockRecord{}, mapFetchError(err)
	}
	if resp.NotModified || len(resp.Body) == 0 {
		return ScriptLockRecord{}, &Error{Status: http.StatusUnprocessableEntity, Code: "EMPTY_RESPONSE", Message: "脚本响应为空"}
	}

	sum := sha256.Sum256(resp.Body)
	bodySHA := hex.EncodeToString(sum[:])
	urlHash := sha256Hex([]byte(originalURL))
	encURL, err := s.encryptString(originalURL)
	if err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	encBody, err := s.encrypt(resp.Body)
	if err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	now := formatTime(s.now())
	snapshotID := newID("snap_", 8)
	lockID := newID("slk_", 8)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO script_snapshots (id, url_hash, encrypted_url, sha256, encrypted_body, content_type, size_bytes, key_version, fetched_at)
VALUES (?, ?, ?, ?, ?, 'application/javascript; charset=utf-8', ?, ?, ?)`,
		snapshotID, urlHash, encURL, bodySHA, encBody, len(resp.Body), s.box.KeyVersion(), now); err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	var existingSnapID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM script_snapshots WHERE sha256 = ?`, bodySHA).Scan(&existingSnapID); err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	snapshotID = existingSnapID

	maskedURL := notify.MaskURL(originalURL)
	var existingLockID string
	err = tx.QueryRowContext(ctx, `
SELECT id FROM subscription_script_locks
WHERE subscription_id = ? AND (url_hash = ? OR (url_hash = '' AND original_url = ?))`,
		subscriptionID, urlHash, originalURL).Scan(&existingLockID)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO subscription_script_locks (id, subscription_id, script_name, original_url, encrypted_url, url_hash, key_version, snapshot_id, sha256, locked_by, locked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			lockID, subscriptionID, scriptName, maskedURL, encURL, urlHash, s.box.KeyVersion(), snapshotID, bodySHA, actor, now); err != nil {
			return ScriptLockRecord{}, internalError(err)
		}
	} else if err != nil {
		return ScriptLockRecord{}, internalError(err)
	} else {
		lockID = existingLockID
		if _, err := tx.ExecContext(ctx, `
UPDATE subscription_script_locks SET script_name = ?, original_url = ?, encrypted_url = ?, url_hash = ?, key_version = ?, snapshot_id = ?, sha256 = ?, locked_by = ?, locked_at = ?
WHERE id = ?`,
			scriptName, maskedURL, encURL, urlHash, s.box.KeyVersion(), snapshotID, bodySHA, actor, now, lockID); err != nil {
			return ScriptLockRecord{}, internalError(err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET draft_revision = draft_revision + 1, manual_draft = 1, updated_at = ? WHERE id = ?`, now, subscriptionID); err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.script_lock", "subscription", subscriptionID, row.Name, "success",
		fmt.Sprintf("锁定脚本「%s」（SHA-256 %s）", scriptName, shortSHA(bodySHA))); err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return ScriptLockRecord{}, internalError(err)
	}
	return ScriptLockRecord{
		ID:             lockID,
		SubscriptionID: subscriptionID,
		ScriptName:     scriptName,
		OriginalURL:    originalURL,
		SnapshotID:     snapshotID,
		SHA256:         bodySHA,
		PinnedURL:      s.scriptAssetURL(bodySHA),
		SizeBytes:      len(resp.Body),
		LockedBy:       actor,
		LockedAt:       now,
	}, nil
}

// LockAllSubscriptionScripts fetches and locks every external HTTPS script referenced
// by the subscription's enabled draft modules.
func (s *Service) LockAllSubscriptionScripts(ctx context.Context, actor, subscriptionID string) ([]ScriptLockRecord, error) {
	row, err := s.loadSubscriptionRow(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	inputs, err := s.loadPreviewInputsWith(ctx, s.db, row)
	if err != nil {
		return nil, err
	}
	refs := surge.ExtractScriptRefs(inputs.compileModules)
	seen := make(map[string]bool)
	locks := make([]ScriptLockRecord, 0, len(refs))
	for _, ref := range refs {
		if seen[ref.URL] {
			continue
		}
		seen[ref.URL] = true
		rec, err := s.LockSubscriptionScript(ctx, actor, subscriptionID, ref.ScriptName, ref.URL)
		if err != nil {
			return nil, err
		}
		locks = append(locks, rec)
	}
	return locks, nil
}

// UnlockSubscriptionScript removes a subscription's script lock while preserving
// the underlying snapshot so historical releases remain reproducible.
func (s *Service) UnlockSubscriptionScript(ctx context.Context, actor, subscriptionID, lockID string) error {
	row, err := s.loadSubscriptionRow(ctx, subscriptionID)
	if err != nil {
		return err
	}
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var scriptName string
	err = tx.QueryRowContext(ctx, `SELECT script_name FROM subscription_script_locks WHERE id = ? AND subscription_id = ?`, lockID, subscriptionID).Scan(&scriptName)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound("SCRIPT_LOCK_NOT_FOUND", "未找到指定的脚本锁定记录")
	}
	if err != nil {
		return internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM subscription_script_locks WHERE id = ? AND subscription_id = ?`, lockID, subscriptionID); err != nil {
		return internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET draft_revision = draft_revision + 1, manual_draft = 1, updated_at = ? WHERE id = ?`, now, subscriptionID); err != nil {
		return internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.script_unlock", "subscription", subscriptionID, row.Name, "success",
		"解除脚本锁定「"+scriptName+"」"); err != nil {
		return internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return internalError(err)
	}
	return nil
}

// DownloadScriptAsset serves an immutable locked script snapshot after verifying
// the HMAC capability token scoped to the script SHA-256 digest.
func (s *Service) DownloadScriptAsset(ctx context.Context, token, sha256Digest, ifNoneMatch string) (DownloadResult, error) {
	sha256Digest = strings.ToLower(strings.TrimSpace(sha256Digest))
	if len(sha256Digest) != 64 || !s.box.VerifyToken(scriptAssetTokenPurpose, sha256Digest, token) {
		return DownloadResult{}, notFound("ASSET_NOT_FOUND", "脚本资源地址无效")
	}
	var encryptedBody []byte
	err := s.db.QueryRowContext(ctx, `SELECT encrypted_body FROM script_snapshots WHERE sha256 = ?`, sha256Digest).Scan(&encryptedBody)
	if errors.Is(err, sql.ErrNoRows) {
		return DownloadResult{}, notFound("ASSET_NOT_FOUND", "脚本资源不存在")
	}
	if err != nil {
		return DownloadResult{}, internalError(err)
	}
	etag := `"` + sha256Digest + `"`
	if etagMatches(ifNoneMatch, etag) {
		return DownloadResult{NotModified: true, ETag: etag, SHA256: sha256Digest}, nil
	}
	body, err := s.decrypt(encryptedBody)
	if err != nil {
		return DownloadResult{}, internalError(err)
	}
	return DownloadResult{Artifact: body, ETag: etag, SHA256: sha256Digest}, nil
}
