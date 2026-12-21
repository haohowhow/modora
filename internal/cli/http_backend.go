package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/release"
	"modora.local/server/internal/surge"
	"modora.local/server/internal/unattended"
)

// HTTPBackend talks to a running `modora serve` instance over HTTP REST API.
type HTTPBackend struct {
	baseURL string
	token   string
	client  *http.Client
}

// NewHTTPBackend constructs an HTTPBackend targeting baseURL.
func NewHTTPBackend(baseURL, token string, timeout time.Duration) *HTTPBackend {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &HTTPBackend{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: timeout},
	}
}

func (b *HTTPBackend) Close() error   { return nil }
func (b *HTTPBackend) Mode() string   { return "http" }
func (b *HTTPBackend) Target() string { return b.baseURL }

type apiErrorEnvelope struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	RequestID string         `json:"request_id"`
	Details   map[string]any `json:"details"`
}

func (b *HTTPBackend) doJSON(ctx context.Context, method, reqPath string, requireAuth bool, extraHeaders map[string]string, body any, dst any) (http.Header, error) {
	if requireAuth && b.token == "" {
		return nil, authError("MISSING_API_TOKEN", "API token is required for HTTP mode; set --token or MODORA_API_TOKEN (or pass --direct for local DB access)")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, &CLIError{Code: "ENCODE_ERROR", Message: err.Error(), ExitCode: ExitError}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+reqPath, reader)
	if err != nil {
		return nil, &CLIError{Code: "REQUEST_BUILD_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, &CLIError{
			Code:     "CONNECTION_ERROR",
			Message:  fmt.Sprintf("cannot reach Modora server at %s: %v (start 'modora serve', set --url/MODORA_URL, or pass --direct for local DB mode)", b.baseURL, err),
			ExitCode: ExitError,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return resp.Header, &CLIError{Code: "READ_ERROR", Message: err.Error(), ExitCode: ExitError}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, parseHTTPError(resp.StatusCode, respBytes)
	}

	if dst != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			return resp.Header, &CLIError{
				Code:     "DECODE_ERROR",
				Message:  fmt.Sprintf("failed to decode server response: %v", err),
				Status:   resp.StatusCode,
				ExitCode: ExitError,
			}
		}
	}
	return resp.Header, nil
}

func parseHTTPError(status int, body []byte) *CLIError {
	var env apiErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && (env.Code != "" || env.Message != "") {
		code := env.Code
		if code == "" {
			code = fmt.Sprintf("HTTP_%d", status)
		}
		return &CLIError{
			Code:      code,
			Message:   env.Message,
			Status:    status,
			RequestID: env.RequestID,
			Details:   env.Details,
			ExitCode:  exitCodeForStatus(status),
		}
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &CLIError{
		Code:     fmt.Sprintf("HTTP_%d", status),
		Message:  msg,
		Status:   status,
		ExitCode: exitCodeForStatus(status),
	}
}

func parseTotalHeader(h http.Header, fallback int) int {
	if raw := strings.TrimSpace(h.Get("X-Total-Count")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			return n
		}
	}
	return fallback
}

func (b *HTTPBackend) Status(ctx context.Context) (StatusResult, error) {
	res := StatusResult{
		Mode:   b.Mode(),
		Target: b.Target(),
		Health: map[string]any{},
		Ready:  map[string]any{},
	}

	if _, err := b.doJSON(ctx, http.MethodGet, "/healthz", false, nil, nil, &res.Health); err != nil {
		return res, err
	}

	// /readyz may return 503 with structured checks payload when not ready.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+"/readyz", nil)
	if err != nil {
		return res, &CLIError{Code: "REQUEST_BUILD_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return res, &CLIError{Code: "CONNECTION_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	readyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	_ = resp.Body.Close()
	_ = json.Unmarshal(readyBytes, &res.Ready)
	readyOK := resp.StatusCode == http.StatusOK

	meta, err := b.Meta(ctx)
	if err == nil {
		res.Meta = &meta
	}
	res.OK = readyOK && res.Health["status"] == "ok"
	return res, nil
}

func (b *HTTPBackend) Meta(ctx context.Context) (MetaInfo, error) {
	var out MetaInfo
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/meta", false, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) ListModules(ctx context.Context, filter release.ModuleFilter) ([]release.ModuleInstance, int, error) {
	q := url.Values{}
	if filter.Query != "" {
		q.Set("q", filter.Query)
	}
	if filter.Kind != "" {
		q.Set("kind", filter.Kind)
	}
	if filter.Enabled != nil {
		q.Set("enabled", strconv.FormatBool(*filter.Enabled))
	}
	if filter.HasUpdate != nil {
		q.Set("has_update", strconv.FormatBool(*filter.HasUpdate))
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.Offset > 0 {
		q.Set("offset", strconv.Itoa(filter.Offset))
	}
	path := "/api/v1/modules"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var items []release.ModuleInstance
	h, err := b.doJSON(ctx, http.MethodGet, path, true, nil, nil, &items)
	if err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []release.ModuleInstance{}
	}
	return items, parseTotalHeader(h, len(items)), nil
}

func (b *HTTPBackend) GetModule(ctx context.Context, id string) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/modules/"+url.PathEscape(id), true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) ImportTextModule(ctx context.Context, req release.ImportTextRequest) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules", true, nil, req, &out)
	return out, err
}

func (b *HTTPBackend) BatchImportURLs(ctx context.Context, urls []string) ([]release.BatchImportLineResult, error) {
	var out []release.BatchImportLineResult
	payload := map[string]any{
		"mode": "batch_urls",
		"urls": urls,
	}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules", true, nil, payload, &out)
	if out == nil {
		out = []release.BatchImportLineResult{}
	}
	return out, err
}

func (b *HTTPBackend) CloneModule(ctx context.Context, sourceModuleID, alias string) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	payload := map[string]any{
		"mode":             "clone_source",
		"source_module_id": sourceModuleID,
		"alias":            alias,
	}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules", true, nil, payload, &out)
	return out, err
}

func (b *HTTPBackend) UpdateModule(ctx context.Context, id string, alias *string, enabled *bool) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	payload := map[string]any{}
	if alias != nil {
		payload["alias"] = *alias
	}
	if enabled != nil {
		payload["enabled"] = *enabled
	}
	_, err := b.doJSON(ctx, http.MethodPatch, "/api/v1/modules/"+url.PathEscape(id), true, nil, payload, &out)
	return out, err
}

func (b *HTTPBackend) ArchiveModule(ctx context.Context, id string) error {
	_, err := b.doJSON(ctx, http.MethodDelete, "/api/v1/modules/"+url.PathEscape(id), true, nil, nil, nil)
	return err
}

func (b *HTTPBackend) CheckAllModuleUpdates(ctx context.Context) (release.CheckAllResult, error) {
	var out release.CheckAllResult
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules/updates/check-all", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) CheckModuleUpdate(ctx context.Context, id string) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules/"+url.PathEscape(id)+"/updates", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) AcceptModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules/"+url.PathEscape(id)+"/updates/accept", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) DismissModuleCandidate(ctx context.Context, id string) (release.ModuleInstance, error) {
	var out release.ModuleInstance
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/modules/"+url.PathEscape(id)+"/updates/dismiss", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) GetModuleArguments(ctx context.Context, id string) ([]release.ArgumentView, error) {
	var out []release.ArgumentView
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/modules/"+url.PathEscape(id)+"/arguments", true, nil, nil, &out)
	if out == nil {
		out = []release.ArgumentView{}
	}
	return out, err
}

func (b *HTTPBackend) PatchModuleArguments(ctx context.Context, id string, req release.PatchArgumentsRequest) (release.PatchArgumentsResponse, error) {
	var out release.PatchArgumentsResponse
	_, err := b.doJSON(ctx, http.MethodPatch, "/api/v1/modules/"+url.PathEscape(id)+"/arguments", true, nil, req, &out)
	return out, err
}

func (b *HTTPBackend) ListSubscriptions(ctx context.Context, filter release.SubscriptionFilter) ([]release.Subscription, int, error) {
	q := url.Values{}
	if filter.Query != "" {
		q.Set("q", filter.Query)
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.Offset > 0 {
		q.Set("offset", strconv.Itoa(filter.Offset))
	}
	path := "/api/v1/subscriptions"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var items []release.Subscription
	h, err := b.doJSON(ctx, http.MethodGet, path, true, nil, nil, &items)
	if err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []release.Subscription{}
	}
	return items, parseTotalHeader(h, len(items)), nil
}

func (b *HTTPBackend) GetSubscription(ctx context.Context, id string) (release.Subscription, error) {
	var out release.Subscription
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/subscriptions/"+url.PathEscape(id), true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) CreateSubscription(ctx context.Context, in CreateSubscriptionInput) (release.CreateSubscriptionResponse, error) {
	var out release.CreateSubscriptionResponse
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions", true, nil, in, &out)
	return out, err
}

func (b *HTTPBackend) UpdateSubscription(ctx context.Context, id string, in UpdateSubscriptionInput) (release.Subscription, error) {
	var out release.Subscription
	_, err := b.doJSON(ctx, http.MethodPatch, "/api/v1/subscriptions/"+url.PathEscape(id), true, nil, in, &out)
	return out, err
}

func (b *HTTPBackend) RotateSubscriptionToken(ctx context.Context, id string) (release.RotateTokenResponse, error) {
	var out release.RotateTokenResponse
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/token/rotate", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) UpdateSubscriptionMembers(ctx context.Context, id string, members []release.SubscriptionMember, ifMatch int) (release.Subscription, error) {
	var out release.Subscription
	if members == nil {
		members = []release.SubscriptionMember{}
	}
	headers := map[string]string{"If-Match": strconv.Itoa(ifMatch)}
	_, err := b.doJSON(ctx, http.MethodPut, "/api/v1/subscriptions/"+url.PathEscape(id)+"/members", true, headers, map[string]any{"members": members}, &out)
	return out, err
}

func (b *HTTPBackend) UpdateSubscriptionOverrides(ctx context.Context, id string, overrides []surge.OverrideRule, ifMatch int) (release.Subscription, error) {
	var out release.Subscription
	if overrides == nil {
		overrides = []surge.OverrideRule{}
	}
	headers := map[string]string{"If-Match": strconv.Itoa(ifMatch)}
	_, err := b.doJSON(ctx, http.MethodPut, "/api/v1/subscriptions/"+url.PathEscape(id)+"/overrides", true, headers, map[string]any{"overrides": overrides}, &out)
	return out, err
}

func (b *HTTPBackend) ListSubscriptionScripts(ctx context.Context, id string) ([]release.SubscriptionScriptView, error) {
	var out []release.SubscriptionScriptView
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/subscriptions/"+url.PathEscape(id)+"/scripts", true, nil, nil, &out)
	if out == nil {
		out = []release.SubscriptionScriptView{}
	}
	return out, err
}

func (b *HTTPBackend) LockSubscriptionScript(ctx context.Context, id, scriptName, originalURL string) (release.ScriptLockRecord, error) {
	var out release.ScriptLockRecord
	payload := map[string]any{
		"scriptName":  scriptName,
		"originalUrl": originalURL,
		"lockAll":     false,
	}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/scripts/lock", true, nil, payload, &out)
	return out, err
}

func (b *HTTPBackend) LockAllSubscriptionScripts(ctx context.Context, id string) ([]release.ScriptLockRecord, error) {
	var out []release.ScriptLockRecord
	payload := map[string]any{"lockAll": true}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/scripts/lock", true, nil, payload, &out)
	if out == nil {
		out = []release.ScriptLockRecord{}
	}
	return out, err
}

func (b *HTTPBackend) UnlockSubscriptionScript(ctx context.Context, id, lockID string) error {
	_, err := b.doJSON(ctx, http.MethodDelete, "/api/v1/subscriptions/"+url.PathEscape(id)+"/scripts/"+url.PathEscape(lockID), true, nil, nil, nil)
	return err
}

func (b *HTTPBackend) CreatePreview(ctx context.Context, id string) (release.SubscriptionPreview, error) {
	var out release.SubscriptionPreview
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/previews", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) PublishRelease(ctx context.Context, id string, req release.PublishRequest) (release.PublishResponse, error) {
	var out release.PublishResponse
	headers := map[string]string{}
	if strings.TrimSpace(req.IdempotencyKey) != "" {
		headers["Idempotency-Key"] = strings.TrimSpace(req.IdempotencyKey)
	}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/releases", true, headers, req, &out)
	return out, err
}

func (b *HTTPBackend) ListReleases(ctx context.Context, id string, limit, offset int) ([]release.ReleaseRecord, int, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	path := "/api/v1/subscriptions/" + url.PathEscape(id) + "/releases"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var items []release.ReleaseRecord
	h, err := b.doJSON(ctx, http.MethodGet, path, true, nil, nil, &items)
	if err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []release.ReleaseRecord{}
	}
	return items, parseTotalHeader(h, len(items)), nil
}

func (b *HTTPBackend) TogglePinRelease(ctx context.Context, id, releaseID string) (release.ReleaseRecord, error) {
	var out release.ReleaseRecord
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/releases/"+url.PathEscape(releaseID)+"/pin", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) RollbackSubscription(ctx context.Context, id, releaseID string) (release.RollbackResponse, error) {
	var out release.RollbackResponse
	payload := map[string]string{"release_id": releaseID}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/rollback", true, nil, payload, &out)
	return out, err
}

func (b *HTTPBackend) DownloadSubscription(ctx context.Context, token, slug string) (release.DownloadResult, error) {
	reqPath := "/sub/" + url.PathEscape(token) + "/" + url.PathEscape(slug) + ".sgmodule"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+reqPath, nil)
	if err != nil {
		return release.DownloadResult{}, &CLIError{Code: "REQUEST_BUILD_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return release.DownloadResult{}, &CLIError{Code: "CONNECTION_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return release.DownloadResult{}, &CLIError{Code: "READ_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if resp.StatusCode != http.StatusOK {
		return release.DownloadResult{}, parseHTTPError(resp.StatusCode, body)
	}
	etag := resp.Header.Get("ETag")
	return release.DownloadResult{
		Artifact: body,
		ETag:     etag,
		SHA256:   strings.Trim(etag, `"`),
	}, nil
}

func (b *HTTPBackend) GetPolicies(ctx context.Context) ([]string, error) {
	var out []string
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/policies", true, nil, nil, &out)
	if out == nil {
		out = []string{}
	}
	return out, err
}

func (b *HTTPBackend) UpdatePolicies(ctx context.Context, policies []string) ([]string, error) {
	if policies == nil {
		policies = []string{}
	}
	var out []string
	_, err := b.doJSON(ctx, http.MethodPut, "/api/v1/policies", true, nil, map[string]any{"policies": policies}, &out)
	if out == nil {
		out = []string{}
	}
	return out, err
}

func (b *HTTPBackend) ListTokens(ctx context.Context) ([]auth.TokenRecord, error) {
	var out []auth.TokenRecord
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/tokens", true, nil, nil, &out)
	if out == nil {
		out = []auth.TokenRecord{}
	}
	return out, err
}

func (b *HTTPBackend) CreateToken(ctx context.Context, name string, scopes []string, expiresInDays *int) (CreateTokenResult, error) {
	var out CreateTokenResult
	payload := map[string]any{
		"name":   name,
		"scopes": scopes,
	}
	if expiresInDays != nil {
		payload["expiresInDays"] = *expiresInDays
	}
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/tokens", true, nil, payload, &out)
	return out, err
}

func (b *HTTPBackend) RevokeToken(ctx context.Context, id string) (auth.TokenRecord, error) {
	var out auth.TokenRecord
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/tokens/"+url.PathEscape(id)+"/revoke", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) GetNotificationConfig(ctx context.Context) (release.NotificationConfigView, error) {
	var out release.NotificationConfigView
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/notifications", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) UpdateNotificationConfig(ctx context.Context, req release.UpdateNotificationConfigRequest) (release.NotificationConfigView, error) {
	var out release.NotificationConfigView
	_, err := b.doJSON(ctx, http.MethodPut, "/api/v1/notifications", true, nil, req, &out)
	return out, err
}

func (b *HTTPBackend) TestNotification(ctx context.Context) ([]notify.ChannelResult, error) {
	var out []notify.ChannelResult
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/notifications/test", true, nil, nil, &out)
	if out == nil {
		out = []notify.ChannelResult{}
	}
	return out, err
}

func (b *HTTPBackend) GetUnattendedStatus(ctx context.Context) (unattended.Status, error) {
	var out unattended.Status
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/unattended", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) SetUnattendedEnabled(ctx context.Context, enabled bool) (unattended.Status, error) {
	var out unattended.Status
	_, err := b.doJSON(ctx, http.MethodPut, "/api/v1/unattended", true, nil, map[string]bool{"enabled": enabled}, &out)
	return out, err
}

func (b *HTTPBackend) ListUnattendedRuns(ctx context.Context, limit int) ([]unattended.Run, error) {
	path := "/api/v1/unattended/runs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out []unattended.Run
	_, err := b.doJSON(ctx, http.MethodGet, path, true, nil, nil, &out)
	if out == nil {
		out = []unattended.Run{}
	}
	return out, err
}

func (b *HTTPBackend) TriggerUnattendedRun(ctx context.Context) (unattended.Run, error) {
	var out unattended.Run
	_, err := b.doJSON(ctx, http.MethodPost, "/api/v1/unattended/runs", true, nil, nil, &out)
	return out, err
}

func (b *HTTPBackend) GetUnattendedRun(ctx context.Context, id string) (UnattendedRunDetail, error) {
	var out UnattendedRunDetail
	_, err := b.doJSON(ctx, http.MethodGet, "/api/v1/unattended/runs/"+url.PathEscape(id), true, nil, nil, &out)
	if out.Decisions == nil {
		out.Decisions = []unattended.Decision{}
	}
	return out, err
}

func (b *HTTPBackend) ListAuditEvents(ctx context.Context, filter release.AuditFilter) ([]release.AuditEventRecord, int, error) {
	q := url.Values{}
	if filter.Query != "" {
		q.Set("q", filter.Query)
	}
	if filter.Action != "" {
		q.Set("action", filter.Action)
	}
	if filter.Actor != "" {
		q.Set("actor", filter.Actor)
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.Offset > 0 {
		q.Set("offset", strconv.Itoa(filter.Offset))
	}
	path := "/api/v1/audit-events"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var items []release.AuditEventRecord
	h, err := b.doJSON(ctx, http.MethodGet, path, true, nil, nil, &items)
	if err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []release.AuditEventRecord{}
	}
	return items, parseTotalHeader(h, len(items)), nil
}

func (b *HTTPBackend) RawRequest(ctx context.Context, reqSpec RawAPIRequest) (RawAPIResponse, error) {
	method := strings.ToUpper(strings.TrimSpace(reqSpec.Method))
	if method == "" {
		method = http.MethodGet
	}
	reqPath := strings.TrimSpace(reqSpec.Path)
	if reqPath == "" {
		return RawAPIResponse{}, usageError("API path is required")
	}
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/api/v1/" + reqPath
	}

	var bodyReader io.Reader
	if len(reqSpec.Body) > 0 {
		bodyReader = bytes.NewReader(reqSpec.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+reqPath, bodyReader)
	if err != nil {
		return RawAPIResponse{}, &CLIError{Code: "REQUEST_BUILD_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	if len(reqSpec.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	for k, v := range reqSpec.Headers {
		req.Header.Set(k, v)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return RawAPIResponse{}, &CLIError{
			Code:     "CONNECTION_ERROR",
			Message:  fmt.Sprintf("cannot reach Modora server at %s: %v", b.baseURL, err),
			ExitCode: ExitError,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return RawAPIResponse{}, &CLIError{Code: "READ_ERROR", Message: err.Error(), ExitCode: ExitError}
	}

	headers := map[string]string{}
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[k] = strings.Join(vals, ", ")
		}
	}

	var parsed any
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &parsed); err != nil {
			parsed = string(rawBytes)
		}
	}

	if resp.StatusCode >= 400 {
		cliErr := parseHTTPError(resp.StatusCode, rawBytes)
		return RawAPIResponse{Status: resp.StatusCode, Headers: headers, Body: parsed}, cliErr
	}
	return RawAPIResponse{Status: resp.StatusCode, Headers: headers, Body: parsed}, nil
}

// Compile-time check that HTTPBackend implements Backend.
var _ Backend = (*HTTPBackend)(nil)

// Helper for checking connection errors in tests or callers.
func isCLIError(err error) (*CLIError, bool) {
	var ce *CLIError
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}
