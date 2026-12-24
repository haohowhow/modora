// Package unattended implements the unattended-mode backend: persisted on/off
// mode state, scheduled run bookkeeping, risk-gated change assessment, and the
// orchestration boundary for background source refresh and safe auto-publish.
package unattended

import "time"

// Trigger identifies how an unattended run was started.
type Trigger string

const (
	TriggerSchedule Trigger = "schedule"
	TriggerManual   Trigger = "manual"
)

// RunStatus describes the lifecycle state of an unattended run.
type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunCompleted RunStatus = "completed"
	RunFailed    RunStatus = "failed"
)

// DecisionOutcome is the result of processing one target (source, subscription, or runner).
type DecisionOutcome string

const (
	OutcomePublished DecisionOutcome = "published"
	OutcomePaused    DecisionOutcome = "paused"
	OutcomeSkipped   DecisionOutcome = "skipped"
	OutcomeFailed    DecisionOutcome = "failed"
	OutcomeNoop      DecisionOutcome = "noop"
)

// Mode is the persisted runtime switch for unattended mode.
type Mode struct {
	Enabled      bool      `json:"enabled"`
	DirectUpdate bool      `json:"direct_update"`
	UpdatedBy    string    `json:"updated_by"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Run records one unattended cycle and its aggregate outcome.
type Run struct {
	ID             string         `json:"id"`
	Trigger        Trigger        `json:"trigger"`
	Status         RunStatus      `json:"status"`
	StartedAt      time.Time      `json:"started_at"`
	FinishedAt     *time.Time     `json:"finished_at"`
	PublishedCount int            `json:"published_count"`
	PausedCount    int            `json:"paused_count"`
	SkippedCount   int            `json:"skipped_count"`
	FailedCount    int            `json:"failed_count"`
	NoopCount      int            `json:"noop_count"`
	Summary        map[string]any `json:"summary"`
	ErrorMessage   string         `json:"error_message,omitempty"`
}

// Decision records the outcome for a single target within a run.
type Decision struct {
	ID          int64           `json:"id,omitempty"`
	RunID       string          `json:"run_id,omitempty"`
	TargetType  string          `json:"target_type"`
	TargetID    string          `json:"target_id"`
	TargetLabel string          `json:"target_label"`
	Outcome     DecisionOutcome `json:"outcome"`
	ReasonCode  string          `json:"reason_code"`
	RiskFlags   []string        `json:"risk_flags"`
	Detail      map[string]any  `json:"detail,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// Status is the public unattended-mode snapshot returned by the API.
type Status struct {
	Enabled         bool      `json:"enabled"`
	DirectUpdate    bool      `json:"direct_update"`
	IntervalSeconds int64     `json:"interval_seconds"`
	Running         bool      `json:"running"`
	UpdatedBy       string    `json:"updated_by"`
	UpdatedAt       time.Time `json:"updated_at"`
	LastRun         *Run      `json:"last_run"`
}

// RiskCode is a stable identifier for a change that blocks unattended auto-publish.
type RiskCode string

const (
	RiskNewScript         RiskCode = "NEW_SCRIPT"
	RiskNewCron           RiskCode = "NEW_CRON"
	RiskExpandMITM        RiskCode = "EXPAND_MITM"
	RiskDisableCertVerify RiskCode = "DISABLE_CERT_VERIFY"
	RiskParamMigration    RiskCode = "PARAM_MIGRATION"
	RiskEmptyModule       RiskCode = "EMPTY_MODULE"
)

// RiskFinding describes one detected risk with human-readable evidence.
type RiskFinding struct {
	Code    RiskCode `json:"code"`
	Message string   `json:"message"`
	Details []string `json:"details,omitempty"`
}

// ChangeAssessment is the deterministic result of comparing two module revisions.
type ChangeAssessment struct {
	Blocking bool          `json:"blocking"`
	Risks    []RiskFinding `json:"risks"`
}
