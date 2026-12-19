package unattended

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type runnerFunc struct {
	name string
	fn   func(context.Context) ([]Decision, error)
}

func (r runnerFunc) Name() string { return r.name }
func (r runnerFunc) Run(ctx context.Context) ([]Decision, error) {
	return r.fn(ctx)
}

func newTestService(t *testing.T) (*Service, *Repository) {
	t.Helper()
	st := newTestStore(t)
	repo := NewRepository(st.DB())
	if _, err := repo.EnsureMode(context.Background(), false, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("EnsureMode: %v", err)
	}
	svc := NewService(repo, Options{Interval: time.Hour})
	return svc, repo
}

func TestServiceDisabledModeRejectsRuns(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t)

	status, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Enabled || status.Running || status.LastRun != nil {
		t.Fatalf("initial status = %+v", status)
	}
	if _, err := svc.RunOnce(ctx, TriggerManual); !errors.Is(err, ErrDisabled) {
		t.Fatalf("RunOnce(disabled) error = %v, want ErrDisabled", err)
	}
}

func TestServiceSetEnabledAndRunLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t)

	status, err := svc.SetEnabled(ctx, true, "tester")
	if err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if !status.Enabled || status.UpdatedBy != "tester" || status.IntervalSeconds != 3600 {
		t.Fatalf("enabled status = %+v", status)
	}

	err = svc.RegisterRunner(runnerFunc{
		name: "refresh-and-publish",
		fn: func(context.Context) ([]Decision, error) {
			return []Decision{
				{TargetType: "subscription", TargetID: "sub1", TargetLabel: "Daily", Outcome: OutcomePublished, ReasonCode: "SAFE_CHANGE"},
				{TargetType: "subscription", TargetID: "sub2", TargetLabel: "Strict", Outcome: OutcomePaused, ReasonCode: "RISK_DETECTED", RiskFlags: []string{string(RiskNewScript)}},
				{TargetType: "source", TargetID: "src1", TargetLabel: "Upstream", Outcome: OutcomeSkipped, ReasonCode: "NOT_MODIFIED"},
				{TargetType: "source", TargetID: "src2", TargetLabel: "Other", Outcome: OutcomeNoop, ReasonCode: "NO_CHANGE"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterRunner: %v", err)
	}

	run, err := svc.RunOnce(ctx, TriggerManual)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if run.Status != RunCompleted || run.Trigger != TriggerManual {
		t.Fatalf("run = %+v", run)
	}
	if run.PublishedCount != 1 || run.PausedCount != 1 || run.SkippedCount != 1 || run.NoopCount != 1 || run.FailedCount != 0 {
		t.Fatalf("run counts = %+v", run)
	}
	if run.FinishedAt == nil || run.ErrorMessage != "" {
		t.Fatalf("run finish fields = %+v", run)
	}

	gotRun, decisions, err := svc.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.ID != run.ID || len(decisions) != 4 {
		t.Fatalf("GetRun = run %+v, decisions %+v", gotRun, decisions)
	}
	if decisions[0].RunID != run.ID || decisions[0].CreatedAt.IsZero() {
		t.Fatalf("decision missing run metadata: %+v", decisions[0])
	}
	if len(decisions[1].RiskFlags) != 1 || decisions[1].RiskFlags[0] != string(RiskNewScript) {
		t.Fatalf("decision risk flags = %+v", decisions[1].RiskFlags)
	}

	status, err = svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.LastRun == nil || status.LastRun.ID != run.ID || status.Running {
		t.Fatalf("status after run = %+v", status)
	}
}

func TestServiceRunnerFailureAndPanicAreRecorded(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t)
	if _, err := svc.SetEnabled(ctx, true, "tester"); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	if err := svc.RegisterRunner(runnerFunc{
		name: "failing",
		fn: func(context.Context) ([]Decision, error) {
			return nil, errors.New("upstream timeout")
		},
	}); err != nil {
		t.Fatalf("RegisterRunner failing: %v", err)
	}
	if err := svc.RegisterRunner(runnerFunc{
		name: "panicking",
		fn: func(context.Context) ([]Decision, error) {
			panic("boom")
		},
	}); err != nil {
		t.Fatalf("RegisterRunner panicking: %v", err)
	}

	run, err := svc.RunOnce(ctx, TriggerSchedule)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if run.Status != RunFailed {
		t.Fatalf("status = %q, want failed", run.Status)
	}
	if run.FailedCount != 2 {
		t.Fatalf("FailedCount = %d, want 2", run.FailedCount)
	}
	if !strings.Contains(run.ErrorMessage, "upstream timeout") || !strings.Contains(run.ErrorMessage, "panicked") {
		t.Fatalf("ErrorMessage = %q", run.ErrorMessage)
	}
	_, decisions, err := svc.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if len(decisions) != 2 || decisions[0].Outcome != OutcomeFailed || decisions[0].ReasonCode != "RUNNER_ERROR" {
		t.Fatalf("decisions = %+v", decisions)
	}

	if err := svc.RegisterRunner(runnerFunc{name: "failing", fn: func(context.Context) ([]Decision, error) { return nil, nil }}); err == nil {
		t.Fatal("expected duplicate runner name error")
	}
}

func TestServiceRejectsConcurrentRuns(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t)
	if _, err := svc.SetEnabled(ctx, true, "tester"); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	if err := svc.RegisterRunner(runnerFunc{
		name: "blocking",
		fn: func(context.Context) ([]Decision, error) {
			close(started)
			<-release
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("RegisterRunner: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	var firstRun Run
	var firstErr error
	go func() {
		defer wg.Done()
		firstRun, firstErr = svc.RunOnce(ctx, TriggerManual)
	}()
	<-started

	if _, err := svc.RunOnce(ctx, TriggerManual); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second RunOnce error = %v, want ErrAlreadyRunning", err)
	}
	status, err := svc.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Running {
		t.Fatal("expected status.Running while cycle is active")
	}

	close(release)
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("first RunOnce: %v", firstErr)
	}
	if firstRun.Status != RunCompleted {
		t.Fatalf("first run = %+v", firstRun)
	}
}

func TestServiceReconcileStaleRuns(t *testing.T) {
	ctx := context.Background()
	svc, repo := newTestService(t)
	run, err := repo.CreateRun(ctx, TriggerSchedule, time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	count, err := svc.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
	got, err := repo.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Status != RunFailed {
		t.Fatalf("status = %q, want failed", got.Status)
	}
}
