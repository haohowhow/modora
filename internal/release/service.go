package release

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"modora.local/server/internal/auditctx"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/secret"
)

// Options configures a release service.
type Options struct {
	PublicURL      string
	RetainReleases int
	CheckInterval  time.Duration
	Clock          func() time.Time
	Notifier       notify.Sender
}

// Service orchestrates module persistence, subscription compilation, previews,
// atomic publishing, rollback, and subscription downloads.
type Service struct {
	db             *sql.DB
	box            *secret.Box
	fetcher        fetch.Fetcher
	notifier       notify.Sender
	publicURL      string
	retainReleases int
	checkInterval  time.Duration
	clock          func() time.Time
	notifyWG       sync.WaitGroup
}

// NewService creates a release service.
func NewService(db *sql.DB, box *secret.Box, fetcher fetch.Fetcher, opts Options) *Service {
	if fetcher == nil {
		fetcher = fetch.NewClient()
	}
	if opts.Notifier == nil {
		opts.Notifier = notify.NewHTTPClientSender()
	}
	if opts.RetainReleases <= 0 {
		opts.RetainReleases = 30
	}
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = 6 * time.Hour
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	opts.PublicURL = strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/")
	return &Service{
		db:             db,
		box:            box,
		fetcher:        fetcher,
		notifier:       opts.Notifier,
		publicURL:      opts.PublicURL,
		retainReleases: opts.RetainReleases,
		checkInterval:  opts.CheckInterval,
		clock:          opts.Clock,
	}
}

func (s *Service) now() time.Time { return s.clock().UTC() }

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Parse(time.RFC3339, raw)
}

func normalizeTime(raw string) string {
	if raw == "" {
		return ""
	}
	if t, err := parseTime(raw); err == nil {
		return formatTime(t)
	}
	return raw
}

func stringPtrified(raw sql.NullString) *string {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	formatted := normalizeTime(raw.String)
	return &formatted
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func randomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func newID(prefix string, bytesLen int) string {
	return prefix + randomHex(bytesLen)
}

func (s *Service) encrypt(plaintext []byte) ([]byte, error) {
	if s.box == nil {
		return nil, errors.New("encryption box is not configured")
	}
	return s.box.Encrypt(plaintext)
}

func (s *Service) decrypt(ciphertext []byte) ([]byte, error) {
	if s.box == nil {
		return nil, errors.New("encryption box is not configured")
	}
	return s.box.Decrypt(ciphertext)
}

func (s *Service) encryptString(value string) ([]byte, error) {
	return s.encrypt([]byte(value))
}

func (s *Service) decryptString(ciphertext []byte) (string, error) {
	raw, err := s.decrypt(ciphertext)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *Service) downloadURL(rawToken, slug string) string {
	base := s.publicURL
	return base + "/sub/" + rawToken + "/" + slug + ".sgmodule"
}

type dbQueryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type auditExecutor = dbQueryer

func (s *Service) recordAudit(ctx context.Context, actor, action, targetType, targetID, targetLabel, outcome, detail string) error {
	return s.recordAuditWith(ctx, s.db, actor, action, targetType, targetID, targetLabel, outcome, detail)
}

func (s *Service) recordAuditWith(ctx context.Context, execer auditExecutor, actor, action, targetType, targetID, targetLabel, outcome, detail string) error {
	if strings.TrimSpace(actor) == "" {
		actor = "admin"
	}
	id := newID("aud_", 8)
	detailJSON, _ := json.Marshal(map[string]string{"detail": detail})
	_, err := execer.ExecContext(ctx, `
INSERT INTO audit_events (id, actor, action, target_type, target_id, target_label, outcome, request_id, detail_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, actor, action, targetType, targetID, targetLabel, outcome, auditctx.RequestID(ctx), string(detailJSON), formatTime(s.now()))
	if err != nil {
		return fmt.Errorf("record audit: %w", err)
	}
	return nil
}

// GetPolicyAllowlist returns the configured known policy names.
func (s *Service) GetPolicyAllowlist(ctx context.Context) ([]string, error) {
	return s.getPolicyAllowlistWith(ctx, s.db)
}

func (s *Service) getPolicyAllowlistWith(ctx context.Context, q dbQueryer) ([]string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE key = 'policy_allowlist'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load policy allowlist: %w", err)
	}
	var policies []string
	if err := json.Unmarshal([]byte(raw), &policies); err != nil {
		return nil, fmt.Errorf("decode policy allowlist: %w", err)
	}
	if policies == nil {
		policies = []string{}
	}
	return policies, nil
}

// UpdatePolicyAllowlist replaces the known policy names.
func (s *Service) UpdatePolicyAllowlist(ctx context.Context, actor string, policies []string) ([]string, error) {
	deduped := make([]string, 0, len(policies))
	seen := make(map[string]bool)
	for _, raw := range policies {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		deduped = append(deduped, value)
	}
	encoded, err := json.Marshal(deduped)
	if err != nil {
		return nil, internalError(err)
	}
	now := formatTime(s.now())
	_, err = s.db.ExecContext(ctx, `
INSERT INTO settings (key, value_json, updated_at) VALUES ('policy_allowlist', ?, ?)
ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at`,
		string(encoded), now)
	if err != nil {
		return nil, internalError(err)
	}
	_ = s.recordAudit(ctx, actor, "policy_allowlist.update", "system", "policy_allowlist", "主配置策略清单", "success", fmt.Sprintf("更新策略白名单（共 %d 项）", len(deduped)))
	return deduped, nil
}

// AuditFilter constrains audit event listing and pagination.
type AuditFilter struct {
	Query  string
	Action string
	Actor  string
	Limit  int
	Offset int
}

// ListAuditEvents returns recent audit events newest first.
func (s *Service) ListAuditEvents(ctx context.Context, limit int) ([]AuditEventRecord, error) {
	events, _, err := s.ListAuditEventsFiltered(ctx, AuditFilter{Limit: limit})
	return events, err
}

// ListAuditEventsFiltered returns matching audit events newest first and the total count before pagination.
func (s *Service) ListAuditEventsFiltered(ctx context.Context, f AuditFilter) ([]AuditEventRecord, int, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	var conds []string
	var args []any
	if action := strings.TrimSpace(f.Action); action != "" {
		conds = append(conds, "action = ?")
		args = append(args, action)
	}
	if actor := strings.TrimSpace(f.Actor); actor != "" {
		conds = append(conds, "actor = ?")
		args = append(args, actor)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(actor LIKE ? OR action LIKE ? OR target_label LIKE ? OR target_id LIKE ? OR detail_json LIKE ?)")
		args = append(args, like, like, like, like, like)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events`+where, args...).Scan(&total); err != nil {
		return nil, 0, internalError(err)
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `
SELECT id, actor, action, target_type, target_id, target_label, outcome, request_id, detail_json, created_at
FROM audit_events`+where+` ORDER BY created_at DESC, rowid DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, internalError(err)
	}
	defer func() { _ = rows.Close() }()
	events := make([]AuditEventRecord, 0)
	for rows.Next() {
		var evt AuditEventRecord
		var detailJSON, createdAt string
		if err := rows.Scan(&evt.ID, &evt.Actor, &evt.Action, &evt.TargetType, &evt.TargetID, &evt.TargetLabel, &evt.Outcome, &evt.RequestID, &detailJSON, &createdAt); err != nil {
			return nil, 0, internalError(err)
		}
		evt.Detail = extractAuditDetail(detailJSON)
		evt.CreatedAt = normalizeTime(createdAt)
		events = append(events, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, internalError(err)
	}
	return events, total, nil
}

func extractAuditDetail(raw string) string {
	var asMap map[string]any
	if err := json.Unmarshal([]byte(raw), &asMap); err == nil {
		if detail, ok := asMap["detail"].(string); ok {
			return detail
		}
		return raw
	}
	var asString string
	if err := json.Unmarshal([]byte(raw), &asString); err == nil {
		return asString
	}
	return raw
}

func (s *Service) touchSubscriptionsForSource(ctx context.Context, execer auditExecutor, sourceID string, now string, bumpDraft bool, markManual bool) ([]ImpactedSubscription, error) {
	rows, err := execer.QueryContext(ctx, `
SELECT DISTINCT s.id, s.name, s.slug
FROM subscriptions s
JOIN members m ON m.subscription_id = s.id
JOIN instances i ON i.id = m.instance_id
WHERE i.source_id = ?
ORDER BY s.created_at ASC, s.rowid ASC`, sourceID)
	if err != nil {
		return nil, err
	}
	impacted := make([]ImpactedSubscription, 0)
	for rows.Next() {
		var sub ImpactedSubscription
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Slug); err != nil {
			_ = rows.Close()
			return nil, err
		}
		impacted = append(impacted, sub)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	for _, sub := range impacted {
		if bumpDraft {
			manual := 0
			if markManual {
				manual = 1
			}
			if _, err := execer.ExecContext(ctx, `UPDATE subscriptions SET draft_revision = draft_revision + 1, manual_draft = CASE WHEN ? = 1 THEN 1 ELSE manual_draft END, updated_at = ? WHERE id = ?`, manual, now, sub.ID); err != nil {
				return nil, err
			}
		} else {
			if _, err := execer.ExecContext(ctx, `UPDATE subscriptions SET last_upstream_check_at = ? WHERE id = ?`, now, sub.ID); err != nil {
				return nil, err
			}
		}
	}
	return impacted, nil
}

func sourceRetryDelay(attempt int, interval time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 3 {
		return interval
	}
	delay := 5 * time.Minute
	for i := 1; i < attempt; i++ {
		delay *= 2
	}
	if delay > interval {
		return interval
	}
	return delay
}
