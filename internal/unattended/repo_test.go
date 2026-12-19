package unattended

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	return st
}

func TestRepositoryModeEnsureAndSet(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := NewRepository(st.DB())
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	mode, err := repo.EnsureMode(ctx, false, now)
	if err != nil {
		t.Fatalf("EnsureMode: %v", err)
	}
	if mode.Enabled || mode.UpdatedBy != "system" {
		t.Fatalf("mode = %+v, want disabled by system", mode)
	}

	// EnsureMode must not override an existing persisted value.
	updated, err := repo.SetMode(ctx, true, "tester", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if !updated.Enabled || updated.UpdatedBy != "tester" || !updated.UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("updated mode = %+v", updated)
	}
	again, err := repo.EnsureMode(ctx, false, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("second EnsureMode: %v", err)
	}
	if !again.Enabled || again.UpdatedBy != "tester" {
		t.Fatalf("EnsureMode overwrote existing mode: %+v", again)
	}
}

func TestRepositoryRunsDecisionsAndAudit(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := NewRepository(st.DB())
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	run, err := repo.CreateRun(ctx, TriggerManual, now)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if run.ID == "" || run.Status != RunRunning || run.Trigger != TriggerManual {
		t.Fatalf("created run = %+v", run)
	}

	decisions := []Decision{
		{
			RunID:       run.ID,
			TargetType:  "subscription",
			TargetID:    "sub1",
			TargetLabel: "Daily",
			Outcome:     OutcomePublished,
			ReasonCode:  "SAFE_CHANGE",
			RiskFlags:   []string{},
			Detail:      map[string]any{"seq": 2},
			CreatedAt:   now.Add(time.Second),
		},
		{
			RunID:       run.ID,
			TargetType:  "subscription",
			TargetID:    "sub2",
			TargetLabel: "Strict",
			Outcome:     OutcomePaused,
			ReasonCode:  "RISK_DETECTED",
			RiskFlags:   []string{string(RiskNewScript)},
			CreatedAt:   now.Add(2 * time.Second),
		},
	}
	if err := repo.InsertDecisions(ctx, decisions); err != nil {
		t.Fatalf("InsertDecisions: %v", err)
	}

	finished := now.Add(3 * time.Second)
	run.Status = RunCompleted
	run.FinishedAt = &finished
	run.PublishedCount = 1
	run.PausedCount = 1
	run.Summary = map[string]any{"runners": []string{"fake"}}
	if err := repo.FinishRun(ctx, run); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}

	got, err := repo.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Status != RunCompleted || got.PublishedCount != 1 || got.PausedCount != 1 {
		t.Fatalf("got run = %+v", got)
	}
	if got.FinishedAt == nil || !got.FinishedAt.Equal(finished) {
		t.Fatalf("FinishedAt = %v, want %v", got.FinishedAt, finished)
	}

	latest, err := repo.LatestRun(ctx)
	if err != nil || latest == nil || latest.ID != run.ID {
		t.Fatalf("LatestRun = %+v, err=%v", latest, err)
	}
	runs, err := repo.ListRuns(ctx, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns = %+v, err=%v", runs, err)
	}

	listed, err := repo.ListDecisions(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListDecisions: %v", err)
	}
	if len(listed) != 2 || listed[0].TargetID != "sub1" || listed[1].Outcome != OutcomePaused {
		t.Fatalf("decisions = %+v", listed)
	}

	if err := repo.RecordAudit(ctx, "tester", "unattended.mode.update", "unattended_mode", "1", "success", map[string]any{"enabled": true}, now); err != nil {
		t.Fatalf("RecordAudit: %v", err)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events WHERE actor = 'tester'`).Scan(&count); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit count = %d, want 1", count)
	}

	if _, err := repo.GetRun(ctx, "missing"); err != ErrRunNotFound {
		t.Fatalf("GetRun(missing) error = %v, want ErrRunNotFound", err)
	}
}

func TestRepositoryMarkStaleRunningFailed(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	repo := NewRepository(st.DB())
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	run, err := repo.CreateRun(ctx, TriggerSchedule, now)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	affected, err := repo.MarkStaleRunningFailed(ctx, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("MarkStaleRunningFailed: %v", err)
	}
	if affected != 1 {
		t.Fatalf("affected = %d, want 1", affected)
	}
	got, err := repo.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Status != RunFailed || got.ErrorMessage == "" || got.FinishedAt == nil {
		t.Fatalf("stale run = %+v", got)
	}
}
