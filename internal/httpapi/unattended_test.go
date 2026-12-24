package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/store"
	"modora.local/server/internal/unattended"
	"modora.local/server/migrations"
)

type staticRunner struct {
	name      string
	decisions []unattended.Decision
}

func (r staticRunner) Name() string { return r.name }
func (r staticRunner) Run(context.Context) ([]unattended.Decision, error) {
	return r.decisions, nil
}

func newUnattendedTestRouter(t *testing.T) (*ginRouter, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	repo := unattended.NewRepository(st.DB())
	if _, err := repo.EnsureMode(context.Background(), false, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("EnsureMode: %v", err)
	}
	svc := unattended.NewService(repo, unattended.Options{Interval: 2 * time.Hour})
	if err := svc.RegisterRunner(staticRunner{
		name: "test-runner",
		decisions: []unattended.Decision{
			{
				TargetType:  "subscription",
				TargetID:    "sub1",
				TargetLabel: "Daily",
				Outcome:     unattended.OutcomePublished,
				ReasonCode:  "SAFE_CHANGE",
			},
		},
	}); err != nil {
		t.Fatalf("RegisterRunner: %v", err)
	}
	authSvc := auth.NewService(st.DB(), nil)
	if err := authSvc.InitAdmin(context.Background(), "", "password123"); err != nil {
		t.Fatalf("InitAdmin: %v", err)
	}
	_, secret, err := authSvc.CreateAPIToken(context.Background(), "admin", "test-api", []string{"read", "write_draft", "publish"}, nil)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	router := NewRouter(Options{
		Build:      config.BuildInfo{Version: "test"},
		Store:      st,
		Auth:       authSvc,
		Unattended: svc,
	})
	return &ginRouter{handler: router, token: secret, authSvc: authSvc}, st
}

type ginRouter struct {
	handler http.Handler
	token   string
	authSvc *auth.Service
}

func (g *ginRouter) do(method, path string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	g.handler.ServeHTTP(rec, req)
	return rec
}

func TestUnattendedAPIWorkflow(t *testing.T) {
	router, _ := newUnattendedTestRouter(t)

	// Initial status is disabled and has no runs.
	rec := router.do(http.MethodGet, "/api/v1/unattended", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var status unattended.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.Enabled || status.DirectUpdate || status.IntervalSeconds != 7200 || status.LastRun != nil {
		t.Fatalf("status = %+v", status)
	}

	// Manual run is rejected while disabled.
	rec = router.do(http.MethodPost, "/api/v1/unattended/runs", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST run disabled = %d, want 409", rec.Code)
	}
	var errResp ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if errResp.Code != "UNATTENDED_DISABLED" {
		t.Fatalf("error code = %q", errResp.Code)
	}

	// Strict JSON validation.
	rec = router.do(http.MethodPut, "/api/v1/unattended", []byte(`{"enabled":true,"extra":1}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown field = %d, want 400", rec.Code)
	}
	rec = router.do(http.MethodPut, "/api/v1/unattended", []byte(`{}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT missing enabled = %d, want 400", rec.Code)
	}

	// Enable mode.
	rec = router.do(http.MethodPut, "/api/v1/unattended", []byte(`{"enabled":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT enable = %d, body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode enabled status: %v", err)
	}
	if !status.Enabled || status.DirectUpdate || status.UpdatedBy != "test-api" {
		t.Fatalf("enabled status = %+v", status)
	}
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"enabled":true,"direct_update":true}`, true},
		{`{"enabled":true}`, true},
		{`{"enabled":true,"direct_update":false}`, false},
	} {
		rec = router.do(http.MethodPut, "/api/v1/unattended", []byte(tc.body))
		status = unattended.Status{}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.DirectUpdate != tc.want {
			t.Fatalf("PUT %s = %d %s", tc.body, rec.Code, rec.Body.String())
		}
	}

	// Trigger a manual run synchronously.
	rec = router.do(http.MethodPost, "/api/v1/unattended/runs", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST run = %d, body=%s", rec.Code, rec.Body.String())
	}
	var run unattended.Run
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.Status != unattended.RunCompleted || run.Trigger != unattended.TriggerManual || run.PublishedCount != 1 {
		t.Fatalf("run = %+v", run)
	}

	// List runs and load run detail with decisions.
	rec = router.do(http.MethodGet, "/api/v1/unattended/runs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET runs = %d", rec.Code)
	}
	var runs []unattended.Run
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("runs = %+v", runs)
	}

	rec = router.do(http.MethodGet, "/api/v1/unattended/runs/"+run.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET run detail = %d", rec.Code)
	}
	var detail struct {
		Run       unattended.Run        `json:"run"`
		Decisions []unattended.Decision `json:"decisions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode run detail: %v", err)
	}
	if detail.Run.ID != run.ID || len(detail.Decisions) != 1 || detail.Decisions[0].TargetID != "sub1" {
		t.Fatalf("detail = %+v", detail)
	}

	rec = router.do(http.MethodGet, "/api/v1/unattended/runs/nope", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing run = %d, want 404", rec.Code)
	}
	rec = router.do(http.MethodGet, "/api/v1/unattended/runs?limit=0", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET runs invalid limit = %d, want 400", rec.Code)
	}

	// Status now reflects the latest run.
	rec = router.do(http.MethodGet, "/api/v1/unattended", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status after run = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode final status: %v", err)
	}
	if status.LastRun == nil || status.LastRun.ID != run.ID {
		t.Fatalf("final status = %+v", status)
	}
}

func TestUnattendedRequiresPublishScope(t *testing.T) {
	router, _ := newUnattendedTestRouter(t)
	_, draftToken, err := router.authSvc.CreateAPIToken(context.Background(), "admin", "draft-only", []string{"read", "write_draft"}, nil)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	draftClient := &ginRouter{handler: router.handler, token: draftToken}

	if rec := draftClient.do(http.MethodPut, "/api/v1/unattended", []byte(`{"enabled":true}`)); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT /api/v1/unattended with write_draft = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if rec := draftClient.do(http.MethodPost, "/api/v1/unattended/runs", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/v1/unattended/runs with write_draft = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
}
