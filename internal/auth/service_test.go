package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

func newAuthTestService(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return NewService(st.DB(), nil)
}

func TestAdminAndSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := newAuthTestService(t)

	if _, _, err := svc.Authenticate(ctx, "password123"); !errors.Is(err, ErrAdminNotInitialized) {
		t.Fatalf("Authenticate before init error = %v", err)
	}
	if err := svc.InitAdmin(ctx, "", "password123"); err != nil {
		t.Fatalf("InitAdmin: %v", err)
	}
	if err := svc.InitAdmin(ctx, "", "password123"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("second InitAdmin error = %v, want ErrAdminExists", err)
	}
	if _, _, err := svc.Authenticate(ctx, "wrong-pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v", err)
	}
	token, expires, err := svc.Authenticate(ctx, "password123")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if token == "" || !expires.After(time.Now()) {
		t.Fatalf("session token/expires = %q %v", token, expires)
	}
	ok, err := svc.ValidateSession(ctx, token)
	if err != nil || !ok {
		t.Fatalf("ValidateSession = %v, err=%v", ok, err)
	}
	if ok, _ := svc.ValidateSession(ctx, "bogus"); ok {
		t.Fatal("bogus session validated")
	}
	if err := svc.RevokeSession(ctx, token); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if ok, _ := svc.ValidateSession(ctx, token); ok {
		t.Fatal("revoked session validated")
	}
}

func TestAPITokenLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := newAuthTestService(t)

	if _, _, err := svc.CreateAPIToken(ctx, "admin", "", []string{"read"}, nil); !errors.Is(err, ErrInvalidTokenName) {
		t.Fatalf("empty name error = %v", err)
	}
	if _, _, err := svc.CreateAPIToken(ctx, "admin", "agent", []string{"bogus"}, nil); !errors.Is(err, ErrInvalidTokenScopes) {
		t.Fatalf("bad scope error = %v", err)
	}
	days := 30
	rec, secret, err := svc.CreateAPIToken(ctx, "admin", "agent", []string{"read", "write_draft", "read"}, &days)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	if rec.Name != "agent" || len(rec.Scopes) != 2 || rec.ExpiresAt == nil || rec.RevokedAt != nil {
		t.Fatalf("token record = %+v", rec)
	}
	if secret == "" || rec.Mask[len(rec.Mask)-4:] != secret[len(secret)-4:] {
		t.Fatalf("secret/mask = %q %q", secret, rec.Mask)
	}
	info, ok, err := svc.VerifyAPIToken(ctx, secret)
	if err != nil || !ok || info.ID != rec.ID || len(info.Scopes) != 2 {
		t.Fatalf("VerifyAPIToken = %+v %v %v", info, ok, err)
	}
	if _, ok, _ := svc.VerifyAPIToken(ctx, "mod_tok_invalid"); ok {
		t.Fatal("invalid token verified")
	}
	listed, err := svc.ListAPITokens(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != rec.ID {
		t.Fatalf("ListAPITokens = %+v, err=%v", listed, err)
	}
	revoked, err := svc.RevokeAPIToken(ctx, "admin", rec.ID)
	if err != nil || revoked.RevokedAt == nil {
		t.Fatalf("RevokeAPIToken = %+v, err=%v", revoked, err)
	}
	if _, ok, _ := svc.VerifyAPIToken(ctx, secret); ok {
		t.Fatal("revoked token verified")
	}
	if _, err := svc.RevokeAPIToken(ctx, "admin", "missing"); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("missing token error = %v", err)
	}
	if rec, err := svc.RevokeAPIToken(ctx, "admin", rec.ID); err != nil || rec.RevokedAt == nil {
		t.Fatalf("idempotent revoke = %+v, err=%v", rec, err)
	}
}

func TestSubscriptionTokenHelper(t *testing.T) {
	raw, hash, mask, err := NewSubscriptionToken()
	if err != nil {
		t.Fatalf("NewSubscriptionToken: %v", err)
	}
	if len(raw) < 20 || hash != HashToken(raw) || mask[len(mask)-4:] != raw[len(raw)-4:] {
		t.Fatalf("token parts mismatch: raw=%q hash=%q mask=%q", raw, hash, mask)
	}
}

func TestCSRFAndLoginRateLimiter(t *testing.T) {
	tok := CSRFTokenForSession("sess_abc")
	if tok == "" || !ValidateCSRFToken("sess_abc", tok) {
		t.Fatalf("expected valid CSRF token for session")
	}
	if ValidateCSRFToken("sess_abc", "wrong") || ValidateCSRFToken("sess_other", tok) || ValidateCSRFToken("", tok) {
		t.Fatal("invalid CSRF token unexpectedly accepted")
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	limiter := NewLoginRateLimiter(2, 3, time.Minute, func() time.Time { return now })
	if ok, _ := limiter.Allow("1.2.3.4"); !ok {
		t.Fatal("expected initial login allowed")
	}
	limiter.RecordFailure("1.2.3.4")
	limiter.RecordFailure("1.2.3.4")
	if ok, wait := limiter.Allow("1.2.3.4"); ok || wait <= 0 {
		t.Fatalf("expected rate limit after 2 failures: ok=%v wait=%v", ok, wait)
	}
	// Reset clears per-IP history.
	limiter.Reset("1.2.3.4")
	if ok, _ := limiter.Allow("1.2.3.4"); !ok {
		t.Fatal("expected allowed after Reset")
	}
	// Window expiry clears global history too.
	limiter.RecordFailure("5.6.7.8")
	if ok, _ := limiter.Allow("9.9.9.9"); ok {
		t.Fatal("expected global cap after 3 failures")
	}
	now = now.Add(61 * time.Second)
	if ok, _ := limiter.Allow("9.9.9.9"); !ok {
		t.Fatal("expected allowed after window elapsed")
	}
}

func TestAuthBoundsAndAuditDebounce(t *testing.T) {
	ctx := context.Background()
	svc := newAuthTestService(t)

	if err := svc.InitAdmin(ctx, "", strings.Repeat("a", 73)); err == nil {
		t.Fatal("expected InitAdmin to reject >72-byte password")
	}
	for _, badDays := range []int{0, -1, 3651} {
		days := badDays
		if _, _, err := svc.CreateAPIToken(ctx, "admin", "bad-exp", []string{"read"}, &days); !errors.Is(err, ErrInvalidTokenExpiry) {
			t.Fatalf("CreateAPIToken(expiresInDays=%d) err = %v, want ErrInvalidTokenExpiry", badDays, err)
		}
	}

	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	limiter := NewLoginRateLimiter(1, 10, time.Minute, func() time.Time { return now })
	limiter.RecordFailure("2.2.2.2")
	if !limiter.ShouldAuditBlock("2.2.2.2") {
		t.Fatal("expected first ShouldAuditBlock to return true")
	}
	if limiter.ShouldAuditBlock("2.2.2.2") {
		t.Fatal("expected duplicate ShouldAuditBlock within window to return false")
	}
	now = now.Add(61 * time.Second)
	if !limiter.ShouldAuditBlock("2.2.2.2") {
		t.Fatal("expected ShouldAuditBlock to return true after window elapsed")
	}
}
