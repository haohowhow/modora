package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

type apiFakeFetcher struct {
	body []byte
}

func (f *apiFakeFetcher) Fetch(_ context.Context, _ fetch.Request) (fetch.Response, error) {
	return fetch.Response{Body: f.body, StatusCode: 200}, nil
}

type apiTestClient struct {
	t         *testing.T
	router    http.Handler
	cookie    string
	csrfToken string
}

func (c *apiTestClient) do(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	c.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: c.cookie})
	}
	if c.csrfToken != "" && isUnsafeMethod(method) {
		req.Header.Set(csrfHeaderName, c.csrfToken)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	c.router.ServeHTTP(rec, req)
	return rec
}

func (c *apiTestClient) doJSON(method, path string, body any, headers map[string]string, wantStatus int, dst any) {
	c.t.Helper()
	rec := c.do(method, path, body, headers)
	if rec.Code != wantStatus {
		c.t.Fatalf("%s %s status = %d, want %d, body=%s", method, path, rec.Code, wantStatus, rec.Body.String())
	}
	if dst != nil && len(rec.Body.Bytes()) > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
			c.t.Fatalf("%s %s decode response: %v (body=%s)", method, path, err, rec.Body.String())
		}
	}
}

func setupAPITest(t *testing.T) (*apiTestClient, *release.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	box, _ := secret.New([]byte("test key material"))
	fetcher := &apiFakeFetcher{}
	fixed := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	releaseSvc := release.NewService(st.DB(), box, fetcher, release.Options{
		PublicURL: "https://modora.example.com",
		Clock:     time.Now,
	})
	_ = fixed
	authSvc := auth.NewService(st.DB(), nil)
	if err := authSvc.InitAdmin(context.Background(), "", "password123"); err != nil {
		t.Fatalf("InitAdmin: %v", err)
	}
	router := NewRouter(Options{
		Build:   config.BuildInfo{Version: "test"},
		Store:   st,
		Auth:    authSvc,
		Release: releaseSvc,
	})
	return &apiTestClient{t: t, router: router}, releaseSvc
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "inputs", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func TestFullManagementAPIWorkflow(t *testing.T) {
	client, _ := setupAPITest(t)

	// Unauthenticated management requests are rejected.
	rec := client.do(http.MethodGet, "/api/v1/modules", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated modules = %d, want 401", rec.Code)
	}

	// Login failures and success.
	client.doJSON(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "wrong"}, nil, http.StatusUnauthorized, nil)
	rec = client.do(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "password123"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d, body=%s", rec.Code, rec.Body.String())
	}
	var cookieValue string
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			cookieValue = ck.Value
		}
	}
	if cookieValue == "" {
		t.Fatal("login did not set session cookie")
	}
	var loginPayload struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrfToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginPayload); err != nil || loginPayload.CSRFToken == "" {
		t.Fatalf("login missing csrfToken: %s err=%v", rec.Body.String(), err)
	}
	client.cookie = cookieValue
	client.csrfToken = loginPayload.CSRFToken
	var sessionResp struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrfToken"`
	}
	client.doJSON(http.MethodGet, "/api/v1/sessions/current", nil, nil, http.StatusOK, &sessionResp)
	if !sessionResp.Authenticated || sessionResp.CSRFToken != loginPayload.CSRFToken {
		t.Fatalf("session current = %+v", sessionResp)
	}

	// Import modules A and B.
	var modA, modB map[string]any
	client.doJSON(http.MethodPost, "/api/v1/modules", map[string]string{
		"kind": "text", "sourceLabel": "a.sgmodule", "rawContent": readFixture(t, "a.sgmodule"),
	}, nil, http.StatusCreated, &modA)
	client.doJSON(http.MethodPost, "/api/v1/modules", map[string]string{
		"kind": "file", "sourceLabel": "b.sgmodule", "rawContent": readFixture(t, "b.sgmodule"),
	}, nil, http.StatusCreated, &modB)
	idA := modA["id"].(string)
	idB := modB["id"].(string)
	if modA["upstreamName"] != "A" || modB["kind"] != "file" {
		t.Fatalf("imported modules = %+v %+v", modA, modB)
	}

	// Patch A's policy argument.
	var patchResp struct {
		Module                map[string]any `json:"module"`
		ImpactedSubscriptions []any          `json:"impactedSubscriptions"`
	}
	client.doJSON(http.MethodPatch, "/api/v1/modules/"+idA+"/arguments", map[string]any{
		"set": map[string]string{"policy": "REJECT"}, "unset": []string{},
	}, nil, http.StatusOK, &patchResp)
	if patchResp.Module["customValues"].(map[string]any)["policy"] != "REJECT" {
		t.Fatalf("patched module = %+v", patchResp.Module)
	}
	var args []map[string]any
	client.doJSON(http.MethodGet, "/api/v1/modules/"+idA+"/arguments", nil, nil, http.StatusOK, &args)
	if len(args) != 1 || args[0]["source"] != "instance" || args[0]["effectiveValue"] != "REJECT" {
		t.Fatalf("arguments = %+v", args)
	}

	// Create subscription.
	var createSub struct {
		Subscription       map[string]any `json:"subscription"`
		OneTimeDownloadURL string         `json:"oneTimeDownloadUrl"`
	}
	client.doJSON(http.MethodPost, "/api/v1/subscriptions", map[string]string{
		"name": "Modora Daily", "slug": "daily", "platform": "ios", "coreVersion": "5.24", "autoPublishPolicy": "manual",
	}, nil, http.StatusCreated, &createSub)
	subID := createSub.Subscription["id"].(string)
	if createSub.OneTimeDownloadURL == "" || !strings.Contains(createSub.OneTimeDownloadURL, "/sub/") {
		t.Fatalf("download url = %q", createSub.OneTimeDownloadURL)
	}
	draftRev := int(createSub.Subscription["draftRevision"].(float64))

	// Set members with If-Match revision.
	var subAfterMembers map[string]any
	client.doJSON(http.MethodPut, "/api/v1/subscriptions/"+subID+"/members", map[string]any{
		"members": []map[string]any{
			{"instanceId": idA, "position": 0, "enabled": true, "overrides": map[string]string{}},
			{"instanceId": idB, "position": 1, "enabled": true, "overrides": map[string]string{}},
		},
	}, map[string]string{"If-Match": itoaTest(draftRev)}, http.StatusOK, &subAfterMembers)
	if len(subAfterMembers["members"].([]any)) != 2 {
		t.Fatalf("members response = %+v", subAfterMembers)
	}

	// Preview must match the golden fixture.
	var preview release.SubscriptionPreview
	client.doJSON(http.MethodPost, "/api/v1/subscriptions/"+subID+"/previews", nil, nil, http.StatusCreated, &preview)
	golden, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "daily.sgmodule"))
	if err != nil {
		t.Fatal(err)
	}
	if preview.Blocked || preview.Artifact != string(golden) {
		t.Fatalf("preview artifact mismatch (blocked=%v):\n%s", preview.Blocked, preview.Artifact)
	}

	// Publish preview.
	var publishResp release.PublishResponse
	client.doJSON(http.MethodPost, "/api/v1/subscriptions/"+subID+"/releases", map[string]any{
		"previewId": preview.ID, "expectedInputDigest": preview.InputDigest, "expectedArtifactDigest": preview.ArtifactDigest,
		"confirmedRiskIds": []string{}, "idempotencyKey": "api-idem-1",
	}, map[string]string{"Idempotency-Key": "api-idem-1"}, http.StatusCreated, &publishResp)
	if publishResp.Release == nil || publishResp.Release.Seq != 1 || publishResp.Subscription.HasPendingDraft {
		t.Fatalf("publish response = %+v", publishResp)
	}

	// Download from the subscription URL without management auth.
	u, _ := url.Parse(createSub.OneTimeDownloadURL)
	rec = client.do(http.MethodGet, u.RequestURI(), nil, map[string]string{"Cookie": ""})
	// client.do always injects cookie; create request directly for public download without cookie.
	req := httptest.NewRequest(http.MethodGet, u.RequestURI(), nil)
	dlRec := httptest.NewRecorder()
	client.router.ServeHTTP(dlRec, req)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != string(golden) {
		t.Fatalf("download = %d body=%s", dlRec.Code, dlRec.Body.String())
	}
	etag := dlRec.Header().Get("ETag")
	if etag == "" || !strings.Contains(dlRec.Header().Get("Cache-Control"), "private") {
		t.Fatalf("download headers = %+v", dlRec.Header())
	}
	req2 := httptest.NewRequest(http.MethodGet, u.RequestURI(), nil)
	req2.Header.Set("If-None-Match", etag)
	notMod := httptest.NewRecorder()
	client.router.ServeHTTP(notMod, req2)
	if notMod.Code != http.StatusNotModified {
		t.Fatalf("conditional download = %d, want 304", notMod.Code)
	}

	// Releases listing, pin, and rollback.
	var releases []release.ReleaseRecord
	client.doJSON(http.MethodGet, "/api/v1/subscriptions/"+subID+"/releases", nil, nil, http.StatusOK, &releases)
	if len(releases) != 1 || releases[0].Seq != 1 {
		t.Fatalf("releases = %+v", releases)
	}
	var pinned release.ReleaseRecord
	client.doJSON(http.MethodPost, "/api/v1/subscriptions/"+subID+"/releases/"+releases[0].ID+"/pin", nil, nil, http.StatusOK, &pinned)
	if !pinned.Pinned {
		t.Fatalf("pin response = %+v", pinned)
	}
	var rollback release.RollbackResponse
	client.doJSON(http.MethodPost, "/api/v1/subscriptions/"+subID+"/rollback", map[string]string{"release_id": releases[0].ID}, nil, http.StatusOK, &rollback)
	if rollback.Release.Seq != 2 || rollback.Subscription.AutoPublishPolicy != "paused" {
		t.Fatalf("rollback response = %+v", rollback)
	}

	// Policies and audit events.
	var policies []string
	client.doJSON(http.MethodPut, "/api/v1/policies", map[string]any{"policies": []string{"DIRECT", "REJECT", " DIRECT "}}, nil, http.StatusOK, &policies)
	if len(policies) != 2 {
		t.Fatalf("policies = %+v", policies)
	}
	client.doJSON(http.MethodGet, "/api/v1/policies", nil, nil, http.StatusOK, &policies)
	var audits []release.AuditEventRecord
	client.doJSON(http.MethodGet, "/api/v1/audit-events", nil, nil, http.StatusOK, &audits)
	if len(audits) == 0 {
		t.Fatal("expected audit events")
	}

	// API tokens and scope enforcement.
	var tokenResp struct {
		Token         auth.TokenRecord `json:"token"`
		OneTimeSecret string           `json:"oneTimeSecret"`
	}
	client.doJSON(http.MethodPost, "/api/v1/tokens", map[string]any{"name": "read-only", "scopes": []string{"read"}, "expiresInDays": 30}, nil, http.StatusCreated, &tokenResp)
	if tokenResp.OneTimeSecret == "" || tokenResp.Token.Name != "read-only" {
		t.Fatalf("token response = %+v", tokenResp)
	}
	unauthClient := &apiTestClient{t: t, router: client.router}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/modules", nil)
	req.Header.Set("Authorization", "Bearer "+tokenResp.OneTimeSecret)
	rec = httptest.NewRecorder()
	client.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read token modules = %d, body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/modules", strings.NewReader(`{"kind":"text","rawContent":"#!name=X\n[Rule]\nDOMAIN,x.example.com,DIRECT\n"}`))
	req.Header.Set("Authorization", "Bearer "+tokenResp.OneTimeSecret)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	client.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read token write = %d, want 403", rec.Code)
	}
	_ = unauthClient

	// Cross-origin unsafe cookie request is rejected.
	rec = client.do(http.MethodPatch, "/api/v1/modules/"+idA, map[string]any{"enabled": false}, map[string]string{"Origin": "https://evil.example.com"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin patch = %d, want 403", rec.Code)
	}
	rec = client.do(http.MethodPatch, "/api/v1/modules/"+idA, map[string]any{"enabled": false}, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site patch = %d, want 403", rec.Code)
	}
	// Missing or invalid CSRF token is rejected.
	rec = client.do(http.MethodPatch, "/api/v1/modules/"+idA, map[string]any{"enabled": false}, map[string]string{csrfHeaderName: ""})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CSRF_TOKEN_INVALID") {
		t.Fatalf("missing CSRF patch = %d body=%s, want 403 CSRF_TOKEN_INVALID", rec.Code, rec.Body.String())
	}
	rec = client.do(http.MethodPatch, "/api/v1/modules/"+idA, map[string]any{"enabled": false}, map[string]string{csrfHeaderName: "bad-token"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CSRF_TOKEN_INVALID") {
		t.Fatalf("bad CSRF patch = %d body=%s, want 403 CSRF_TOKEN_INVALID", rec.Code, rec.Body.String())
	}

	// Logout revokes the session cookie.
	rec = client.do(http.MethodDelete, "/api/v1/sessions/current", nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d", rec.Code)
	}
	rec = client.do(http.MethodGet, "/api/v1/modules", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("modules after logout = %d, want 401", rec.Code)
	}
}

func TestSecurityRateLimitRedactionMaskingPaginationAndReadyz(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "sec.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("correct-key-material-32-bytes-ok"))
	if err := st.VerifyOrInitKeyCanary(context.Background(), box, true); err != nil {
		t.Fatal(err)
	}
	authSvc := auth.NewService(st.DB(), nil)
	if err := authSvc.InitAdmin(context.Background(), "", "password123"); err != nil {
		t.Fatal(err)
	}
	releaseSvc := release.NewService(st.DB(), box, &apiFakeFetcher{}, release.Options{
		PublicURL: "https://modora.example.com",
		Clock:     time.Now,
	})
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	limiter := auth.NewLoginRateLimiter(2, 10, 5*time.Minute, time.Now)
	router := NewRouter(Options{
		Build:        config.BuildInfo{Version: "test"},
		Store:        st,
		Box:          box,
		Logger:       logger,
		LoginLimiter: limiter,
		Auth:         authSvc,
		Release:      releaseSvc,
	})
	// Add a panic route to confirm safeRecoveryMiddleware redacts tokens.
	router.GET("/sub/:token/panic", func(c *gin.Context) {
		panic("boom on " + c.Param("token"))
	})

	client := &apiTestClient{t: t, router: router}

	// Rate limiting after 2 failed attempts.
	client.doJSON(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "wrong"}, nil, http.StatusUnauthorized, nil)
	client.doJSON(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "wrong"}, nil, http.StatusUnauthorized, nil)
	rlRec := client.do(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "password123"}, nil)
	if rlRec.Code != http.StatusTooManyRequests || rlRec.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit resp = %d retry-after=%q body=%s", rlRec.Code, rlRec.Header().Get("Retry-After"), rlRec.Body.String())
	}
	limiter.Reset("192.0.2.1")

	// Login with custom X-Request-ID and confirm requestId flows to audit_events.
	loginRec := client.do(http.MethodPost, "/api/v1/sessions", map[string]string{"password": "password123"}, map[string]string{"X-Request-ID": "req-audit-123"})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login after reset = %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == sessionCookieName {
			client.cookie = ck.Value
		}
	}
	var loginPayload struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginPayload)
	client.csrfToken = loginPayload.CSRFToken

	var audits []release.AuditEventRecord
	audRec := client.do(http.MethodGet, "/api/v1/audit-events?limit=10", nil, nil)
	if audRec.Code != http.StatusOK || audRec.Header().Get("X-Total-Count") == "" {
		t.Fatalf("audit list = %d total=%q", audRec.Code, audRec.Header().Get("X-Total-Count"))
	}
	_ = json.Unmarshal(audRec.Body.Bytes(), &audits)
	foundReqID := false
	for _, a := range audits {
		if a.RequestID == "req-audit-123" && a.Action == "session.login" {
			foundReqID = true
		}
	}
	if !foundReqID {
		t.Fatalf("audit events missing requestId req-audit-123: %+v", audits)
	}

	// Sensitive argument masking on GET /api/v1/modules/:id/arguments.
	var mod map[string]any
	client.doJSON(http.MethodPost, "/api/v1/modules", map[string]string{
		"kind": "text", "alias": "SecretMod",
		"rawContent": "#!name=SecretMod\n#!arguments=api_token:init\n[Rule]\nDOMAIN,{{{api_token}}}.example.com,DIRECT\n",
	}, nil, http.StatusCreated, &mod)
	modID := mod["id"].(string)
	client.doJSON(http.MethodPatch, "/api/v1/modules/"+modID+"/arguments", map[string]any{
		"set": map[string]string{"api_token": "super-secret-value"}, "unset": []string{},
	}, nil, http.StatusOK, nil)
	var argViews []release.ArgumentView
	client.doJSON(http.MethodGet, "/api/v1/modules/"+modID+"/arguments", nil, nil, http.StatusOK, &argViews)
	if len(argViews) != 1 || !argViews[0].IsSensitive || argViews[0].CustomValue == nil || *argViews[0].CustomValue != "••••••••" {
		t.Fatalf("expected masked sensitive argument view, got %+v", argViews)
	}

	// Pagination & filtering + X-Total-Count.
	client.doJSON(http.MethodPost, "/api/v1/modules", map[string]string{
		"kind": "file", "alias": "FileMod", "rawContent": "#!name=FileMod\n[Rule]\nDOMAIN,b.example.com,DIRECT\n",
	}, nil, http.StatusCreated, nil)
	modRec := client.do(http.MethodGet, "/api/v1/modules?kind=file&limit=1&offset=0", nil, nil)
	if modRec.Code != http.StatusOK || modRec.Header().Get("X-Total-Count") != "1" {
		t.Fatalf("filtered modules = %d total=%q body=%s", modRec.Code, modRec.Header().Get("X-Total-Count"), modRec.Body.String())
	}
	badRec := client.do(http.MethodGet, "/api/v1/modules?enabled=notabool", nil, nil)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid bool query = %d, want 400", badRec.Code)
	}

	// Log redaction on /sub/<token>/... and panic recovery.
	var createSub release.CreateSubscriptionResponse
	client.doJSON(http.MethodPost, "/api/v1/subscriptions", map[string]string{
		"name": "LogTest", "slug": "logtest", "platform": "ios", "coreVersion": "5.24", "autoPublishPolicy": "manual",
	}, nil, http.StatusCreated, &createSub)
	u, _ := url.Parse(createSub.OneTimeDownloadURL)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	rawSubToken := parts[1]
	_ = client.do(http.MethodGet, u.RequestURI(), nil, nil)
	panicRec := client.do(http.MethodGet, "/sub/"+rawSubToken+"/panic", nil, nil)
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", panicRec.Code)
	}
	logs := logBuf.String()
	if strings.Contains(logs, rawSubToken) {
		t.Fatalf("raw subscription token leaked in logs:\n%s", logs)
	}
	if !strings.Contains(logs, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in logs:\n%s", logs)
	}

	// /readyz returns 503 when master key canary mismatches.
	wrongBox, _ := secret.New([]byte("wrong-key-material-32-bytes-fail"))
	badReadyRouter := NewRouter(Options{
		Build: config.BuildInfo{Version: "test"},
		Store: st,
		Box:   wrongBox,
	})
	readyRec := httptest.NewRecorder()
	badReadyRouter.ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with wrong key = %d body=%s, want 503", readyRec.Code, readyRec.Body.String())
	}
}

func itoaTest(v int) string {
	if v == 0 {
		return "0"
	}
	digits := ""
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}

func TestConsoleModes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	svc := auth.NewService(st.DB(), nil)
	if err := svc.InitAdmin(context.Background(), "", "password123"); err != nil {
		t.Fatal(err)
	}
	oldSession, _, err := svc.Authenticate(context.Background(), "password123")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"none", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			opts := Options{Auth: svc, ConsoleAuth: config.ConsoleAuth{Mode: mode, TrustedProxy: netip.MustParseAddr("192.0.2.1")}}
			router := gin.New()
			api := router.Group("")
			registerSessionRoutes(api, opts)
			api.Any("/protected", authMiddleware(opts.Auth, opts.ConsoleAuth), func(c *gin.Context) { c.String(200, actorFromContext(c)) })
			var csrf string
			request := func(method, path, peer, user, header, origin string, want int) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(method, path, nil)
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: oldSession})
				req.RemoteAddr = peer + ":1234"
				req.Header.Set("X-Forwarded-For", "192.0.2.1")
				req.Header.Set("Remote-User", user)
				req.Header.Set(csrfHeaderName, header)
				req.Header.Set("Origin", origin)
				req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != want {
					t.Fatalf("%s %s: got %d want %d: %s", method, path, rec.Code, want, rec.Body)
				}
				return rec
			}
			const peer = "192.0.2.1"
			want := "anonymous"
			if mode == "proxy" {
				want = "alice"
				request("GET", "/protected", "192.0.2.2", "alice", "", "", 401)
				request("GET", "/protected", peer, "", "", "", 401)
			}
			request("POST", "/sessions", peer, "alice", "", "", 403)
			rec := request("GET", "/sessions/current", peer, "alice", "", "", 200)
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == csrfCookieName {
					csrf = cookie.Value
				}
			}
			if csrf == "" || !strings.Contains(rec.Body.String(), csrf) {
				t.Fatal(rec.Body)
			}
			request("POST", "/protected", peer, "alice", "", "", 403)
			request("POST", "/protected", peer, "alice", csrf, "https://other.test", 403)
			if got := request("POST", "/protected", peer, "alice", csrf, "", 200).Body.String(); got != want {
				t.Fatal(got)
			}
		})
	}
}
