package unattended

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"modora.local/server/internal/auditctx"
)

var (
	// ErrRunNotFound is returned when an unattended run ID does not exist.
	ErrRunNotFound = errors.New("unattended run not found")
	// ErrDisabled is returned when an unattended cycle is requested while the mode is off.
	ErrDisabled = errors.New("unattended mode is disabled")
	// ErrAlreadyRunning is returned when an unattended cycle is already in progress.
	ErrAlreadyRunning = errors.New("unattended run already in progress")
)

// Repository persists unattended mode state, runs, decisions, and audit events in SQLite.
type Repository struct {
	db *sql.DB
}

// NewRepository creates a repository over an existing SQLite connection.
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

const timeLayout = time.RFC3339Nano

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseDBTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse timestamp %q: %w", raw, err)
	}
	return t.UTC(), nil
}

func parseNullableTime(raw sql.NullString) (*time.Time, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	t, err := parseDBTime(raw.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate %s id: %w", prefix, err)
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// EnsureMode inserts the singleton mode row when missing and returns the current mode.
func (r *Repository) EnsureMode(ctx context.Context, defaultEnabled bool, now time.Time) (Mode, error) {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO unattended_mode (id, enabled, updated_by, updated_at)
VALUES (1, ?, 'system', ?)
ON CONFLICT(id) DO NOTHING`, boolToInt(defaultEnabled), formatTime(now))
	if err != nil {
		return Mode{}, fmt.Errorf("ensure unattended mode: %w", err)
	}
	return r.GetMode(ctx)
}

// GetMode loads the current unattended mode state.
func (r *Repository) GetMode(ctx context.Context) (Mode, error) {
	var enabled, direct int
	var updatedBy, updatedAt string
	err := r.db.QueryRowContext(ctx, `
SELECT enabled, direct_update, updated_by, updated_at FROM unattended_mode WHERE id = 1
`).Scan(&enabled, &direct, &updatedBy, &updatedAt)
	if err != nil {
		return Mode{}, fmt.Errorf("get unattended mode: %w", err)
	}
	t, err := parseDBTime(updatedAt)
	if err != nil {
		return Mode{}, err
	}
	return Mode{Enabled: enabled == 1, DirectUpdate: direct == 1, UpdatedBy: updatedBy, UpdatedAt: t}, nil
}

// SetMode persists the unattended mode switch and returns the updated state.
func (r *Repository) SetMode(ctx context.Context, enabled bool, actor string, now time.Time) (Mode, error) {
	return r.setMode(ctx, enabled, nil, actor, now)
}

func (r *Repository) setMode(ctx context.Context, enabled bool, direct *bool, actor string, now time.Time) (Mode, error) {
	if actor == "" {
		actor = "system"
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO unattended_mode (id, enabled, direct_update, updated_by, updated_at)
VALUES (1, ?, COALESCE(?, 0), ?, ?)
ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled, direct_update = COALESCE(?, unattended_mode.direct_update),
  updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		boolToInt(enabled), direct, actor, formatTime(now), direct)
	if err != nil {
		return Mode{}, fmt.Errorf("set unattended mode: %w", err)
	}
	return r.GetMode(ctx)
}

// MarkStaleRunningFailed closes runs left in the running state by a previous process.
func (r *Repository) MarkStaleRunningFailed(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
UPDATE unattended_runs
SET status = 'failed', finished_at = ?, error_message = ?
WHERE status = 'running'`, formatTime(now), "interrupted by process restart")
	if err != nil {
		return 0, fmt.Errorf("mark stale unattended runs failed: %w", err)
	}
	return res.RowsAffected()
}

// CreateRun inserts a new running unattended cycle.
func (r *Repository) CreateRun(ctx context.Context, trigger Trigger, startedAt time.Time) (Run, error) {
	id, err := newID("unr_")
	if err != nil {
		return Run{}, err
	}
	run := Run{
		ID:        id,
		Trigger:   trigger,
		Status:    RunRunning,
		StartedAt: startedAt.UTC(),
		Summary:   map[string]any{},
	}
	_, err = r.db.ExecContext(ctx, `
INSERT INTO unattended_runs (id, trigger, status, started_at, summary_json)
VALUES (?, ?, ?, ?, '{}')`, run.ID, string(run.Trigger), string(run.Status), formatTime(run.StartedAt))
	if err != nil {
		return Run{}, fmt.Errorf("create unattended run: %w", err)
	}
	return run, nil
}

// FinishRun persists the terminal state and counters of a run.
func (r *Repository) FinishRun(ctx context.Context, run Run) error {
	summary := run.Summary
	if summary == nil {
		summary = map[string]any{}
	}
	summaryJSON, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("encode run summary: %w", err)
	}
	var finishedAt any
	if run.FinishedAt != nil {
		finishedAt = formatTime(*run.FinishedAt)
	}
	res, err := r.db.ExecContext(ctx, `
UPDATE unattended_runs
SET status = ?, finished_at = ?, published_count = ?, paused_count = ?, skipped_count = ?,
    failed_count = ?, noop_count = ?, summary_json = ?, error_message = ?
WHERE id = ?`,
		string(run.Status), finishedAt, run.PublishedCount, run.PausedCount, run.SkippedCount,
		run.FailedCount, run.NoopCount, string(summaryJSON), run.ErrorMessage, run.ID)
	if err != nil {
		return fmt.Errorf("finish unattended run: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrRunNotFound
	}
	return nil
}

const runSelectColumns = `
SELECT id, trigger, status, started_at, finished_at, published_count, paused_count,
       skipped_count, failed_count, noop_count, summary_json, error_message
FROM unattended_runs`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRun(scanner rowScanner) (Run, error) {
	var run Run
	var trigger, status, startedAt string
	var finishedAt sql.NullString
	var summaryJSON string
	err := scanner.Scan(
		&run.ID, &trigger, &status, &startedAt, &finishedAt,
		&run.PublishedCount, &run.PausedCount, &run.SkippedCount, &run.FailedCount, &run.NoopCount,
		&summaryJSON, &run.ErrorMessage,
	)
	if err != nil {
		return Run{}, err
	}
	run.Trigger = Trigger(trigger)
	run.Status = RunStatus(status)
	run.StartedAt, err = parseDBTime(startedAt)
	if err != nil {
		return Run{}, err
	}
	run.FinishedAt, err = parseNullableTime(finishedAt)
	if err != nil {
		return Run{}, err
	}
	run.Summary = map[string]any{}
	if strings.TrimSpace(summaryJSON) != "" {
		if err := json.Unmarshal([]byte(summaryJSON), &run.Summary); err != nil {
			return Run{}, fmt.Errorf("decode run summary: %w", err)
		}
	}
	return run, nil
}

// GetRun loads a run by ID.
func (r *Repository) GetRun(ctx context.Context, id string) (Run, error) {
	run, err := scanRun(r.db.QueryRowContext(ctx, runSelectColumns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrRunNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("get unattended run: %w", err)
	}
	return run, nil
}

// LatestRun returns the most recent run, or nil when no run exists.
func (r *Repository) LatestRun(ctx context.Context) (*Run, error) {
	run, err := scanRun(r.db.QueryRowContext(ctx, runSelectColumns+` ORDER BY started_at DESC, rowid DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get latest unattended run: %w", err)
	}
	return &run, nil
}

// ListRuns returns recent runs ordered newest first.
func (r *Repository) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := r.db.QueryContext(ctx, runSelectColumns+` ORDER BY started_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list unattended runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	runs := make([]Run, 0)
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan unattended run: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unattended runs: %w", err)
	}
	return runs, nil
}

// InsertDecisions persists all decisions for a completed or in-progress run atomically.
func (r *Repository) InsertDecisions(ctx context.Context, decisions []Decision) error {
	if len(decisions) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin decisions tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO unattended_decisions
(run_id, target_type, target_id, target_label, outcome, reason_code, risk_flags_json, detail_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare decision insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for _, d := range decisions {
		riskFlags := d.RiskFlags
		if riskFlags == nil {
			riskFlags = []string{}
		}
		riskJSON, err := json.Marshal(riskFlags)
		if err != nil {
			return fmt.Errorf("encode risk flags: %w", err)
		}
		detail := d.Detail
		if detail == nil {
			detail = map[string]any{}
		}
		detailJSON, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("encode decision detail: %w", err)
		}
		if _, err := stmt.ExecContext(ctx,
			d.RunID, d.TargetType, d.TargetID, d.TargetLabel, string(d.Outcome), d.ReasonCode,
			string(riskJSON), string(detailJSON), formatTime(d.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert decision: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit decisions: %w", err)
	}
	return nil
}

// ListDecisions returns decisions recorded for a run in insertion order.
func (r *Repository) ListDecisions(ctx context.Context, runID string) ([]Decision, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT id, run_id, target_type, target_id, target_label, outcome, reason_code,
       risk_flags_json, detail_json, created_at
FROM unattended_decisions
WHERE run_id = ?
ORDER BY id ASC`, runID)
	if err != nil {
		return nil, fmt.Errorf("list unattended decisions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	decisions := make([]Decision, 0)
	for rows.Next() {
		var d Decision
		var outcome, riskJSON, detailJSON, createdAt string
		if err := rows.Scan(
			&d.ID, &d.RunID, &d.TargetType, &d.TargetID, &d.TargetLabel, &outcome,
			&d.ReasonCode, &riskJSON, &detailJSON, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan unattended decision: %w", err)
		}
		d.Outcome = DecisionOutcome(outcome)
		d.RiskFlags = []string{}
		if strings.TrimSpace(riskJSON) != "" {
			if err := json.Unmarshal([]byte(riskJSON), &d.RiskFlags); err != nil {
				return nil, fmt.Errorf("decode decision risk flags: %w", err)
			}
		}
		d.Detail = map[string]any{}
		if strings.TrimSpace(detailJSON) != "" {
			if err := json.Unmarshal([]byte(detailJSON), &d.Detail); err != nil {
				return nil, fmt.Errorf("decode decision detail: %w", err)
			}
		}
		d.CreatedAt, err = parseDBTime(createdAt)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unattended decisions: %w", err)
	}
	return decisions, nil
}

// RecordAudit appends an audit event without returning sensitive request data.
func (r *Repository) RecordAudit(ctx context.Context, actor, action, targetType, targetID, outcome string, detail map[string]any, now time.Time) error {
	id, err := newID("aud_")
	if err != nil {
		return err
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("encode audit detail: %w", err)
	}
	targetLabel := targetID
	switch targetType {
	case "unattended", "unattended_mode":
		targetLabel = "无人值守模式"
	case "unattended_run":
		targetLabel = "无人值守巡检"
	}
	_, err = r.db.ExecContext(ctx, `
INSERT INTO audit_events (id, actor, action, target_type, target_id, target_label, outcome, request_id, detail_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, actor, action, targetType, targetID, targetLabel, outcome, auditctx.RequestID(ctx), string(detailJSON), formatTime(now))
	if err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}
	return nil
}
