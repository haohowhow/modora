package unattended

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultInterval    = 6 * time.Hour
	finalizeTimeout    = 5 * time.Second
	defaultRunnerActor = "unattended"
)

// Runner is a unit of unattended work (for example: refresh due sources, then
// evaluate and auto-publish safe subscription changes). Runners return one
// decision per target they inspected; the service records those decisions.
type Runner interface {
	Name() string
	Run(ctx context.Context) ([]Decision, error)
}

// Service coordinates unattended mode state and cycle execution.
type Service struct {
	repo     *Repository
	interval time.Duration
	clock    func() time.Time

	running atomic.Bool

	mu      sync.RWMutex
	runners []Runner
}

// Options configures a Service.
type Options struct {
	Interval time.Duration
	Clock    func() time.Time
}

// NewService constructs an unattended-mode service.
func NewService(repo *Repository, opts Options) *Service {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Service{repo: repo, interval: interval, clock: clock}
}

func (s *Service) now() time.Time {
	return s.clock().UTC()
}

// RegisterRunner adds a runner to future cycles. Names must be unique.
func (s *Service) RegisterRunner(r Runner) error {
	if r == nil {
		return errors.New("runner must not be nil")
	}
	name := strings.TrimSpace(r.Name())
	if name == "" {
		return errors.New("runner name must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.runners {
		if existing.Name() == name {
			return fmt.Errorf("runner %q already registered", name)
		}
	}
	s.runners = append(s.runners, r)
	return nil
}

func (s *Service) runnerSnapshot() []Runner {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Runner, len(s.runners))
	copy(out, s.runners)
	return out
}

// Reconcile marks runs abandoned by a previous process as failed.
func (s *Service) Reconcile(ctx context.Context) (int64, error) {
	return s.repo.MarkStaleRunningFailed(ctx, s.now())
}

// Status returns the persisted mode, scheduler metadata, and latest run.
func (s *Service) Status(ctx context.Context) (Status, error) {
	mode, err := s.repo.GetMode(ctx)
	if err != nil {
		return Status{}, err
	}
	lastRun, err := s.repo.LatestRun(ctx)
	if err != nil {
		return Status{}, err
	}
	return Status{
		Enabled:         mode.Enabled,
		DirectUpdate:    mode.DirectUpdate,
		IntervalSeconds: int64(s.interval / time.Second),
		Running:         s.running.Load(),
		UpdatedBy:       mode.UpdatedBy,
		UpdatedAt:       mode.UpdatedAt,
		LastRun:         lastRun,
	}, nil
}

// SetEnabled toggles unattended mode and records an audit event.
func (s *Service) SetEnabled(ctx context.Context, enabled bool, actor string) (Status, error) {
	return s.UpdateMode(ctx, enabled, nil, actor)
}

// UpdateMode preserves the current confirmation policy when direct is omitted.
func (s *Service) UpdateMode(ctx context.Context, enabled bool, direct *bool, actor string) (Status, error) {
	if strings.TrimSpace(actor) == "" {
		actor = "local"
	}
	now := s.now()
	mode, err := s.repo.setMode(ctx, enabled, direct, actor, now)
	if err != nil {
		return Status{}, err
	}
	if err := s.repo.RecordAudit(ctx, actor, "unattended.mode.update", "unattended_mode", "1", "success", map[string]any{
		"enabled":       enabled,
		"direct_update": mode.DirectUpdate,
	}, now); err != nil {
		return Status{}, err
	}
	return s.Status(ctx)
}

type directUpdateKey struct{}

// DirectUpdate returns the policy captured at the start of this cycle.
func DirectUpdate(ctx context.Context) bool {
	direct, _ := ctx.Value(directUpdateKey{}).(bool)
	return direct
}

// RunOnce executes one unattended cycle synchronously. It returns ErrDisabled
// when unattended mode is off and ErrAlreadyRunning when a cycle is active.
func (s *Service) RunOnce(ctx context.Context, trigger Trigger) (Run, error) {
	if trigger != TriggerSchedule && trigger != TriggerManual {
		return Run{}, fmt.Errorf("invalid unattended trigger %q", trigger)
	}
	mode, err := s.repo.GetMode(ctx)
	if err != nil {
		return Run{}, err
	}
	if !mode.Enabled {
		return Run{}, ErrDisabled
	}
	if !s.running.CompareAndSwap(false, true) {
		return Run{}, ErrAlreadyRunning
	}
	defer s.running.Store(false)

	run, err := s.repo.CreateRun(ctx, trigger, s.now())
	if err != nil {
		return Run{}, err
	}

	ctx = context.WithValue(ctx, directUpdateKey{}, mode.DirectUpdate)
	runners := s.runnerSnapshot()
	names := make([]string, 0, len(runners))
	var decisions []Decision
	var runnerErrors []string

	for _, runner := range runners {
		names = append(names, runner.Name())
		if err := ctx.Err(); err != nil {
			runnerErrors = append(runnerErrors, fmt.Sprintf("%s: %v", runner.Name(), err))
			break
		}
		produced, runErr := executeRunner(ctx, runner)
		for i := range produced {
			produced[i].RunID = run.ID
			if produced[i].CreatedAt.IsZero() {
				produced[i].CreatedAt = s.now()
			}
			if produced[i].RiskFlags == nil {
				produced[i].RiskFlags = []string{}
			}
		}
		if runErr != nil {
			runnerErrors = append(runnerErrors, fmt.Sprintf("%s: %v", runner.Name(), runErr))
			produced = append(produced, Decision{
				RunID:       run.ID,
				TargetType:  "runner",
				TargetID:    runner.Name(),
				TargetLabel: runner.Name(),
				Outcome:     OutcomeFailed,
				ReasonCode:  "RUNNER_ERROR",
				RiskFlags:   []string{},
				Detail:      map[string]any{"error": runErr.Error()},
				CreatedAt:   s.now(),
			})
		}
		if len(produced) > 0 {
			persistCtx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
			err := s.repo.InsertDecisions(persistCtx, produced)
			cancelPersist()
			if err != nil {
				s.abortRun(ctx, run, runnerErrors, err)
				return run, err
			}
			decisions = append(decisions, produced...)
		}
	}

	if len(runnerErrors) > 0 {
		run.Status = RunFailed
		run.ErrorMessage = strings.Join(runnerErrors, "; ")
	} else {
		run.Status = RunCompleted
	}
	for _, d := range decisions {
		switch d.Outcome {
		case OutcomePublished:
			run.PublishedCount++
		case OutcomePaused:
			run.PausedCount++
		case OutcomeSkipped:
			run.SkippedCount++
		case OutcomeFailed:
			run.FailedCount++
		case OutcomeNoop:
			run.NoopCount++
		}
	}
	if runnerErrors == nil {
		runnerErrors = []string{}
	}
	if names == nil {
		names = []string{}
	}
	run.Summary = map[string]any{
		"runners": names,
		"errors":  runnerErrors,
	}
	finishedAt := s.now()
	run.FinishedAt = &finishedAt

	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer cancel()
	if err := s.repo.FinishRun(finalizeCtx, run); err != nil {
		return run, err
	}
	outcome := "success"
	if run.Status == RunFailed {
		outcome = "error"
	}
	detail := map[string]any{
		"trigger":         string(run.Trigger),
		"published_count": run.PublishedCount,
		"paused_count":    run.PausedCount,
		"skipped_count":   run.SkippedCount,
		"failed_count":    run.FailedCount,
		"noop_count":      run.NoopCount,
	}
	if err := s.repo.RecordAudit(finalizeCtx, defaultRunnerActor, "unattended.run", "unattended_run", run.ID, outcome, detail, finishedAt); err != nil {
		return run, err
	}
	return run, nil
}

func (s *Service) abortRun(ctx context.Context, run Run, runnerErrors []string, cause error) {
	run.Status = RunFailed
	run.ErrorMessage = fmt.Sprintf("persist decisions: %v", cause)
	if len(runnerErrors) > 0 {
		run.ErrorMessage = strings.Join(runnerErrors, "; ") + "; " + run.ErrorMessage
	}
	run.Summary = map[string]any{"errors": append(runnerErrors, cause.Error())}
	finishedAt := s.now()
	run.FinishedAt = &finishedAt
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer cancel()
	_ = s.repo.FinishRun(finalizeCtx, run)
}

func executeRunner(ctx context.Context, r Runner) (decisions []Decision, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("runner panicked: %v", rec)
		}
	}()
	return r.Run(ctx)
}

// ListRuns returns recent runs newest first.
func (s *Service) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	return s.repo.ListRuns(ctx, limit)
}

// GetRun returns a run and all decisions it recorded.
func (s *Service) GetRun(ctx context.Context, id string) (Run, []Decision, error) {
	run, err := s.repo.GetRun(ctx, id)
	if err != nil {
		return Run{}, nil, err
	}
	decisions, err := s.repo.ListDecisions(ctx, id)
	if err != nil {
		return Run{}, nil, err
	}
	return run, decisions, nil
}
