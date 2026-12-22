package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"modora.local/server/internal/auditctx"
	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/surge"
	"modora.local/server/internal/unattended"
	"modora.local/server/internal/webui"
	"modora.local/server/migrations"
)

// DirectOptions configures DirectBackend for local SQLite execution.
type DirectOptions struct {
	DBPath            string
	KeyFile           string
	PublicURL         string
	RetainReleases    int
	CheckInterval     time.Duration
	UnattendedEnabled bool
	Token             string
	Actor             string
	Fetcher           fetch.Fetcher
	Notifier          notify.Sender
}

// DirectBackend executes commands directly against local SQLite + internal services.
// If Token is provided, it verifies the token and enforces scoped permissions just like HTTP/MCP.
// If Token is empty, it runs as a local operator with direct DB+keyfile access.
type DirectBackend struct {
	dbPath     string
	keyFile    string
	store      *store.Store
	box        *secret.Box
	authSvc    *auth.Service
	releaseSvc *release.Service
	unattSvc   *unattended.Service
	actor      string
	scoped     bool
	scopes     map[auth.Scope]bool
}

// NewDirectBackend opens SQLite, runs migrations, verifies the encryption key canary,
// and prepares auth, release, and unattended services.
func NewDirectBackend(ctx context.Context, opts DirectOptions) (*DirectBackend, error) {
	if strings.TrimSpace(opts.DBPath) == "" {
		return nil, usageError("MODORA_DB or --db must not be empty")
	}
	if strings.TrimSpace(opts.KeyFile) == "" {
		return nil, usageError("MODORA_KEY_FILE or --key-file is required in --direct mode to prevent ephemeral-key data loss")
	}
	ks := auth.ValidateKeyFile(opts.KeyFile)
	if !ks.Valid {
		return nil, &CLIError{
			Code:     "INVALID_KEY_FILE",
			Message:  fmt.Sprintf("invalid MODORA_KEY_FILE %q: %s", opts.KeyFile, ks.Error),
			ExitCode: ExitError,
		}
	}
	box, err := secret.Load(opts.KeyFile)
	if err != nil {
		return nil, &CLIError{Code: "KEY_LOAD_ERROR", Message: "load encryption key: " + err.Error(), ExitCode: ExitError}
	}

	st, err := store.Open(opts.DBPath)
	if err != nil {
		return nil, &CLIError{Code: "DB_OPEN_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		_ = st.Close()
		return nil, &CLIError{Code: "DB_MIGRATE_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if err := st.VerifyOrInitKeyCanary(ctx, box, opts.KeyFile != ""); err != nil {
		_ = st.Close()
		return nil, &CLIError{Code: "KEY_MISMATCH", Message: "verify encryption key against database: " + err.Error(), ExitCode: ExitError}
	}

	authSvc := auth.NewService(st.DB(), time.Now)
	actor := strings.TrimSpace(opts.Actor)
	if actor == "" {
		actor = "cli"
	}
	scoped := false
	scopes := map[auth.Scope]bool{}

	if rawTok := strings.TrimSpace(opts.Token); rawTok != "" {
		info, ok, err := authSvc.VerifyAPIToken(ctx, rawTok)
		if err != nil {
			_ = st.Close()
			return nil, &CLIError{Code: "TOKEN_VERIFY_ERROR", Message: err.Error(), ExitCode: ExitError}
		}
		if !ok {
			_ = st.Close()
			return nil, authError("UNAUTHENTICATED", "invalid, expired, or revoked API token")
		}
		scoped = true
		for _, s := range info.Scopes {
			scopes[auth.Scope(s)] = true
		}
		if info.Name != "" {
			actor = info.Name
		}
	}

	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = fetch.NewClient()
	}
	releaseSvc := release.NewService(st.DB(), box, fetcher, release.Options{
		PublicURL:      opts.PublicURL,
		RetainReleases: opts.RetainReleases,
		CheckInterval:  opts.CheckInterval,
		Clock:          time.Now,
		Notifier:       opts.Notifier,
	})

	unattRepo := unattended.NewRepository(st.DB())
	if _, err := unattRepo.EnsureMode(ctx, opts.UnattendedEnabled, time.Now().UTC()); err != nil {
		_ = st.Close()
		return nil, &CLIError{Code: "UNATTENDED_INIT_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	unattSvc := unattended.NewService(unattRepo, unattended.Options{Interval: opts.CheckInterval})
	if err := unattSvc.RegisterRunner(releaseSvc.SourceRefreshRunner()); err != nil {
		_ = st.Close()
		return nil, &CLIError{Code: "UNATTENDED_INIT_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if err := unattSvc.RegisterRunner(releaseSvc.AutoPublishRunner()); err != nil {
		_ = st.Close()
		return nil, &CLIError{Code: "UNATTENDED_INIT_ERROR", Message: err.Error(), ExitCode: ExitError}
	}

	return &DirectBackend{
		dbPath:     opts.DBPath,
		keyFile:    opts.KeyFile,
		store:      st,
		box:        box,
		authSvc:    authSvc,
		releaseSvc: releaseSvc,
		unattSvc:   unattSvc,
		actor:      actor,
		scoped:     scoped,
		scopes:     scopes,
	}, nil
}

func (b *DirectBackend) Close() error {
	if b.releaseSvc != nil {
		b.releaseSvc.WaitNotifications(2 * time.Second)
	}
	if b.store != nil {
		return b.store.Close()
	}
	return nil
}

func (b *DirectBackend) Mode() string   { return "direct" }
func (b *DirectBackend) Target() string { return b.dbPath }

func (b *DirectBackend) withAuditCtx(ctx context.Context) context.Context {
	if auditctx.RequestID(ctx) != "" {
		return ctx
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return auditctx.WithRequestID(ctx, "cli-"+hex.EncodeToString(raw[:]))
}

func (b *DirectBackend) requireScope(scope auth.Scope) error {
	if !b.scoped {
		return nil
	}
	if !b.scopes[scope] {
		return forbiddenError("API token is missing required scope: " + string(scope))
	}
	return nil
}

func (b *DirectBackend) requireAllScopes(scopes ...auth.Scope) error {
	for _, s := range scopes {
		if err := b.requireScope(s); err != nil {
			return err
		}
	}
	return nil
}

func validateDirectPagination(limit, offset, maxLimit int) error {
	if limit < 0 || limit > maxLimit {
		return usageError("limit must be an integer between 1 and %d", maxLimit)
	}
	if offset < 0 {
		return usageError("offset must be a non-negative integer")
	}
	return nil
}

func (b *DirectBackend) Status(ctx context.Context) (StatusResult, error) {
	checks := map[string]any{}
	ready := true

	if err := b.store.Ping(ctx); err != nil {
		checks["database"] = "unavailable"
		ready = false
	} else {
		checks["database"] = "ok"
		ver, err := b.store.SchemaVersion(ctx)
		if err != nil || ver == "" {
			checks["migrations"] = "pending"
			ready = false
		} else {
			checks["migrations"] = ver
		}
	}

	ks := auth.ValidateKeyFile(b.keyFile)
	if ks.Valid && b.box != nil {
		if err := b.store.VerifyKeyCanary(ctx, b.box); err != nil {
			ks = auth.KeyStatus{Configured: b.keyFile != "", Valid: false, Error: err.Error()}
		}
	}
	checks["key"] = ks
	if !ks.Valid {
		ready = false
	}

	meta, _ := b.Meta(ctx)
	state := "ready"
	if !ready {
		state = "not_ready"
	}
	return StatusResult{
		Mode:   b.Mode(),
		Target: b.Target(),
		Health: map[string]any{"status": "ok"},
		Ready:  map[string]any{"status": state, "checks": checks},
		Meta:   &meta,
		OK:     ready,
	}, nil
}

func (b *DirectBackend) Meta(ctx context.Context) (MetaInfo, error) {
	build := config.CurrentBuildInfo()
	schemaVer, _ := b.store.SchemaVersion(ctx)
	_, embedded := webui.Assets()
	return MetaInfo{
		Name:          "Modora",
		Version:       build.Version,
		Commit:        build.Commit,
		BuildTime:     build.BuildTime,
		SchemaVersion: schemaVer,
		WebUIEmbedded: embedded,
	}, nil
}

func (b *DirectBackend) ListModules(ctx context.Context, filter release.ModuleFilter) ([]release.ModuleInstance, int, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, 0, err
	}
	if err := validateDirectPagination(filter.Limit, filter.Offset, 200); err != nil {
		return nil, 0, err
	}
	items, total, err := b.releaseSvc.ListModulesFiltered(b.withAuditCtx(ctx), filter)
	return items, total, wrapReleaseError(err)
}

func (b *DirectBackend) GetModule(ctx context.Context, id string) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.GetModule(b.withAuditCtx(ctx), id)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) ImportTextModule(ctx context.Context, req release.ImportTextRequest) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.ImportText(b.withAuditCtx(ctx), b.actor, req)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) BatchImportURLs(ctx context.Context, urls []string) ([]release.BatchImportLineResult, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return nil, err
	}
	return b.releaseSvc.BatchImportURLs(b.withAuditCtx(ctx), b.actor, urls), nil
}

func (b *DirectBackend) CloneModule(ctx context.Context, sourceModuleID, alias string) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.DuplicateModule(b.withAuditCtx(ctx), b.actor, sourceModuleID, alias)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) UpdateModule(ctx context.Context, id string, alias *string, enabled *bool) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.UpdateModule(b.withAuditCtx(ctx), b.actor, id, alias, enabled)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) ArchiveModule(ctx context.Context, id string) error {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return err
	}
	return wrapReleaseError(b.releaseSvc.ArchiveModule(b.withAuditCtx(ctx), b.actor, id))
}

func (b *DirectBackend) CheckAllModuleUpdates(ctx context.Context) (release.CheckAllResult, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.CheckAllResult{}, err
	}
	res, err := b.releaseSvc.CheckAllUpdates(b.withAuditCtx(ctx), b.actor)
	return res, wrapReleaseError(err)
}

func (b *DirectBackend) CheckModuleUpdate(ctx context.Context, id string) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.CheckModuleUpdate(b.withAuditCtx(ctx), b.actor, id)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) AcceptModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.AcceptModuleCandidate(b.withAuditCtx(ctx), b.actor, id)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) DismissModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ModuleInstance{}, err
	}
	item, err := b.releaseSvc.DismissModuleCandidate(b.withAuditCtx(ctx), b.actor, id)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) GetModuleArguments(ctx context.Context, id string) ([]release.ArgumentView, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, err
	}
	views, err := b.releaseSvc.GetModuleArguments(b.withAuditCtx(ctx), id)
	return views, wrapReleaseError(err)
}

func (b *DirectBackend) PatchModuleArguments(ctx context.Context, id string, req release.PatchArgumentsRequest) (release.PatchArgumentsResponse, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.PatchArgumentsResponse{}, err
	}
	if req.Set == nil {
		req.Set = map[string]string{}
	}
	if req.Unset == nil {
		req.Unset = []string{}
	}
	resp, err := b.releaseSvc.PatchModuleArguments(b.withAuditCtx(ctx), b.actor, id, req)
	return resp, wrapReleaseError(err)
}

func (b *DirectBackend) ListSubscriptions(ctx context.Context, filter release.SubscriptionFilter) ([]release.Subscription, int, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, 0, err
	}
	items, total, err := b.releaseSvc.ListSubscriptionsFiltered(b.withAuditCtx(ctx), filter)
	return items, total, wrapReleaseError(err)
}

func (b *DirectBackend) GetSubscription(ctx context.Context, id string) (release.Subscription, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return release.Subscription{}, err
	}
	item, err := b.releaseSvc.GetSubscription(b.withAuditCtx(ctx), id)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) CreateSubscription(ctx context.Context, in CreateSubscriptionInput) (release.CreateSubscriptionResponse, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.CreateSubscriptionResponse{}, err
	}
	resp, err := b.releaseSvc.CreateSubscription(b.withAuditCtx(ctx), b.actor, in.Name, in.Slug, in.Platform, in.CoreVersion, in.AutoPublishPolicy)
	return resp, wrapReleaseError(err)
}

func (b *DirectBackend) UpdateSubscription(ctx context.Context, id string, in UpdateSubscriptionInput) (release.Subscription, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.Subscription{}, err
	}
	if in.AutoPublishPolicy != nil && *in.AutoPublishPolicy == "safe" {
		if err := b.requireScope(auth.ScopePublish); err != nil {
			return release.Subscription{}, err
		}
	}
	item, err := b.releaseSvc.UpdateSubscription(b.withAuditCtx(ctx), b.actor, id, in.Name, in.Platform, in.CoreVersion, in.AutoPublishPolicy)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) RotateSubscriptionToken(ctx context.Context, id string) (release.RotateTokenResponse, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return release.RotateTokenResponse{}, err
	}
	resp, err := b.releaseSvc.RotateSubscriptionToken(b.withAuditCtx(ctx), b.actor, id)
	return resp, wrapReleaseError(err)
}

func (b *DirectBackend) UpdateSubscriptionMembers(ctx context.Context, id string, members []release.SubscriptionMember, ifMatch int) (release.Subscription, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.Subscription{}, err
	}
	if members == nil {
		members = []release.SubscriptionMember{}
	}
	item, err := b.releaseSvc.UpdateSubscriptionMembers(b.withAuditCtx(ctx), b.actor, id, members, ifMatch)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) UpdateSubscriptionOverrides(ctx context.Context, id string, overrides []surge.OverrideRule, ifMatch int) (release.Subscription, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.Subscription{}, err
	}
	if overrides == nil {
		overrides = []surge.OverrideRule{}
	}
	item, err := b.releaseSvc.UpdateSubscriptionOverrides(b.withAuditCtx(ctx), b.actor, id, overrides, ifMatch)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) ListSubscriptionScripts(ctx context.Context, id string) ([]release.SubscriptionScriptView, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, err
	}
	items, err := b.releaseSvc.ListSubscriptionScripts(b.withAuditCtx(ctx), id)
	return items, wrapReleaseError(err)
}

func (b *DirectBackend) LockSubscriptionScript(ctx context.Context, id, scriptName, originalURL string) (release.ScriptLockRecord, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.ScriptLockRecord{}, err
	}
	rec, err := b.releaseSvc.LockSubscriptionScript(b.withAuditCtx(ctx), b.actor, id, scriptName, originalURL)
	return rec, wrapReleaseError(err)
}

func (b *DirectBackend) LockAllSubscriptionScripts(ctx context.Context, id string) ([]release.ScriptLockRecord, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return nil, err
	}
	locks, err := b.releaseSvc.LockAllSubscriptionScripts(b.withAuditCtx(ctx), b.actor, id)
	return locks, wrapReleaseError(err)
}

func (b *DirectBackend) UnlockSubscriptionScript(ctx context.Context, id, lockID string) error {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return err
	}
	return wrapReleaseError(b.releaseSvc.UnlockSubscriptionScript(b.withAuditCtx(ctx), b.actor, id, lockID))
}

func (b *DirectBackend) CreatePreview(ctx context.Context, id string) (release.SubscriptionPreview, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return release.SubscriptionPreview{}, err
	}
	preview, err := b.releaseSvc.CreatePreview(b.withAuditCtx(ctx), b.actor, id)
	return preview, wrapReleaseError(err)
}

func (b *DirectBackend) PublishRelease(ctx context.Context, id string, req release.PublishRequest) (release.PublishResponse, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return release.PublishResponse{}, err
	}
	resp, err := b.releaseSvc.PublishRelease(b.withAuditCtx(ctx), b.actor, id, req)
	return resp, wrapReleaseError(err)
}

func (b *DirectBackend) ListReleases(ctx context.Context, id string, limit, offset int) ([]release.ReleaseRecord, int, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, 0, err
	}
	if err := validateDirectPagination(limit, offset, 200); err != nil {
		return nil, 0, err
	}
	items, total, err := b.releaseSvc.ListReleasesPaged(b.withAuditCtx(ctx), id, limit, offset)
	return items, total, wrapReleaseError(err)
}

func (b *DirectBackend) TogglePinRelease(ctx context.Context, id, releaseID string) (release.ReleaseRecord, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return release.ReleaseRecord{}, err
	}
	item, err := b.releaseSvc.TogglePinRelease(b.withAuditCtx(ctx), b.actor, id, releaseID)
	return item, wrapReleaseError(err)
}

func (b *DirectBackend) RollbackSubscription(ctx context.Context, id, releaseID string) (release.RollbackResponse, error) {
	if err := b.requireScope(auth.ScopeRollback); err != nil {
		return release.RollbackResponse{}, err
	}
	resp, err := b.releaseSvc.RollbackSubscription(b.withAuditCtx(ctx), b.actor, id, releaseID)
	return resp, wrapReleaseError(err)
}

func (b *DirectBackend) DownloadSubscription(ctx context.Context, token, slug string) (release.DownloadResult, error) {
	res, err := b.releaseSvc.DownloadByToken(b.withAuditCtx(ctx), token, slug, "")
	return res, wrapReleaseError(err)
}

func (b *DirectBackend) GetPolicies(ctx context.Context) ([]string, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, err
	}
	policies, err := b.releaseSvc.GetPolicyAllowlist(b.withAuditCtx(ctx))
	return policies, wrapReleaseError(err)
}

func (b *DirectBackend) UpdatePolicies(ctx context.Context, policies []string) ([]string, error) {
	if err := b.requireScope(auth.ScopeWriteDraft); err != nil {
		return nil, err
	}
	if policies == nil {
		policies = []string{}
	}
	out, err := b.releaseSvc.UpdatePolicyAllowlist(b.withAuditCtx(ctx), b.actor, policies)
	return out, wrapReleaseError(err)
}

func (b *DirectBackend) ListTokens(ctx context.Context) ([]auth.TokenRecord, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, err
	}
	records, err := b.authSvc.ListAPITokens(b.withAuditCtx(ctx))
	if err != nil {
		return nil, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return records, nil
}

func (b *DirectBackend) CreateToken(ctx context.Context, name string, scopes []string, expiresInDays *int) (CreateTokenResult, error) {
	if err := b.requireAllScopes(auth.ScopeRead, auth.ScopeWriteDraft, auth.ScopePublish, auth.ScopeRollback); err != nil {
		return CreateTokenResult{}, err
	}
	if b.scoped {
		for _, s := range scopes {
			if !b.scopes[auth.Scope(strings.TrimSpace(s))] {
				return CreateTokenResult{}, forbiddenError("API token cannot grant scope it does not possess: " + strings.TrimSpace(s))
			}
		}
	}
	rec, rawSecret, err := b.authSvc.CreateAPIToken(b.withAuditCtx(ctx), b.actor, name, scopes, expiresInDays)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidTokenName) || errors.Is(err, auth.ErrInvalidTokenScopes) || errors.Is(err, auth.ErrInvalidTokenExpiry) {
			return CreateTokenResult{}, &CLIError{
				Code:     "INVALID_TOKEN_REQUEST",
				Message:  err.Error(),
				Status:   http.StatusBadRequest,
				ExitCode: ExitUsage,
			}
		}
		return CreateTokenResult{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return CreateTokenResult{Token: rec, OneTimeSecret: rawSecret}, nil
}

func (b *DirectBackend) RevokeToken(ctx context.Context, id string) (auth.TokenRecord, error) {
	if err := b.requireAllScopes(auth.ScopeRead, auth.ScopeWriteDraft, auth.ScopePublish, auth.ScopeRollback); err != nil {
		return auth.TokenRecord{}, err
	}
	rec, err := b.authSvc.RevokeAPIToken(b.withAuditCtx(ctx), b.actor, id)
	if err != nil {
		if errors.Is(err, auth.ErrTokenNotFound) {
			return auth.TokenRecord{}, &CLIError{
				Code:     "TOKEN_NOT_FOUND",
				Message:  "未找到指定 API 令牌",
				Status:   http.StatusNotFound,
				ExitCode: ExitNotFound,
			}
		}
		return auth.TokenRecord{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return rec, nil
}

func (b *DirectBackend) GetNotificationConfig(ctx context.Context) (release.NotificationConfigView, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return release.NotificationConfigView{}, err
	}
	view, err := b.releaseSvc.GetNotificationConfig(b.withAuditCtx(ctx))
	return view, wrapReleaseError(err)
}

func (b *DirectBackend) UpdateNotificationConfig(ctx context.Context, req release.UpdateNotificationConfigRequest) (release.NotificationConfigView, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return release.NotificationConfigView{}, err
	}
	view, err := b.releaseSvc.UpdateNotificationConfig(b.withAuditCtx(ctx), b.actor, req)
	return view, wrapReleaseError(err)
}

func (b *DirectBackend) TestNotification(ctx context.Context) ([]notify.ChannelResult, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return nil, err
	}
	res, err := b.releaseSvc.TestNotification(b.withAuditCtx(ctx), b.actor)
	return res, wrapReleaseError(err)
}

func (b *DirectBackend) GetUnattendedStatus(ctx context.Context) (unattended.Status, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return unattended.Status{}, err
	}
	st, err := b.unattSvc.Status(b.withAuditCtx(ctx))
	if err != nil {
		return unattended.Status{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return st, nil
}

func (b *DirectBackend) SetUnattendedEnabled(ctx context.Context, enabled bool) (unattended.Status, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return unattended.Status{}, err
	}
	st, err := b.unattSvc.SetEnabled(b.withAuditCtx(ctx), enabled, b.actor)
	if err != nil {
		return unattended.Status{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return st, nil
}

func (b *DirectBackend) ListUnattendedRuns(ctx context.Context, limit int) ([]unattended.Run, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, usageError("limit must be an integer between 1 and 100")
	}
	runs, err := b.unattSvc.ListRuns(b.withAuditCtx(ctx), limit)
	if err != nil {
		return nil, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if runs == nil {
		runs = []unattended.Run{}
	}
	return runs, nil
}

func (b *DirectBackend) TriggerUnattendedRun(ctx context.Context) (unattended.Run, error) {
	if err := b.requireScope(auth.ScopePublish); err != nil {
		return unattended.Run{}, err
	}
	run, err := b.unattSvc.RunOnce(b.withAuditCtx(ctx), unattended.TriggerManual)
	if err != nil {
		switch {
		case errors.Is(err, unattended.ErrDisabled):
			return unattended.Run{}, &CLIError{
				Code:     "UNATTENDED_DISABLED",
				Message:  "enable unattended mode before starting a manual run",
				Status:   http.StatusConflict,
				ExitCode: ExitConflict,
			}
		case errors.Is(err, unattended.ErrAlreadyRunning):
			return unattended.Run{}, &CLIError{
				Code:     "UNATTENDED_RUN_IN_PROGRESS",
				Message:  "an unattended run is already in progress",
				Status:   http.StatusConflict,
				ExitCode: ExitConflict,
			}
		default:
			return unattended.Run{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
		}
	}
	return run, nil
}

func (b *DirectBackend) GetUnattendedRun(ctx context.Context, id string) (UnattendedRunDetail, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return UnattendedRunDetail{}, err
	}
	run, decisions, err := b.unattSvc.GetRun(b.withAuditCtx(ctx), id)
	if err != nil {
		if errors.Is(err, unattended.ErrRunNotFound) {
			return UnattendedRunDetail{}, &CLIError{
				Code:     "RUN_NOT_FOUND",
				Message:  "unattended run not found",
				Status:   http.StatusNotFound,
				ExitCode: ExitNotFound,
			}
		}
		return UnattendedRunDetail{}, &CLIError{Code: "INTERNAL_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if decisions == nil {
		decisions = []unattended.Decision{}
	}
	return UnattendedRunDetail{Run: run, Decisions: decisions}, nil
}

func (b *DirectBackend) ListAuditEvents(ctx context.Context, filter release.AuditFilter) ([]release.AuditEventRecord, int, error) {
	if err := b.requireScope(auth.ScopeRead); err != nil {
		return nil, 0, err
	}
	if err := validateDirectPagination(filter.Limit, filter.Offset, 200); err != nil {
		return nil, 0, err
	}
	events, total, err := b.releaseSvc.ListAuditEventsFiltered(b.withAuditCtx(ctx), filter)
	return events, total, wrapReleaseError(err)
}

func (b *DirectBackend) RawRequest(_ context.Context, _ RawAPIRequest) (RawAPIResponse, error) {
	return RawAPIResponse{}, usageError("'modora api' requires HTTP mode (do not pass --direct; set --url or MODORA_URL)")
}

// Compile-time check that DirectBackend implements Backend.
var _ Backend = (*DirectBackend)(nil)
