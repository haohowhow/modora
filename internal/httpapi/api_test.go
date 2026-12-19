package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	t      *testing.T
	router http.Handler
	cookie string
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
	for k, v := range headers {
		req.Header.Set(k, v)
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
	client.cookie = cookieValue
	var sessionResp map[string]bool
	client.doJSON(http.MethodGet, "/api/v1/sessions/current", nil, nil, http.StatusOK, &sessionResp)
	if !sessionResp["authenticated"] {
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
