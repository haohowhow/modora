package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"modora.local/server/internal/auditctx"
)

const (
	adminUsername      = "admin"
	sessionTTL         = 30 * 24 * time.Hour
	apiTokenPrefix     = "mod_tok_"
	subscriptionPrefix = "sub_tok_"
)

var (
	ErrAdminExists         = errors.New("administrator already initialized")
	ErrAdminNotInitialized = errors.New("administrator not initialized")
	ErrInvalidCredentials  = errors.New("invalid credentials")
	ErrTokenNotFound       = errors.New("api token not found")
	ErrInvalidTokenName    = errors.New("token name is required")
	ErrInvalidTokenScopes  = errors.New("at least one valid scope is required")
	ErrInvalidTokenExpiry  = errors.New("expiresInDays must be between 1 and 3650")
)

// TokenRecord is the public representation of an API token (never the secret).
type TokenRecord struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Mask       string   `json:"mask"`
	Scopes     []string `json:"scopes"`
	ExpiresAt  *string  `json:"expiresAt"`
	RevokedAt  *string  `json:"revokedAt"`
	LastUsedAt *string  `json:"lastUsedAt"`
	CreatedAt  string   `json:"createdAt"`
}

// TokenInfo is returned when validating a bearer API token.
type TokenInfo struct {
	ID     string
	Name   string
	Scopes []string
}

// Service manages administrator credentials, sessions, and API tokens.
type Service struct {
	db    *sql.DB
	clock func() time.Time
}

// NewService creates an auth service over the SQLite database.
func NewService(db *sql.DB, clock func() time.Time) *Service {
	if clock == nil {
		clock = time.Now
	}
	return &Service{db: db, clock: clock}
}

func (s *Service) now() time.Time { return s.clock().UTC() }

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseDBTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func nullableTime(raw sql.NullString) (*string, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	t, err := parseDBTime(raw.String)
	if err != nil {
		return nil, err
	}
	formatted := formatTime(t)
	return &formatted, nil
}

// HashToken returns the stored SHA-256 hex digest for a raw token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CSRFTokenForSession derives a deterministic CSRF token bound to a session token.
func CSRFTokenForSession(rawSession string) string {
	if strings.TrimSpace(rawSession) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("modora-csrf-v1:" + rawSession))
	return hex.EncodeToString(sum[:])
}

// ValidateCSRFToken verifies candidate against the session's derived CSRF token in constant time.
func ValidateCSRFToken(rawSession, candidate string) bool {
	expected := CSRFTokenForSession(rawSession)
	if expected == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(candidate)) == 1
}

// RecordAudit writes an audit event using the auth service's DB handle.
func (s *Service) RecordAudit(ctx context.Context, actor, action, targetType, targetID, targetLabel, outcome, detail string) error {
	return s.recordAudit(ctx, actor, action, targetType, targetID, targetLabel, outcome, detail)
}

func randomToken(prefix string, bytesLen int) (string, error) {
	var b [32]byte
	if bytesLen > len(b) {
		bytesLen = len(b)
	}
	if _, err := rand.Read(b[:bytesLen]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:bytesLen]), nil
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// AdminExists reports whether an administrator account has been initialized.
func (s *Service) AdminExists(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM admin_users`).Scan(&count); err != nil {
		return false, fmt.Errorf("check admin: %w", err)
	}
	return count > 0, nil
}

// InitAdmin creates the single administrator account.
func (s *Service) InitAdmin(ctx context.Context, username, password string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		username = adminUsername
	}
	if len(password) < 8 {
		return errors.New("admin password must be at least 8 characters")
	}
	if len([]byte(password)) > 72 {
		return errors.New("admin password must be at most 72 bytes")
	}
	exists, err := s.AdminExists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return ErrAdminExists
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	id, err := newID("usr_")
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO admin_users (id, username, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		id, username, string(hash), formatTime(s.now()))
	if err != nil {
		return fmt.Errorf("create admin: %w", err)
	}
	return nil
}

// Authenticate checks the administrator password and creates a session.
func (s *Service) Authenticate(ctx context.Context, password string) (string, time.Time, error) {
	var userID, passwordHash string
	err := s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM admin_users WHERE username = ?`, adminUsername).Scan(&userID, &passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrAdminNotInitialized
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("load admin: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)); err != nil {
		return "", time.Time{}, ErrInvalidCredentials
	}
	rawToken, err := randomToken("sess_", 32)
	if err != nil {
		return "", time.Time{}, err
	}
	id, err := newID("ses_")
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	expires := now.Add(sessionTTL)
	_, err = s.db.ExecContext(ctx, `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, userID, HashToken(rawToken), formatTime(expires), formatTime(now))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("create session: %w", err)
	}
	_ = s.recordAudit(ctx, "admin", "session.login", "session", id, "管理员会话", "success", "登录管理控制台")
	return rawToken, expires, nil
}

// ValidateSession reports whether a raw session token is active.
func (s *Service) ValidateSession(ctx context.Context, rawToken string) (bool, error) {
	if strings.TrimSpace(rawToken) == "" {
		return false, nil
	}
	var expiresRaw string
	var revoked sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT expires_at, revoked_at FROM admin_sessions WHERE token_hash = ?`, HashToken(rawToken)).Scan(&expiresRaw, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load session: %w", err)
	}
	if revoked.Valid {
		return false, nil
	}
	expires, err := parseDBTime(expiresRaw)
	if err != nil {
		return false, err
	}
	return expires.After(s.now()), nil
}

// RevokeSession marks a session token revoked.
func (s *Service) RevokeSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE admin_sessions SET revoked_at = ? WHERE token_hash = ? AND revoked_at IS NULL`,
		formatTime(s.now()), HashToken(rawToken))
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected > 0 {
		_ = s.recordAudit(ctx, "admin", "session.logout", "session", "current", "管理员会话", "success", "退出管理会话")
	}
	return nil
}

// ValidScope reports whether a scope string is recognized.
func ValidScope(scope string) bool {
	switch Scope(scope) {
	case ScopeRead, ScopeWriteDraft, ScopePublish, ScopeRollback:
		return true
	default:
		return false
	}
}

// CreateAPIToken creates a scoped automation token and returns its one-time secret.
func (s *Service) CreateAPIToken(ctx context.Context, actor, name string, scopes []string, expiresInDays *int) (TokenRecord, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return TokenRecord{}, "", ErrInvalidTokenName
	}
	deduped := make([]string, 0, len(scopes))
	seen := make(map[string]bool)
	for _, raw := range scopes {
		scope := strings.TrimSpace(raw)
		if !ValidScope(scope) {
			return TokenRecord{}, "", ErrInvalidTokenScopes
		}
		if !seen[scope] {
			seen[scope] = true
			deduped = append(deduped, scope)
		}
	}
	if len(deduped) == 0 {
		return TokenRecord{}, "", ErrInvalidTokenScopes
	}
	secret, err := randomToken(apiTokenPrefix, 24)
	if err != nil {
		return TokenRecord{}, "", err
	}
	id, err := newID("tok_")
	if err != nil {
		return TokenRecord{}, "", err
	}
	now := s.now()
	var expiresArg any
	if expiresInDays != nil {
		if *expiresInDays <= 0 || *expiresInDays > 3650 {
			return TokenRecord{}, "", ErrInvalidTokenExpiry
		}
		expiresArg = formatTime(now.Add(time.Duration(*expiresInDays) * 24 * time.Hour))
	}
	scopesJSON, _ := json.Marshal(deduped)
	mask := apiTokenPrefix + "••••" + secret[len(secret)-4:]
	_, err = s.db.ExecContext(ctx, `
INSERT INTO tokens (id, kind, subscription_id, name, token_hash, mask, scopes_json, expires_at, created_at)
VALUES (?, 'api', NULL, ?, ?, ?, ?, ?, ?)`,
		id, name, HashToken(secret), mask, string(scopesJSON), expiresArg, formatTime(now))
	if err != nil {
		return TokenRecord{}, "", fmt.Errorf("create api token: %w", err)
	}
	_ = s.recordAudit(ctx, actor, "token.create", "token", id, name, "success", "创建 API 令牌（作用域："+strings.Join(deduped, ", ")+"）")
	rec, err := s.getAPIToken(ctx, id)
	if err != nil {
		return TokenRecord{}, "", err
	}
	return rec, secret, nil
}

// ListAPITokens returns API tokens ordered newest first.
func (s *Service) ListAPITokens(ctx context.Context) ([]TokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, mask, scopes_json, expires_at, revoked_at, last_used_at, created_at
FROM tokens WHERE kind = 'api' ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]TokenRecord, 0)
	for rows.Next() {
		rec, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

func (s *Service) getAPIToken(ctx context.Context, id string) (TokenRecord, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, name, mask, scopes_json, expires_at, revoked_at, last_used_at, created_at
FROM tokens WHERE id = ? AND kind = 'api'`, id)
	rec, err := scanAPIToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenRecord{}, ErrTokenNotFound
	}
	if err != nil {
		return TokenRecord{}, err
	}
	return rec, nil
}

type tokenScanner interface {
	Scan(dest ...any) error
}

func scanAPIToken(scanner tokenScanner) (TokenRecord, error) {
	var rec TokenRecord
	var scopesJSON, createdAt string
	var expiresAt, revokedAt, lastUsedAt sql.NullString
	if err := scanner.Scan(&rec.ID, &rec.Name, &rec.Mask, &scopesJSON, &expiresAt, &revokedAt, &lastUsedAt, &createdAt); err != nil {
		return TokenRecord{}, err
	}
	rec.Scopes = []string{}
	_ = json.Unmarshal([]byte(scopesJSON), &rec.Scopes)
	var err error
	if rec.ExpiresAt, err = nullableTime(expiresAt); err != nil {
		return TokenRecord{}, err
	}
	if rec.RevokedAt, err = nullableTime(revokedAt); err != nil {
		return TokenRecord{}, err
	}
	if rec.LastUsedAt, err = nullableTime(lastUsedAt); err != nil {
		return TokenRecord{}, err
	}
	rec.CreatedAt = createdAt
	return rec, nil
}

// RevokeAPIToken revokes an API token by ID.
func (s *Service) RevokeAPIToken(ctx context.Context, actor, id string) (TokenRecord, error) {
	rec, err := s.getAPIToken(ctx, id)
	if err != nil {
		return TokenRecord{}, err
	}
	if rec.RevokedAt == nil {
		now := formatTime(s.now())
		if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id); err != nil {
			return TokenRecord{}, err
		}
		rec.RevokedAt = &now
		_ = s.recordAudit(ctx, actor, "token.revoke", "token", id, rec.Name, "success", "吊销 API 令牌「"+rec.Name+"」")
	}
	return rec, nil
}

// VerifyAPIToken validates a raw bearer token and updates its last-used time.
func (s *Service) VerifyAPIToken(ctx context.Context, rawToken string) (TokenInfo, bool, error) {
	if strings.TrimSpace(rawToken) == "" {
		return TokenInfo{}, false, nil
	}
	var info TokenInfo
	var scopesJSON string
	var expiresAt, revokedAt, lastUsedAt sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, scopes_json, expires_at, revoked_at, last_used_at
FROM tokens WHERE token_hash = ? AND kind = 'api'`, HashToken(rawToken)).Scan(&info.ID, &info.Name, &scopesJSON, &expiresAt, &revokedAt, &lastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenInfo{}, false, nil
	}
	if err != nil {
		return TokenInfo{}, false, fmt.Errorf("verify api token: %w", err)
	}
	if revokedAt.Valid {
		return TokenInfo{}, false, nil
	}
	now := s.now()
	if expiresAt.Valid {
		exp, err := parseDBTime(expiresAt.String)
		if err != nil || !exp.After(now) {
			return TokenInfo{}, false, nil
		}
	}
	info.Scopes = []string{}
	_ = json.Unmarshal([]byte(scopesJSON), &info.Scopes)
	shouldTouch := !lastUsedAt.Valid || lastUsedAt.String == ""
	if !shouldTouch {
		if prev, err := parseDBTime(lastUsedAt.String); err != nil || now.Sub(prev) >= time.Minute {
			shouldTouch = true
		}
	}
	if shouldTouch {
		_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, formatTime(now), info.ID)
	}
	return info, true, nil
}

func (s *Service) recordAudit(ctx context.Context, actor, action, targetType, targetID, targetLabel, outcome, detail string) error {
	id, err := newID("aud_")
	if err != nil {
		return err
	}
	detailJSON, _ := json.Marshal(map[string]string{"detail": detail})
	_, err = s.db.ExecContext(ctx, `
INSERT INTO audit_events (id, actor, action, target_type, target_id, target_label, outcome, request_id, detail_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, actor, action, targetType, targetID, targetLabel, outcome, auditctx.RequestID(ctx), string(detailJSON), formatTime(s.now()))
	return err
}

// NewSubscriptionToken creates a raw subscription download token and returns
// raw, hash, and mask values for persistence by the release service.
func NewSubscriptionToken() (raw string, hash string, mask string, err error) {
	raw, err = randomToken(subscriptionPrefix, 24)
	if err != nil {
		return "", "", "", err
	}
	return raw, HashToken(raw), subscriptionPrefix + "••••" + raw[len(raw)-4:], nil
}

// NewID returns a prefixed random identifier.
func NewID(prefix string) (string, error) {
	return newID(prefix)
}
