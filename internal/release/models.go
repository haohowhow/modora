// Package release coordinates deterministic previews, diffs, atomic publishing,
// rollback, module/source persistence, and subscription management.
package release

import "modora.local/server/internal/surge"

// ArgumentDef describes a declared module argument for API responses/storage.
type ArgumentDef struct {
	Name               string  `json:"name"`
	DefaultValue       *string `json:"defaultValue,omitempty"`
	HasDefault         bool    `json:"hasDefault"`
	ReferencedLines    []int   `json:"referencedLines"`
	Required           bool    `json:"required"`
	SuggestedSensitive bool    `json:"suggestedSensitive,omitempty"`
}

// CandidateUpdate describes a pending upstream version for an instance source.
type CandidateUpdate struct {
	VersionID  string   `json:"versionId"`
	SHA256     string   `json:"sha256"`
	RawContent string   `json:"rawContent"`
	DetectedAt string   `json:"detectedAt"`
	RiskFlags  []string `json:"riskFlags"`
	Summary    string   `json:"summary"`
}

// ModuleInstance is the API representation of an imported module instance.
type ModuleInstance struct {
	ID              string            `json:"id"`
	SourceID        string            `json:"sourceId"`
	Kind            string            `json:"kind"`
	SourceLabel     string            `json:"sourceLabel"`
	MaskedURL       string            `json:"maskedUrl,omitempty"`
	UpstreamName    string            `json:"upstreamName"`
	UpstreamDesc    string            `json:"upstreamDesc"`
	ArgumentsDesc   string            `json:"argumentsDesc"`
	System          string            `json:"system,omitempty"`
	Requirement     string            `json:"requirement,omitempty"`
	Alias           string            `json:"alias"`
	Enabled         bool              `json:"enabled"`
	Revision        int               `json:"revision"`
	SHA256          string            `json:"sha256"`
	RawContent      string            `json:"rawContent"`
	ArgumentDefs    []ArgumentDef     `json:"argumentDefs"`
	CustomValues    map[string]string `json:"customValues"`
	SensitiveArgs   []string          `json:"sensitiveArgs"`
	CheckedAt       string            `json:"checkedAt"`
	UpdatedAt       string            `json:"updatedAt"`
	CandidateUpdate *CandidateUpdate  `json:"candidateUpdate,omitempty"`
	ArchivedAt      string            `json:"archivedAt,omitempty"`
}

// ArgumentView exposes an argument definition together with effective values.
type ArgumentView struct {
	Name            string  `json:"name"`
	DefaultValue    *string `json:"defaultValue,omitempty"`
	HasDefault      bool    `json:"hasDefault"`
	CustomValue     *string `json:"customValue,omitempty"`
	HasCustomValue  bool    `json:"hasCustomValue"`
	EffectiveValue  *string `json:"effectiveValue,omitempty"`
	Source          string  `json:"source"`
	IsSensitive     bool    `json:"isSensitive"`
	ReferencedLines []int   `json:"referencedLines"`
	Required        bool    `json:"required"`
}

// SubscriptionMember links a module instance into a subscription.
type SubscriptionMember struct {
	InstanceID string            `json:"instanceId"`
	Position   int               `json:"position"`
	Enabled    bool              `json:"enabled"`
	Overrides  map[string]string `json:"overrides"`
}

// Subscription is the API representation of a user subscription.
type Subscription struct {
	ID                  string               `json:"id"`
	Slug                string               `json:"slug"`
	Name                string               `json:"name"`
	Platform            string               `json:"platform"`
	CoreVersion         string               `json:"coreVersion"`
	DraftRevision       int                  `json:"draftRevision"`
	ActiveReleaseID     *string              `json:"activeReleaseId"`
	AutoPublishPolicy   string               `json:"autoPublishPolicy"`
	TokenMask           string               `json:"tokenMask"`
	DownloadURLPreview  string               `json:"downloadUrlPreview"`
	Members             []SubscriptionMember `json:"members"`
	Overrides           []surge.OverrideRule `json:"overrides"`
	LastUpstreamCheckAt string               `json:"lastUpstreamCheckAt"`
	LastPublishedAt     *string              `json:"lastPublishedAt"`
	LastDownloadedAt    *string              `json:"lastDownloadedAt"`
	HasPendingDraft     bool                 `json:"hasPendingDraft"`
	ManualDraft         bool                 `json:"manualDraft"`
	BlockingErrorCount  int                  `json:"blockingErrorCount"`
	CreatedAt           string               `json:"createdAt"`
	UpdatedAt           string               `json:"updatedAt"`
}

// DiagnosticItem is the API representation of a compiler diagnostic.
type DiagnosticItem struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	Severity      string `json:"severity"`
	InstanceID    string `json:"instanceId,omitempty"`
	InstanceAlias string `json:"instanceAlias,omitempty"`
	Section       string `json:"section,omitempty"`
	Line          int    `json:"line,omitempty"`
	Message       string `json:"message"`
	Suggestion    string `json:"suggestion"`
	Related       string `json:"related,omitempty"`
}

// RiskItem is the API representation of a publish risk.
type RiskItem struct {
	ID            string `json:"id"`
	Code          string `json:"code"`
	Title         string `json:"title"`
	Detail        string `json:"detail"`
	InstanceAlias string `json:"instanceAlias,omitempty"`
}

// DiffLine is one line in a unified-style diff.
type DiffLine struct {
	Type    string `json:"type"`
	OldLine *int   `json:"oldLine,omitempty"`
	NewLine *int   `json:"newLine,omitempty"`
	Text    string `json:"text"`
}

// ChangedArgument captures an argument value difference between active and candidate.
type ChangedArgument struct {
	InstanceAlias string  `json:"instanceAlias"`
	ArgName       string  `json:"argName"`
	From          *string `json:"from,omitempty"`
	To            *string `json:"to,omitempty"`
}

// PreviewChangeSummary summarizes structural changes between active and preview artifacts.
type PreviewChangeSummary struct {
	AddedRules           []string          `json:"addedRules"`
	RemovedRules         []string          `json:"removedRules"`
	AddedMitmHostnames   []string          `json:"addedMitmHostnames"`
	RemovedMitmHostnames []string          `json:"removedMitmHostnames"`
	AddedScripts         []string          `json:"addedScripts"`
	RemovedScripts       []string          `json:"removedScripts"`
	CronScripts          []string          `json:"cronScripts"`
	ChangedArguments     []ChangedArgument `json:"changedArguments"`
}

// SubscriptionPreview is the API representation of a stored preview.
type SubscriptionPreview struct {
	ID                  string               `json:"id"`
	SubscriptionID      string               `json:"subscriptionId"`
	DraftRevision       int                  `json:"draftRevision"`
	InputDigest         string               `json:"inputDigest"`
	ArtifactDigest      string               `json:"artifactDigest"`
	Artifact            string               `json:"artifact"`
	DiffLines           []DiffLine           `json:"diffLines"`
	ChangeSummary       PreviewChangeSummary `json:"changeSummary"`
	Diagnostics         []DiagnosticItem     `json:"diagnostics"`
	Risks               []RiskItem           `json:"risks"`
	OverrideHits        []surge.OverrideHit  `json:"overrideHits"`
	UnchangedFromActive bool                 `json:"unchangedFromActive"`
	Blocked             bool                 `json:"blocked"`
	ExpiresAt           string               `json:"expiresAt"`
	CreatedAt           string               `json:"createdAt"`
}

// ReleaseInputSnapshotItem pins one module's effective inputs at release time.
type ReleaseInputSnapshotItem struct {
	InstanceID    string            `json:"instanceId"`
	Alias         string            `json:"alias"`
	SourceSha256  string            `json:"sourceSha256"`
	Enabled       bool              `json:"enabled"`
	EffectiveArgs map[string]string `json:"effectiveArgs"`
}

// ReleaseRecord is an immutable compiled release stored for a subscription.
type ReleaseRecord struct {
	ID                    string                     `json:"id"`
	SubscriptionID        string                     `json:"subscriptionId"`
	Seq                   int                        `json:"seq"`
	SHA256                string                     `json:"sha256"`
	Artifact              string                     `json:"artifact"`
	InputSnapshot         []ReleaseInputSnapshotItem `json:"inputSnapshot"`
	Pinned                bool                       `json:"pinned"`
	CreatedBy             string                     `json:"createdBy"`
	RollbackFromReleaseID *string                    `json:"rollbackFromReleaseId,omitempty"`
	RollbackFromSeq       *int                       `json:"rollbackFromSeq,omitempty"`
	CreatedAt             string                     `json:"createdAt"`
}

// BatchImportLineResult is one line result from batch URL import.
type BatchImportLineResult struct {
	ID           string `json:"id"`
	Input        string `json:"input"`
	Status       string `json:"status"`
	InstanceID   string `json:"instanceId,omitempty"`
	Alias        string `json:"alias,omitempty"`
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// AuditEventRecord is the API representation of an audit event.
type AuditEventRecord struct {
	ID          string `json:"id"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	TargetType  string `json:"targetType"`
	TargetID    string `json:"targetId"`
	TargetLabel string `json:"targetLabel"`
	Outcome     string `json:"outcome"`
	RequestID   string `json:"requestId"`
	Detail      string `json:"detail"`
	CreatedAt   string `json:"createdAt"`
}

// ImpactedSubscription describes a subscription affected by a module change.
type ImpactedSubscription struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// PatchArgumentsResponse is returned after updating instance arguments.
type PatchArgumentsResponse struct {
	Module                ModuleInstance         `json:"module"`
	ImpactedSubscriptions []ImpactedSubscription `json:"impactedSubscriptions"`
}

// CreateSubscriptionResponse includes the one-time raw download URL.
type CreateSubscriptionResponse struct {
	Subscription       Subscription `json:"subscription"`
	OneTimeDownloadURL string       `json:"oneTimeDownloadUrl"`
}

// RotateTokenResponse is returned when a subscription download token is rotated.
type RotateTokenResponse struct {
	Subscription       Subscription `json:"subscription"`
	OneTimeDownloadURL string       `json:"oneTimeDownloadUrl"`
}

// PublishResponse is returned by release publishing.
type PublishResponse struct {
	Subscription     Subscription   `json:"subscription"`
	Release          *ReleaseRecord `json:"release"`
	SkippedDuplicate bool           `json:"skippedDuplicate"`
}

// RollbackResponse is returned by subscription rollback.
type RollbackResponse struct {
	Subscription Subscription  `json:"subscription"`
	Release      ReleaseRecord `json:"release"`
}

// DownloadResult holds a subscription artifact download response.
type DownloadResult struct {
	NotModified bool
	Artifact    []byte
	ETag        string
	SHA256      string
}

// PublishRequest carries preview confirmation data for release publishing.
type PublishRequest struct {
	PreviewID              string   `json:"previewId"`
	ExpectedInputDigest    string   `json:"expectedInputDigest"`
	ExpectedArtifactDigest string   `json:"expectedArtifactDigest"`
	ConfirmedRiskIDs       []string `json:"confirmedRiskIds"`
	IdempotencyKey         string   `json:"idempotencyKey"`
}

// PatchArgumentsRequest carries instance argument updates.
type PatchArgumentsRequest struct {
	Set           map[string]string `json:"set"`
	Unset         []string          `json:"unset"`
	SensitiveArgs *[]string         `json:"sensitiveArgs"`
}

// ImportTextRequest carries text/file module import input.
type ImportTextRequest struct {
	Kind        string `json:"kind"`
	Alias       string `json:"alias"`
	SourceLabel string `json:"sourceLabel"`
	RawContent  string `json:"rawContent"`
}

// ScriptLockRecord describes a pinned external script snapshot for a subscription.
type ScriptLockRecord struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscriptionId"`
	ScriptName     string `json:"scriptName"`
	OriginalURL    string `json:"originalUrl"`
	SnapshotID     string `json:"snapshotId"`
	SHA256         string `json:"sha256"`
	PinnedURL      string `json:"pinnedUrl"`
	SizeBytes      int    `json:"sizeBytes"`
	LockedBy       string `json:"lockedBy"`
	LockedAt       string `json:"lockedAt"`
}

// SubscriptionScriptView joins a draft's script references with any active lock.
type SubscriptionScriptView struct {
	ScriptName    string `json:"scriptName"`
	OriginalURL   string `json:"originalUrl"`
	InstanceID    string `json:"instanceId"`
	InstanceAlias string `json:"instanceAlias"`
	Locked        bool   `json:"locked"`
	LockID        string `json:"lockId,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	PinnedURL     string `json:"pinnedUrl,omitempty"`
	SizeBytes     int    `json:"sizeBytes,omitempty"`
	LockedAt      string `json:"lockedAt,omitempty"`
}

// NotificationConfigView exposes notification settings with destination URLs masked.
type NotificationConfigView struct {
	Enabled           bool     `json:"enabled"`
	BarkURL           string   `json:"barkUrl"`
	BarkConfigured    bool     `json:"barkConfigured"`
	WebhookURL        string   `json:"webhookUrl"`
	WebhookConfigured bool     `json:"webhookConfigured"`
	Events            []string `json:"events"`
}

// UpdateNotificationConfigRequest updates encrypted notification settings.
type UpdateNotificationConfigRequest struct {
	Enabled    bool     `json:"enabled"`
	BarkURL    *string  `json:"barkUrl,omitempty"`
	WebhookURL *string  `json:"webhookUrl,omitempty"`
	Events     []string `json:"events"`
}
