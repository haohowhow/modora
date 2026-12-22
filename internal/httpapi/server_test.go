package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"modora.local/server/internal/config"
	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

func TestHealthReadyAndMetaEndpoints(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	router := NewRouter(Options{
		Build: config.BuildInfo{
			Version:   "0.1.0-test",
			Commit:    "abc1234",
			BuildTime: "2026-12-17T00:00:00Z",
		},
		Store: st,
		WebAssets: fstest.MapFS{
			"index.html":  {Data: []byte("<!doctype html><html><body>Modora</body></html>")},
			"favicon.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		},
	})

	// 1. /healthz
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("expected X-Request-ID header on /healthz")
	}

	// 2. /readyz
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// 3. /api/v1/meta
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/v1/meta status = %d, want 200", rec.Code)
	}
	var meta map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode /api/v1/meta: %v", err)
	}
	if meta["version"] != "0.1.0-test" {
		t.Errorf("version = %v, want 0.1.0-test", meta["version"])
	}
	if meta["schema_version"] == "" {
		t.Errorf("expected non-empty schema_version")
	}

	// 4. Unknown API path returns structured JSON error with request_id
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown API status = %d, want 404", rec.Code)
	}
	var errResp ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if errResp.Code != "NOT_FOUND" || errResp.RequestID == "" {
		t.Errorf("unexpected error payload: %+v", errResp)
	}

	// 5. Embedded SPA fallback on /
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}

	// 6. Static public icon asset served directly without SPA rewrite
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /favicon.svg status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
		t.Errorf("GET /favicon.svg Content-Type = %q, want image/svg+xml", ct)
	}
	if !strings.HasPrefix(rec.Body.String(), "<svg") {
		t.Errorf("GET /favicon.svg body = %q, want SVG prefix", rec.Body.String())
	}
}
