package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/unattended"
	"modora.local/server/migrations"
)

func TestHTTPAPIHardeningRegressions(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hardening.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatal(err)
	}
	keyBytes := []byte("hardening-master-key-32-bytes-ok")
	box, _ := secret.New(keyBytes)
	keyFile := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyFile, keyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyOrInitKeyCanary(ctx, box, true); err != nil {
		t.Fatal(err)
	}
	relSvc := release.NewService(st.DB(), box, &apiFakeFetcher{body: []byte("ok")}, release.Options{
		PublicURL: "https://modora.example.com",
		Clock:     time.Now,
		Notifier:  m6HTTPFakeNotifier{},
	})
	authSvc := auth.NewService(st.DB(), nil)
	if err := authSvc.InitAdmin(ctx, "", "password123"); err != nil {
		t.Fatal(err)
	}
	unattRepo := unattended.NewRepository(st.DB())
	_, _ = unattRepo.EnsureMode(ctx, false, time.Now().UTC())
	unattSvc := unattended.NewService(unattRepo, unattended.Options{Interval: time.Hour})

	_, draftToken, err := authSvc.CreateAPIToken(ctx, "admin", "draft-tok", []string{"read", "write_draft"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	router := NewRouter(Options{
		Build:      config.BuildInfo{Version: "test"},
		Store:      st,
		KeyFile:    keyFile,
		Box:        box,
		Auth:       authSvc,
		Release:    relSvc,
		Unattended: unattSvc,
		MCP:        mcp.NewServer(relSvc, "test"),
	})

	subResp, err := relSvc.CreateSubscription(ctx, "admin", "Scope Sub", "scope-sub", "ios", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	subID := subResp.Subscription.ID

	doBearer := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+draftToken)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// write_draft token must be denied 403 on all privileged endpoints.
	denied := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/tokens", `{"name":"x","scopes":["read"]}`},
		{http.MethodPost, "/api/v1/tokens/tok_1/revoke", ``},
		{http.MethodPost, "/api/v1/subscriptions/" + subID + "/token/rotate", ``},
		{http.MethodPut, "/api/v1/unattended", `{"enabled":true}`},
		{http.MethodPost, "/api/v1/unattended/runs", ``},
		{http.MethodPut, "/api/v1/notifications", `{"enabled":true,"events":["publish"]}`},
		{http.MethodPost, "/api/v1/notifications/test", ``},
		{http.MethodPost, "/api/v1/subscriptions/" + subID + "/releases/rel_1/pin", ``},
		{http.MethodPatch, "/api/v1/subscriptions/" + subID, `{"autoPublishPolicy":"safe"}`},
	}
	for _, tc := range denied {
		rec := doBearer(tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with write_draft = %d, want 403 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// write_draft token IS allowed to call write_draft tool add_module via POST /api/v1/mcp.
	mcpRec := doBearer(http.MethodPost, "/api/v1/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_module","arguments":{"mode":"text","alias":"FromMCP","raw_content":"#!name=FromMCP\n[Rule]\nDOMAIN,mcp.example.com,DIRECT\n"}}}`)
	if mcpRec.Code != http.StatusOK || strings.Contains(mcpRec.Body.String(), "FORBIDDEN") || !strings.Contains(mcpRec.Body.String(), "FromMCP") {
		t.Fatalf("expected MCP add_module allowed for write_draft token, got %d body=%s", mcpRec.Code, mcpRec.Body.String())
	}

	// HEAD /readyz returns 200 when ready, 503 when unhealthy.
	headOK := httptest.NewRecorder()
	router.ServeHTTP(headOK, httptest.NewRequest(http.MethodHead, "/readyz", nil))
	if headOK.Code != http.StatusOK {
		t.Fatalf("HEAD /readyz ready = %d, want 200", headOK.Code)
	}
	unhealthyRouter := NewRouter(Options{Build: config.BuildInfo{Version: "test"}})
	headFail := httptest.NewRecorder()
	unhealthyRouter.ServeHTTP(headFail, httptest.NewRequest(http.MethodHead, "/readyz", nil))
	if headFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("HEAD /readyz unhealthy = %d, want 503", headFail.Code)
	}

	// RedactPath redacts duplicate slashes before /sub/.
	if got := RedactPath("//sub/sub_tok_abc/x.sgmodule"); strings.Contains(got, "sub_tok_abc") {
		t.Fatalf("RedactPath leaked token on //sub/: %q", got)
	}

	// X-Forwarded-Proto ignored from untrusted remote IP (192.0.2.1).
	sessToken, _, err := authSvc.Authenticate(ctx, "password123")
	if err != nil {
		t.Fatal(err)
	}
	reqUntrusted := httptest.NewRequest(http.MethodPatch, "/api/v1/subscriptions/"+subID, strings.NewReader(`{"name":"OK"}`))
	reqUntrusted.RemoteAddr = "192.0.2.1:12345"
	reqUntrusted.Host = "modora.example.com"
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	reqUntrusted.Header.Set("Origin", "http://modora.example.com")
	reqUntrusted.Header.Set("Content-Type", "application/json")
	reqUntrusted.Header.Set(csrfHeaderName, auth.CSRFTokenForSession(sessToken))
	reqUntrusted.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessToken})
	reqUntrusted.AddCookie(&http.Cookie{Name: csrfCookieName, Value: auth.CSRFTokenForSession(sessToken)})
	recUntrusted := httptest.NewRecorder()
	router.ServeHTTP(recUntrusted, reqUntrusted)
	if recUntrusted.Code != http.StatusOK {
		t.Fatalf("expected untrusted X-Forwarded-Proto ignored (Origin http matches non-TLS request), got %d body=%s", recUntrusted.Code, recUntrusted.Body.String())
	}

	// Trusted proxy (127.0.0.1) with X-Forwarded-Proto: https rejects http:// Origin.
	reqTrusted := httptest.NewRequest(http.MethodPatch, "/api/v1/subscriptions/"+subID, strings.NewReader(`{"name":"Bad"}`))
	reqTrusted.RemoteAddr = "127.0.0.1:12345"
	reqTrusted.Host = "modora.example.com"
	reqTrusted.Header.Set("X-Forwarded-Proto", "https")
	reqTrusted.Header.Set("Origin", "http://modora.example.com")
	reqTrusted.Header.Set("Content-Type", "application/json")
	reqTrusted.Header.Set(csrfHeaderName, auth.CSRFTokenForSession(sessToken))
	reqTrusted.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessToken})
	reqTrusted.AddCookie(&http.Cookie{Name: csrfCookieName, Value: auth.CSRFTokenForSession(sessToken)})
	recTrusted := httptest.NewRecorder()
	router.ServeHTTP(recTrusted, reqTrusted)
	if recTrusted.Code != http.StatusForbidden {
		t.Fatalf("expected trusted X-Forwarded-Proto: https to reject http:// Origin with 403, got %d body=%s", recTrusted.Code, recTrusted.Body.String())
	}

	_ = notify.EventPublish
}
