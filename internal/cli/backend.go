// Package cli implements Modora's AI-friendly command-line control interface.
// Every command emits structured JSON to stdout (or raw artifacts when requested)
// and structured JSON errors to stderr with deterministic exit codes.
package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/surge"
	"modora.local/server/internal/unattended"
)

// Exit codes returned by the CLI for deterministic automation and AI agents.
const (
	ExitOK       = 0
	ExitError    = 1
	ExitUsage    = 2
	ExitAuth     = 3
	ExitNotFound = 4
	ExitConflict = 5
)

// CLIError represents a structured error rendered to stderr as JSON.
type CLIError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Status    int            `json:"status,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	ExitCode  int            `json:"-"`
}

func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return e.Code + ": " + e.Message
	}
	return e.Message
}

func usageError(format string, args ...any) *CLIError {
	return &CLIError{
		Code:     "USAGE_ERROR",
		Message:  fmt.Sprintf(format, args...),
		ExitCode: ExitUsage,
	}
}

func authError(code, msg string) *CLIError {
	return &CLIError{
		Code:     code,
		Message:  msg,
		Status:   http.StatusUnauthorized,
		ExitCode: ExitAuth,
	}
}

func forbiddenError(msg string) *CLIError {
	return &CLIError{
		Code:     "FORBIDDEN",
		Message:  msg,
		Status:   http.StatusForbidden,
		ExitCode: ExitAuth,
	}
}

func exitCodeForStatus(status int) int {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ExitAuth
	case http.StatusNotFound:
		return ExitNotFound
	case http.StatusConflict, http.StatusPreconditionFailed, http.StatusUnprocessableEntity:
		return ExitConflict
	case http.StatusBadRequest:
		return ExitUsage
	default:
		return ExitError
	}
}

func wrapReleaseError(err error) error {
	if err == nil {
		return nil
	}
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		return cliErr
	}
	var relErr *release.Error
	if errors.As(err, &relErr) {
		return &CLIError{
			Code:     relErr.Code,
			Message:  relErr.Message,
			Status:   relErr.Status,
			Details:  relErr.Details,
			ExitCode: exitCodeForStatus(relErr.Status),
		}
	}
	return &CLIError{
		Code:     "INTERNAL_ERROR",
		Message:  err.Error(),
		ExitCode: ExitError,
	}
}

// MetaInfo describes build and schema metadata from the Modora backend.
type MetaInfo struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	BuildTime     string `json:"build_time"`
	SchemaVersion string `json:"schema_version"`
	WebUIEmbedded bool   `json:"webui_embedded"`
}

// StatusResult aggregates health, readiness, and metadata checks.
type StatusResult struct {
	Mode   string         `json:"mode"`
	Target string         `json:"target"`
	Health map[string]any `json:"health"`
	Ready  map[string]any `json:"ready"`
	Meta   *MetaInfo      `json:"meta,omitempty"`
	OK     bool           `json:"ok"`
}

// CreateSubscriptionInput holds fields for creating a subscription.
type CreateSubscriptionInput struct {
	Name              string `json:"name"`
	Slug              string `json:"slug"`
	Platform          string `json:"platform"`
	CoreVersion       string `json:"coreVersion"`
	AutoPublishPolicy string `json:"autoPublishPolicy"`
}

// UpdateSubscriptionInput holds optional fields for updating a subscription.
type UpdateSubscriptionInput struct {
	Name              *string `json:"name,omitempty"`
	Platform          *string `json:"platform,omitempty"`
	CoreVersion       *string `json:"coreVersion,omitempty"`
	AutoPublishPolicy *string `json:"autoPublishPolicy,omitempty"`
}

// CreateTokenResult wraps a newly created API token and its one-time plaintext secret.
type CreateTokenResult struct {
	Token         auth.TokenRecord `json:"token"`
	OneTimeSecret string           `json:"oneTimeSecret"`
}

// UnattendedRunDetail combines a run header with its per-target decisions.
type UnattendedRunDetail struct {
	Run       unattended.Run        `json:"run"`
	Decisions []unattended.Decision `json:"decisions"`
}

// RawAPIRequest defines a generic HTTP request for `modora api`.
type RawAPIRequest struct {
	Method  string
	Path    string
	Headers map[string]string
	Body    []byte
}

// RawAPIResponse captures a generic HTTP response for `modora api`.
type RawAPIResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    any               `json:"body"`
}

// Backend abstracts HTTP API mode and Direct local SQLite mode behind one interface.
type Backend interface {
	Close() error
	Mode() string
	Target() string

	// System
	Status(ctx context.Context) (StatusResult, error)
	Meta(ctx context.Context) (MetaInfo, error)

	// Modules
	ListModules(ctx context.Context, filter release.ModuleFilter) ([]release.ModuleInstance, int, error)
	GetModule(ctx context.Context, id string) (release.ModuleInstance, error)
	ImportTextModule(ctx context.Context, req release.ImportTextRequest) (release.ModuleInstance, error)
	BatchImportURLs(ctx context.Context, urls []string) ([]release.BatchImportLineResult, error)
	CloneModule(ctx context.Context, sourceModuleID, alias string) (release.ModuleInstance, error)
	UpdateModule(ctx context.Context, id string, alias *string, enabled *bool) (release.ModuleInstance, error)
	ArchiveModule(ctx context.Context, id string) error
	CheckAllModuleUpdates(ctx context.Context) (release.CheckAllResult, error)
	CheckModuleUpdate(ctx context.Context, id string) (release.ModuleInstance, error)
	AcceptModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error)
	DismissModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error)
	GetModuleArguments(ctx context.Context, id string) ([]release.ArgumentView, error)
	PatchModuleArguments(ctx context.Context, id string, req release.PatchArgumentsRequest) (release.PatchArgumentsResponse, error)

	// Subscriptions
	ListSubscriptions(ctx context.Context, filter release.SubscriptionFilter) ([]release.Subscription, int, error)
	GetSubscription(ctx context.Context, id string) (release.Subscription, error)
	CreateSubscription(ctx context.Context, in CreateSubscriptionInput) (release.CreateSubscriptionResponse, error)
	UpdateSubscription(ctx context.Context, id string, in UpdateSubscriptionInput) (release.Subscription, error)
	RotateSubscriptionToken(ctx context.Context, id string) (release.RotateTokenResponse, error)
	UpdateSubscriptionMembers(ctx context.Context, id string, members []release.SubscriptionMember, ifMatch int) (release.Subscription, error)
	UpdateSubscriptionOverrides(ctx context.Context, id string, overrides []surge.OverrideRule, ifMatch int) (release.Subscription, error)
	ListSubscriptionScripts(ctx context.Context, id string) ([]release.SubscriptionScriptView, error)
	LockSubscriptionScript(ctx context.Context, id, scriptName, originalURL string) (release.ScriptLockRecord, error)
	LockAllSubscriptionScripts(ctx context.Context, id string) ([]release.ScriptLockRecord, error)
	UnlockSubscriptionScript(ctx context.Context, id, lockID string) error
	CreatePreview(ctx context.Context, id string) (release.SubscriptionPreview, error)
	PublishRelease(ctx context.Context, id string, req release.PublishRequest) (release.PublishResponse, error)
	ListReleases(ctx context.Context, id string, limit, offset int) ([]release.ReleaseRecord, int, error)
	TogglePinRelease(ctx context.Context, id, releaseID string) (release.ReleaseRecord, error)
	RollbackSubscription(ctx context.Context, id, releaseID string) (release.RollbackResponse, error)
	DownloadSubscription(ctx context.Context, token, slug string) (release.DownloadResult, error)

	// Policies
	GetPolicies(ctx context.Context) ([]string, error)
	UpdatePolicies(ctx context.Context, policies []string) ([]string, error)

	// Tokens
	ListTokens(ctx context.Context) ([]auth.TokenRecord, error)
	CreateToken(ctx context.Context, name string, scopes []string, expiresInDays *int) (CreateTokenResult, error)
	RevokeToken(ctx context.Context, id string) (auth.TokenRecord, error)

	// Notifications
	GetNotificationConfig(ctx context.Context) (release.NotificationConfigView, error)
	UpdateNotificationConfig(ctx context.Context, req release.UpdateNotificationConfigRequest) (release.NotificationConfigView, error)
	TestNotification(ctx context.Context) ([]notify.ChannelResult, error)

	// Unattended
	GetUnattendedStatus(ctx context.Context) (unattended.Status, error)
	SetUnattendedEnabled(ctx context.Context, enabled bool) (unattended.Status, error)
	ListUnattendedRuns(ctx context.Context, limit int) ([]unattended.Run, error)
	TriggerUnattendedRun(ctx context.Context) (unattended.Run, error)
	GetUnattendedRun(ctx context.Context, id string) (UnattendedRunDetail, error)

	// Audit
	ListAuditEvents(ctx context.Context, filter release.AuditFilter) ([]release.AuditEventRecord, int, error)

	// Generic raw HTTP escape hatch (HTTP mode only)
	RawRequest(ctx context.Context, req RawAPIRequest) (RawAPIResponse, error)
}
