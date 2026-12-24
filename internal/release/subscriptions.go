package release

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/surge"
)

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$`)

type subscriptionRow struct {
	ID                  string
	Slug                string
	Name                string
	Platform            string
	CoreVersion         string
	DraftRevision       int
	ActiveReleaseID     string
	AutoPublishPolicy   string
	CreatedAt           string
	UpdatedAt           string
	LastUpstreamCheckAt string
	LastPublishedAt     sql.NullString
	LastDownloadedAt    sql.NullString
	ManualDraft         bool
	Overrides           []surge.OverrideRule
}

const subscriptionSelectQuery = `
SELECT id, slug, name, platform, core_version, draft_revision, COALESCE(active_release_id, ''),
       auto_publish_policy, created_at, updated_at, COALESCE(last_upstream_check_at, ''),
       last_published_at, last_downloaded_at, manual_draft, COALESCE(encrypted_overrides, x'')
FROM subscriptions`

func (s *Service) scanSubscriptionRow(scanner interface{ Scan(dest ...any) error }) (subscriptionRow, error) {
	var row subscriptionRow
	var manualDraft int
	var encryptedOverrides []byte
	err := scanner.Scan(
		&row.ID, &row.Slug, &row.Name, &row.Platform, &row.CoreVersion, &row.DraftRevision, &row.ActiveReleaseID,
		&row.AutoPublishPolicy, &row.CreatedAt, &row.UpdatedAt, &row.LastUpstreamCheckAt,
		&row.LastPublishedAt, &row.LastDownloadedAt, &manualDraft, &encryptedOverrides,
	)
	if err != nil {
		return subscriptionRow{}, err
	}
	row.ManualDraft = manualDraft == 1
	row.Overrides = []surge.OverrideRule{}
	if len(encryptedOverrides) > 0 {
		plain, decErr := s.decrypt(encryptedOverrides)
		if decErr != nil {
			return subscriptionRow{}, fmt.Errorf("decrypt subscription overrides: %w", decErr)
		}
		if len(plain) > 0 {
			if err := json.Unmarshal(plain, &row.Overrides); err != nil {
				return subscriptionRow{}, fmt.Errorf("decode subscription overrides: %w", err)
			}
		}
	}
	if row.Overrides == nil {
		row.Overrides = []surge.OverrideRule{}
	}
	return row, nil
}

func (s *Service) loadSubscriptionRow(ctx context.Context, id string) (subscriptionRow, error) {
	return s.loadSubscriptionRowWith(ctx, s.db, id)
}

func (s *Service) loadSubscriptionRowWith(ctx context.Context, q dbQueryer, id string) (subscriptionRow, error) {
	row, err := s.scanSubscriptionRow(q.QueryRowContext(ctx, subscriptionSelectQuery+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return subscriptionRow{}, notFound("SUBSCRIPTION_NOT_FOUND", "未找到订阅 "+id)
	}
	if err != nil {
		return subscriptionRow{}, internalError(err)
	}
	return row, nil
}

func (s *Service) loadMembers(ctx context.Context, subscriptionID string) ([]SubscriptionMember, error) {
	return s.loadMembersWith(ctx, s.db, subscriptionID)
}

func (s *Service) loadMembersWith(ctx context.Context, q dbQueryer, subscriptionID string) ([]SubscriptionMember, error) {
	rows, err := q.QueryContext(ctx, `
SELECT instance_id, position, enabled, encrypted_overrides
FROM members WHERE subscription_id = ? ORDER BY position ASC`, subscriptionID)
	if err != nil {
		return nil, internalError(err)
	}
	type rawMember struct {
		instanceID string
		position   int
		enabled    int
		overrides  []byte
	}
	raws := make([]rawMember, 0)
	for rows.Next() {
		var rm rawMember
		if err := rows.Scan(&rm.instanceID, &rm.position, &rm.enabled, &rm.overrides); err != nil {
			_ = rows.Close()
			return nil, internalError(err)
		}
		raws = append(raws, rm)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, internalError(err)
	}
	members := make([]SubscriptionMember, 0, len(raws))
	for _, rm := range raws {
		overrides := map[string]string{}
		if len(rm.overrides) > 0 {
			plain, err := s.decryptString(rm.overrides)
			if err != nil {
				return nil, internalError(err)
			}
			if strings.TrimSpace(plain) != "" {
				if err := json.Unmarshal([]byte(plain), &overrides); err != nil {
					return nil, internalError(err)
				}
			}
		}
		if overrides == nil {
			overrides = map[string]string{}
		}
		members = append(members, SubscriptionMember{
			InstanceID: rm.instanceID,
			Position:   rm.position,
			Enabled:    rm.enabled == 1,
			Overrides:  overrides,
		})
	}
	return members, nil
}

func (s *Service) activeTokenMask(ctx context.Context, subscriptionID string) (string, error) {
	return s.activeTokenMaskWith(ctx, s.db, subscriptionID)
}

func (s *Service) activeTokenMaskWith(ctx context.Context, q dbQueryer, subscriptionID string) (string, error) {
	var mask string
	err := q.QueryRowContext(ctx, `
SELECT mask FROM tokens
WHERE subscription_id = ? AND kind = 'subscription' AND revoked_at IS NULL
ORDER BY created_at DESC, rowid DESC LIMIT 1`, subscriptionID).Scan(&mask)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", internalError(err)
	}
	return mask, nil
}

type previewData struct {
	preview       SubscriptionPreview
	artifact      []byte
	inputSnapshot []ReleaseInputSnapshotItem
	expiresAt     time.Time
	createdAt     time.Time
}

type inputDigestPayload struct {
	SubscriptionID  string                     `json:"subscriptionId"`
	Name            string                     `json:"name"`
	Platform        string                     `json:"platform"`
	CoreVersion     string                     `json:"coreVersion"`
	ActiveReleaseID string                     `json:"activeReleaseId"`
	DraftRevision   int                        `json:"draftRevision"`
	PolicyAllowlist []string                   `json:"policyAllowlist"`
	Snapshot        []ReleaseInputSnapshotItem `json:"snapshot"`
	Overrides       []surge.OverrideRule       `json:"overrides,omitempty"`
	LockedScripts   []string                   `json:"lockedScripts,omitempty"`
}

type sourceVersionSummary struct {
	InstanceID   string `json:"instanceId"`
	Alias        string `json:"alias"`
	SourceSha256 string `json:"sourceSha256"`
	Enabled      bool   `json:"enabled"`
}

func summarizeSourceVersions(items []ReleaseInputSnapshotItem) []sourceVersionSummary {
	out := make([]sourceVersionSummary, 0, len(items))
	for _, it := range items {
		out = append(out, sourceVersionSummary{
			InstanceID:   it.InstanceID,
			Alias:        it.Alias,
			SourceSha256: it.SourceSha256,
			Enabled:      it.Enabled,
		})
	}
	return out
}

type idempotencyEnvelope struct {
	V          int    `json:"v"`
	ReqHash    string `json:"req_hash"`
	Ciphertext string `json:"ciphertext"`
}

type previewInputs struct {
	policy         []string
	active         *ReleaseRecord
	snapshot       []ReleaseInputSnapshotItem
	compileModules []surge.ModuleInput
	lockedScripts  map[string]string
}

func (s *Service) loadPreviewInputsWith(ctx context.Context, q dbQueryer, sub subscriptionRow) (previewInputs, error) {
	members, err := s.loadMembersWith(ctx, q, sub.ID)
	if err != nil {
		return previewInputs{}, err
	}
	policy, err := s.getPolicyAllowlistWith(ctx, q)
	if err != nil {
		return previewInputs{}, internalError(err)
	}
	lockedScripts, _, err := s.loadLockedScriptMapWith(ctx, q, sub.ID)
	if err != nil {
		return previewInputs{}, err
	}
	var active *ReleaseRecord
	if sub.ActiveReleaseID != "" {
		rel, err := s.loadReleaseRecordWith(ctx, q, sub.ActiveReleaseID)
		if err != nil {
			return previewInputs{}, err
		}
		active = &rel
	}

	modules := make(map[string]ModuleInstance)
	snapshot := make([]ReleaseInputSnapshotItem, 0, len(members))
	compileModules := make([]surge.ModuleInput, 0, len(members))
	for _, member := range members {
		mod, ok := modules[member.InstanceID]
		if !ok {
			row, err := s.loadModuleRowWith(ctx, q, member.InstanceID, false)
			if err != nil {
				// A member pointing at a missing instance is a data integrity error.
				if relErr, ok := err.(*Error); ok && relErr.Status == http.StatusNotFound {
					return previewInputs{}, conflict("MEMBER_MODULE_MISSING", "订阅包含不存在的模块实例 "+member.InstanceID)
				}
				return previewInputs{}, err
			}
			mod, err = s.hydrateModuleWith(ctx, q, row)
			if err != nil {
				return previewInputs{}, err
			}
			modules[member.InstanceID] = mod
		}

		effective := make(map[string]string)
		overrideMap := member.Overrides
		for _, def := range mod.ArgumentDefs {
			if val, exists := overrideMap[def.Name]; exists {
				effective[def.Name] = val
			} else if val, exists := mod.CustomValues[def.Name]; exists {
				effective[def.Name] = val
			} else if def.HasDefault && def.DefaultValue != nil {
				effective[def.Name] = *def.DefaultValue
			}
		}
		enabled := member.Enabled && mod.Enabled
		sourceURL := ""
		if mod.Kind == "url" {
			sourceURL = mod.MaskedURL
		}
		snapshot = append(snapshot, ReleaseInputSnapshotItem{
			InstanceID:    mod.ID,
			Alias:         mod.Alias,
			SourceSha256:  mod.SHA256,
			Enabled:       enabled,
			EffectiveArgs: effective,
		})
		compileModules = append(compileModules, surge.ModuleInput{
			InstanceID:    mod.ID,
			Alias:         mod.Alias,
			Enabled:       enabled,
			SourceURL:     sourceURL,
			Raw:           []byte(mod.RawContent),
			Arguments:     effective,
			SensitiveArgs: mod.SensitiveArgs,
		})
	}
	return previewInputs{
		policy:         policy,
		active:         active,
		snapshot:       snapshot,
		compileModules: compileModules,
		lockedScripts:  lockedScripts,
	}, nil
}

func (s *Service) compilePreviewData(ctx context.Context, sub subscriptionRow, previewID string, now time.Time) (previewData, error) {
	inputs, err := s.loadPreviewInputsWith(ctx, s.db, sub)
	if err != nil {
		return previewData{}, err
	}
	return s.buildPreviewFromInputs(sub, inputs, previewID, now, false)
}

func (s *Service) buildPreviewFromInputs(sub subscriptionRow, inputs previewInputs, previewID string, now time.Time, includeDiff bool) (previewData, error) {
	policy := inputs.policy
	active := inputs.active
	snapshot := inputs.snapshot
	compileModules := inputs.compileModules

	result, err := surge.Compile(surge.CompileRequest{
		SubscriptionName: sub.Name,
		Platform:         sub.Platform,
		CoreVersion:      sub.CoreVersion,
		Modules:          compileModules,
		KnownPolicies:    policy,
		Overrides:        sub.Overrides,
		LockedScripts:    inputs.lockedScripts,
	})
	if err != nil {
		return previewData{}, internalError(err)
	}

	diagnostics := make([]DiagnosticItem, 0, len(result.Diagnostics))
	hasBlocking := false
	for idx, d := range result.Diagnostics {
		if d.Severity == surge.SeverityError {
			hasBlocking = true
		}
		diag := DiagnosticItem{
			ID:            fmt.Sprintf("diag-%s-%s-%d-%d", d.InstanceID, d.Code, d.Line, idx),
			Code:          d.Code,
			Severity:      string(d.Severity),
			InstanceID:    d.InstanceID,
			InstanceAlias: d.InstanceAlias,
			Section:       d.Section,
			Line:          d.Line,
			Message:       d.Message,
			Suggestion:    d.Suggestion,
		}
		if len(d.Related) > 0 {
			diag.Related = strings.Join(d.Related, "; ")
		}
		diagnostics = append(diagnostics, diag)
	}

	artifact := string(result.Output)
	artifactDigest := result.SHA256
	prevArtifact := ""
	if active != nil {
		prevArtifact = active.Artifact
	}
	var diffLines []DiffLine
	if includeDiff {
		diffLines = computeDiff(prevArtifact, artifact)
	} else {
		diffLines = []DiffLine{}
	}

	prevSets := extractArtifactSets(prevArtifact)
	nextSets := extractArtifactSets(artifact)
	prevRuleSet := stringSet(prevSets.Rules)
	nextRuleSet := stringSet(nextSets.Rules)
	prevMitmSet := stringSet(prevSets.MitmHostnames)
	nextMitmSet := stringSet(nextSets.MitmHostnames)
	prevScripts := make(map[string]artifactScript, len(prevSets.Scripts))
	for _, sc := range prevSets.Scripts {
		prevScripts[sc.Name] = sc
	}
	nextScripts := make(map[string]artifactScript, len(nextSets.Scripts))
	for _, sc := range nextSets.Scripts {
		nextScripts[sc.Name] = sc
	}

	addedOrChangedScripts := make([]string, 0)
	addedOrChangedCron := make([]string, 0)
	for _, sc := range nextSets.Scripts {
		old, existed := prevScripts[sc.Name]
		if !existed || old.Definition != sc.Definition {
			addedOrChangedScripts = append(addedOrChangedScripts, sc.Name)
			if sc.IsCron && (!existed || !old.IsCron) {
				addedOrChangedCron = append(addedOrChangedCron, sc.Name)
			}
		}
	}
	removedScripts := make([]string, 0)
	for _, sc := range prevSets.Scripts {
		if _, exists := nextScripts[sc.Name]; !exists {
			removedScripts = append(removedScripts, sc.Name)
		}
	}

	changeSummary := PreviewChangeSummary{
		AddedRules:           difference(nextSets.Rules, prevRuleSet),
		RemovedRules:         difference(prevSets.Rules, nextRuleSet),
		AddedMitmHostnames:   difference(nextSets.MitmHostnames, prevMitmSet),
		RemovedMitmHostnames: difference(prevSets.MitmHostnames, nextMitmSet),
		AddedScripts:         addedOrChangedScripts,
		RemovedScripts:       removedScripts,
		CronScripts:          cronNames(nextSets.Scripts),
		ChangedArguments:     []ChangedArgument{},
	}
	sensByInstance := make(map[string]map[string]bool, len(inputs.compileModules))
	for _, cm := range inputs.compileModules {
		if len(cm.SensitiveArgs) == 0 {
			continue
		}
		m := make(map[string]bool, len(cm.SensitiveArgs))
		for _, sName := range cm.SensitiveArgs {
			m[sName] = true
		}
		sensByInstance[cm.InstanceID] = m
	}
	if active != nil {
		prevSnap := make(map[string]ReleaseInputSnapshotItem)
		for _, item := range active.InputSnapshot {
			prevSnap[item.InstanceID] = item
		}
		for _, item := range snapshot {
			prev, ok := prevSnap[item.InstanceID]
			if !ok {
				continue
			}
			sens := sensByInstance[item.InstanceID]
			keys := make([]string, 0)
			seen := map[string]bool{}
			for key := range prev.EffectiveArgs {
				if !seen[key] {
					seen[key] = true
					keys = append(keys, key)
				}
			}
			for key := range item.EffectiveArgs {
				if !seen[key] {
					seen[key] = true
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			for _, key := range keys {
				prevVal, prevOK := prev.EffectiveArgs[key]
				curVal, curOK := item.EffectiveArgs[key]
				if prevOK == curOK && (!prevOK || prevVal == curVal) {
					continue
				}
				changed := ChangedArgument{InstanceAlias: item.Alias, ArgName: key}
				if prevOK {
					val := prevVal
					if sens[key] && val != "" {
						val = sensitiveMask
					}
					changed.From = &val
				}
				if curOK {
					val := curVal
					if sens[key] && val != "" {
						val = sensitiveMask
					}
					changed.To = &val
				}
				changeSummary.ChangedArguments = append(changeSummary.ChangedArguments, changed)
			}
		}
	}

	risks := make([]RiskItem, 0)
	for idx, r := range result.Risks {
		risk := RiskItem{
			ID:            fmt.Sprintf("risk-%s-%d", strings.ToLower(r.Code), idx),
			Code:          r.Code,
			Title:         r.Message,
			Detail:        r.Detail,
			InstanceAlias: r.InstanceAlias,
		}
		if r.Code == "SENSITIVE_ARG_IN_ARTIFACT" && r.InstanceID != "" && r.ArgName != "" {
			risk.ID = "risk-sens-" + r.InstanceID + "-" + r.ArgName
		} else if r.Code == "EMPTY_MODULE" {
			risk.ID = "risk-empty-module"
		} else if r.Code == "DISABLE_CERT_VERIFY" {
			risk.ID = "risk-disable-cert-verify"
		}
		risks = append(risks, risk)
	}
	if active != nil {
		if len(changeSummary.AddedMitmHostnames) > 0 {
			risks = append(risks, RiskItem{
				ID:     "risk-expand-mitm",
				Code:   "EXPAND_MITM",
				Title:  fmt.Sprintf("新增了 %d 个需要 HTTPS 解密的域名", len(changeSummary.AddedMitmHostnames)),
				Detail: "涉及域名：" + strings.Join(changeSummary.AddedMitmHostnames, ", "),
			})
		}
		if len(changeSummary.AddedScripts) > 0 {
			risks = append(risks, RiskItem{
				ID:     "risk-new-script",
				Code:   "NEW_SCRIPT",
				Title:  "新增或变更了可执行脚本（" + strings.Join(changeSummary.AddedScripts, ", ") + "）",
				Detail: "脚本会修改匹配到的请求或响应，请确认你信任该模块来源。",
			})
		}
		if len(addedOrChangedCron) > 0 {
			risks = append(risks, RiskItem{
				ID:     "risk-new-cron",
				Code:   "NEW_CRON",
				Title:  "新增了定时后台任务（" + strings.Join(addedOrChangedCron, ", ") + "）",
				Detail: "定时脚本会按周期在后台运行。",
			})
		}
	}

	lockedKeys := make([]string, 0, len(inputs.lockedScripts))
	for origURL, pinnedURL := range inputs.lockedScripts {
		lockedKeys = append(lockedKeys, origURL+"="+pinnedURL)
	}
	sort.Strings(lockedKeys)
	overridesPayload := sub.Overrides
	if len(overridesPayload) == 0 {
		overridesPayload = nil
	}
	if len(lockedKeys) == 0 {
		lockedKeys = nil
	}
	digestRaw, _ := json.Marshal(inputDigestPayload{
		SubscriptionID:  sub.ID,
		Name:            sub.Name,
		Platform:        sub.Platform,
		CoreVersion:     sub.CoreVersion,
		ActiveReleaseID: sub.ActiveReleaseID,
		DraftRevision:   sub.DraftRevision,
		PolicyAllowlist: policy,
		Snapshot:        snapshot,
		Overrides:       overridesPayload,
		LockedScripts:   lockedKeys,
	})
	inputDigest := sha256Hex(digestRaw)
	if previewID == "" {
		previewID = "prev_" + inputDigest[:12]
	}
	overrideHits := result.OverrideHits
	if overrideHits == nil {
		overrideHits = []surge.OverrideHit{}
	}
	expiresAt := now.Add(15 * time.Minute)
	preview := SubscriptionPreview{
		ID:                  previewID,
		SubscriptionID:      sub.ID,
		DraftRevision:       sub.DraftRevision,
		InputDigest:         inputDigest,
		ArtifactDigest:      artifactDigest,
		Artifact:            artifact,
		DiffLines:           diffLines,
		ChangeSummary:       changeSummary,
		Diagnostics:         diagnostics,
		Risks:               risks,
		OverrideHits:        overrideHits,
		UnchangedFromActive: active != nil && active.SHA256 == artifactDigest,
		Blocked:             hasBlocking,
		ExpiresAt:           formatTime(expiresAt),
		CreatedAt:           formatTime(now),
	}
	return previewData{
		preview:       preview,
		artifact:      result.Output,
		inputSnapshot: snapshot,
		expiresAt:     expiresAt,
		createdAt:     now,
	}, nil
}

func stringSet(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, item := range list {
		out[item] = true
	}
	return out
}

func difference(list []string, exclude map[string]bool) []string {
	out := make([]string, 0)
	for _, item := range list {
		if !exclude[item] {
			out = append(out, item)
		}
	}
	return out
}

func scriptNames(scripts []artifactScript, other map[string]bool, missing bool) []string {
	out := make([]string, 0)
	for _, sc := range scripts {
		if missing {
			if !other[sc.Name] {
				out = append(out, sc.Name)
			}
		} else if other[sc.Name] {
			out = append(out, sc.Name)
		}
	}
	return out
}

func newScriptsOnly(scripts []artifactScript, prev map[string]bool) []artifactScript {
	out := make([]artifactScript, 0)
	for _, sc := range scripts {
		if !prev[sc.Name] {
			out = append(out, sc)
		}
	}
	return out
}

func cronNames(scripts []artifactScript) []string {
	out := make([]string, 0)
	for _, sc := range scripts {
		if sc.IsCron {
			out = append(out, sc.Name)
		}
	}
	return out
}

func (s *Service) hydrateSubscription(ctx context.Context, row subscriptionRow) (Subscription, error) {
	return s.hydrateSubscriptionWith(ctx, s.db, row)
}

func (s *Service) hydrateSubscriptionWith(ctx context.Context, q dbQueryer, row subscriptionRow) (Subscription, error) {
	members, err := s.loadMembersWith(ctx, q, row.ID)
	if err != nil {
		return Subscription{}, err
	}
	mask, err := s.activeTokenMaskWith(ctx, q, row.ID)
	if err != nil {
		return Subscription{}, err
	}
	inputs, err := s.loadPreviewInputsWith(ctx, q, row)
	if err != nil {
		return Subscription{}, err
	}
	compiled, err := s.buildPreviewFromInputs(row, inputs, "", s.now(), false)
	if err != nil {
		return Subscription{}, err
	}
	hasPending := row.ActiveReleaseID == "" || compiled.preview.Blocked || !compiled.preview.UnchangedFromActive
	blockingCount := 0
	for _, d := range compiled.preview.Diagnostics {
		if d.Severity == string(surge.SeverityError) {
			blockingCount++
		}
	}
	overrides := row.Overrides
	if overrides == nil {
		overrides = []surge.OverrideRule{}
	}
	sensByInstance := make(map[string]map[string]bool, len(inputs.compileModules))
	for _, cm := range inputs.compileModules {
		if len(cm.SensitiveArgs) == 0 {
			continue
		}
		m := make(map[string]bool, len(cm.SensitiveArgs))
		for _, sName := range cm.SensitiveArgs {
			m[sName] = true
		}
		sensByInstance[cm.InstanceID] = m
	}
	for i := range members {
		sens := sensByInstance[members[i].InstanceID]
		if len(sens) == 0 || len(members[i].Overrides) == 0 {
			continue
		}
		masked := make(map[string]string, len(members[i].Overrides))
		for k, v := range members[i].Overrides {
			if sens[k] && v != "" {
				masked[k] = sensitiveMask
			} else {
				masked[k] = v
			}
		}
		members[i].Overrides = masked
	}
	sub := Subscription{
		ID:                  row.ID,
		Slug:                row.Slug,
		Name:                row.Name,
		Platform:            row.Platform,
		CoreVersion:         row.CoreVersion,
		DraftRevision:       row.DraftRevision,
		AutoPublishPolicy:   row.AutoPublishPolicy,
		TokenMask:           mask,
		DownloadURLPreview:  "/sub/" + mask + "/" + row.Slug + ".sgmodule",
		Members:             members,
		Overrides:           overrides,
		LastUpstreamCheckAt: normalizeTime(firstNonEmpty(row.LastUpstreamCheckAt, row.CreatedAt)),
		LastPublishedAt:     stringPtrified(row.LastPublishedAt),
		LastDownloadedAt:    stringPtrified(row.LastDownloadedAt),
		HasPendingDraft:     hasPending,
		ManualDraft:         row.ManualDraft,
		BlockingErrorCount:  blockingCount,
		CreatedAt:           normalizeTime(row.CreatedAt),
		UpdatedAt:           normalizeTime(row.UpdatedAt),
	}
	if row.ActiveReleaseID != "" {
		id := row.ActiveReleaseID
		sub.ActiveReleaseID = &id
	}
	return sub, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// SubscriptionFilter constrains subscription listing and pagination.
type SubscriptionFilter struct {
	Query  string
	Limit  int
	Offset int
}

// ListSubscriptions returns all subscriptions with live draft status.
func (s *Service) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	subs, _, err := s.ListSubscriptionsFiltered(ctx, SubscriptionFilter{})
	return subs, err
}

// ListSubscriptionsFiltered returns matching subscriptions with live draft status and total count before pagination.
func (s *Service) ListSubscriptionsFiltered(ctx context.Context, f SubscriptionFilter) ([]Subscription, int, error) {
	q := strings.TrimSpace(f.Query)
	var conds []string
	var args []any
	if q != "" {
		like := "%" + q + "%"
		conds = append(conds, "(name LIKE ? OR slug LIKE ?)")
		args = append(args, like, like)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM subscriptions`+where, args...).Scan(&total); err != nil {
		return nil, 0, internalError(err)
	}
	query := `SELECT id FROM subscriptions` + where + ` ORDER BY created_at ASC, rowid ASC`
	queryArgs := append([]any{}, args...)
	if f.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		offset := f.Offset
		if offset < 0 {
			offset = 0
		}
		queryArgs = append(queryArgs, f.Limit, offset)
	} else if f.Offset > 0 {
		query += ` LIMIT -1 OFFSET ?`
		queryArgs = append(queryArgs, f.Offset)
	}
	rows, err := s.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, 0, internalError(err)
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, 0, internalError(err)
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, 0, internalError(err)
	}
	subs := make([]Subscription, 0, len(ids))
	for _, id := range ids {
		sub, err := s.GetSubscription(ctx, id)
		if err != nil {
			return nil, 0, err
		}
		subs = append(subs, sub)
	}
	return subs, total, nil
}

// GetSubscription returns a hydrated subscription.
func (s *Service) GetSubscription(ctx context.Context, id string) (Subscription, error) {
	row, err := s.loadSubscriptionRow(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	return s.hydrateSubscription(ctx, row)
}

// CreateSubscription creates a subscription and returns a one-time download URL.
func (s *Service) CreateSubscription(ctx context.Context, actor, name, slug, platform, coreVersion, autoPolicy string) (CreateSubscriptionResponse, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !slugRE.MatchString(slug) {
		return CreateSubscriptionResponse{}, badRequest("INVALID_SLUG", "Slug 仅支持小写字母、数字和连字符（2~40 位）")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = slug
	}
	if strings.ContainsAny(name, "\r\n\x00") {
		return CreateSubscriptionResponse{}, badRequest("INVALID_SUBSCRIPTION_NAME", "订阅名称不能包含换行或控制字符")
	}
	if platform == "" {
		platform = "ios"
	}
	if platform != "ios" && platform != "macos" && platform != "tvos" {
		return CreateSubscriptionResponse{}, badRequest("INVALID_PLATFORM", "platform must be ios, macos, or tvos")
	}
	coreVersion = strings.TrimSpace(coreVersion)
	if coreVersion == "" {
		coreVersion = "5.24"
	}
	if autoPolicy == "" {
		autoPolicy = "manual"
	}
	if !validAutoPolicy(autoPolicy) {
		return CreateSubscriptionResponse{}, badRequest("INVALID_AUTO_PUBLISH_POLICY", "autoPublishPolicy must be manual, safe, or paused")
	}
	var existing int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM subscriptions WHERE slug = ?`, slug).Scan(&existing); err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	if existing > 0 {
		return CreateSubscriptionResponse{}, conflict("SLUG_CONFLICT", "Slug「"+slug+"」已被占用")
	}
	rawToken, hash, mask, err := auth.NewSubscriptionToken()
	if err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	id := newID("sub_", 8)
	tokenID := newID("tok_", 8)
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO subscriptions (id, slug, name, platform, core_version, draft_revision, active_release_id,
  auto_publish_policy, created_at, updated_at, last_upstream_check_at)
VALUES (?, ?, ?, ?, ?, 1, NULL, ?, ?, ?, ?)`,
		id, slug, name, platform, coreVersion, autoPolicy, now, now, now); err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO tokens (id, kind, subscription_id, name, token_hash, mask, scopes_json, created_at)
VALUES (?, 'subscription', ?, '', ?, ?, '[]', ?)`,
		tokenID, id, hash, mask, now); err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.create", "subscription", id, name, "success", "创建新订阅 /sub/.../"+slug+".sgmodule"); err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return CreateSubscriptionResponse{}, internalError(err)
	}
	sub, err := s.GetSubscription(ctx, id)
	if err != nil {
		return CreateSubscriptionResponse{}, err
	}
	return CreateSubscriptionResponse{Subscription: sub, OneTimeDownloadURL: s.downloadURL(rawToken, slug)}, nil
}

func validAutoPolicy(policy string) bool {
	return policy == "manual" || policy == "safe" || policy == "paused"
}

// UpdateSubscription updates subscription settings and bumps the draft revision.
func (s *Service) UpdateSubscription(ctx context.Context, actor, id string, name, platform, coreVersion, autoPolicy *string) (Subscription, error) {
	row, err := s.loadSubscriptionRow(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	if platform != nil && *platform != "ios" && *platform != "macos" && *platform != "tvos" {
		return Subscription{}, badRequest("INVALID_PLATFORM", "platform must be ios, macos, or tvos")
	}
	if autoPolicy != nil && !validAutoPolicy(*autoPolicy) {
		return Subscription{}, badRequest("INVALID_AUTO_PUBLISH_POLICY", "autoPublishPolicy must be manual, safe, or paused")
	}
	newName := row.Name
	if name != nil && strings.TrimSpace(*name) != "" {
		newName = strings.TrimSpace(*name)
	}
	if strings.ContainsAny(newName, "\r\n\x00") {
		return Subscription{}, badRequest("INVALID_SUBSCRIPTION_NAME", "订阅名称不能包含换行或控制字符")
	}
	newPlatform := row.Platform
	if platform != nil {
		newPlatform = *platform
	}
	newCore := row.CoreVersion
	if coreVersion != nil {
		newCore = strings.TrimSpace(*coreVersion)
	}
	newPolicy := row.AutoPublishPolicy
	if autoPolicy != nil {
		newPolicy = *autoPolicy
	}
	contentChanged := newName != row.Name || newPlatform != row.Platform || newCore != row.CoreVersion
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
UPDATE subscriptions SET name = ?, platform = ?, core_version = ?, auto_publish_policy = ?,
 draft_revision = draft_revision + 1, manual_draft = CASE WHEN ? = 1 THEN 1 ELSE manual_draft END,
 updated_at = ? WHERE id = ?`,
		newName, newPlatform, newCore, newPolicy, boolToInt(contentChanged), now, id); err != nil {
		return Subscription{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.update", "subscription", id, newName, "success",
		fmt.Sprintf("更新订阅设置（自动发布=%s）", newPolicy)); err != nil {
		return Subscription{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, internalError(err)
	}
	return s.GetSubscription(ctx, id)
}

// UpdateSubscriptionMembers atomically replaces ordered subscription members.
func (s *Service) UpdateSubscriptionMembers(ctx context.Context, actor, id string, members []SubscriptionMember, ifMatchRevision int) (Subscription, error) {
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	row, err := s.loadSubscriptionRowWith(ctx, tx, id)
	if err != nil {
		return Subscription{}, err
	}
	if row.DraftRevision != ifMatchRevision {
		return Subscription{}, &Error{
			Status:  http.StatusPreconditionFailed,
			Code:    "PRECONDITION_FAILED",
			Message: fmt.Sprintf("草稿版本冲突（期望 rev.%d，当前 rev.%d），请刷新后重试。", ifMatchRevision, row.DraftRevision),
		}
	}
	existingMembers, err := s.loadMembersWith(ctx, tx, id)
	if err != nil {
		return Subscription{}, err
	}
	existingOverrides := make(map[string]map[string]string, len(existingMembers))
	for _, em := range existingMembers {
		existingOverrides[em.InstanceID] = em.Overrides
	}
	seen := map[string]bool{}
	normalized := make([]SubscriptionMember, 0, len(members))
	for i, member := range members {
		if seen[member.InstanceID] {
			return Subscription{}, badRequest("DUPLICATE_MEMBER", "同一订阅内不能重复添加相同模块实例")
		}
		seen[member.InstanceID] = true
		moduleRow, err := s.loadModuleRowWith(ctx, tx, member.InstanceID, true)
		if err != nil {
			return Subscription{}, err
		}
		defs, err := s.moduleArgumentDefsFromRow(moduleRow)
		if err != nil {
			return Subscription{}, err
		}
		declaredArgs := make(map[string]bool, len(defs))
		for _, def := range defs {
			declaredArgs[def.Name] = true
		}
		sensitiveSet := make(map[string]bool)
		var sensList []string
		_ = json.Unmarshal([]byte(moduleRow.SensitiveJSON), &sensList)
		for _, sName := range sensList {
			sensitiveSet[sName] = true
		}
		overrides := make(map[string]string, len(member.Overrides))
		for k, v := range member.Overrides {
			if !declaredArgs[k] {
				return Subscription{}, badRequest("UNKNOWN_ARGUMENT", "未知参数「"+k+"」")
			}
			if v == sensitiveMask && sensitiveSet[k] {
				if prevOv, ok := existingOverrides[member.InstanceID][k]; ok {
					v = prevOv
				} else {
					return Subscription{}, unprocessable("INVALID_ARG_VALUE", "敏感参数「"+k+"」不能保存占位掩码，请输入真实值")
				}
			}
			if strings.ContainsAny(v, "\r\n\x00") {
				return Subscription{}, unprocessable("INVALID_ARG_VALUE", "参数「"+k+"」包含非法换行符或 NUL 字符")
			}
			overrides[k] = v
		}
		normalized = append(normalized, SubscriptionMember{
			InstanceID: member.InstanceID,
			Position:   i,
			Enabled:    member.Enabled,
			Overrides:  overrides,
		})
	}
	res, err := tx.ExecContext(ctx, `UPDATE subscriptions SET draft_revision = draft_revision + 1, manual_draft = 1, updated_at = ? WHERE id = ? AND draft_revision = ?`, now, id, ifMatchRevision)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Subscription{}, &Error{
			Status:  http.StatusPreconditionFailed,
			Code:    "PRECONDITION_FAILED",
			Message: fmt.Sprintf("草稿版本冲突（期望 rev.%d），请刷新后重试。", ifMatchRevision),
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE subscription_id = ?`, id); err != nil {
		return Subscription{}, internalError(err)
	}
	for _, member := range normalized {
		overridesJSON, _ := json.Marshal(member.Overrides)
		encrypted, err := s.encrypt(overridesJSON)
		if err != nil {
			return Subscription{}, internalError(err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO members (subscription_id, instance_id, position, enabled, encrypted_overrides, key_version)
VALUES (?, ?, ?, ?, ?, ?)`,
			id, member.InstanceID, member.Position, boolToInt(member.Enabled), encrypted, s.box.KeyVersion()); err != nil {
			return Subscription{}, internalError(err)
		}
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.members_put", "subscription", id, row.Name, "success",
		fmt.Sprintf("更新成员排序与关联（共 %d 个成员）", len(normalized))); err != nil {
		return Subscription{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, internalError(err)
	}
	return s.GetSubscription(ctx, id)
}

// UpdateSubscriptionOverrides validates and replaces subscription-local override rules.
func (s *Service) UpdateSubscriptionOverrides(ctx context.Context, actor, id string, overrides []surge.OverrideRule, ifMatchRevision int) (Subscription, error) {
	normalized := make([]surge.OverrideRule, 0, len(overrides))
	seenID := make(map[string]bool, len(overrides))
	for _, ov := range overrides {
		ov.ID = strings.TrimSpace(ov.ID)
		if ov.ID == "" || seenID[ov.ID] {
			ov.ID = newID("ov_", 4)
		}
		seenID[ov.ID] = true
		ov.Section = strings.TrimSpace(ov.Section)
		ov.Action = strings.TrimSpace(ov.Action)
		ov.MatchType = strings.TrimSpace(ov.MatchType)
		ov.Comment = strings.TrimSpace(ov.Comment)
		if code, msg := surge.ValidateOverrideRule(ov); code != "" {
			return Subscription{}, unprocessable(code, msg)
		}
		normalized = append(normalized, ov)
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	encrypted, err := s.encrypt(encoded)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	row, err := s.loadSubscriptionRowWith(ctx, tx, id)
	if err != nil {
		return Subscription{}, err
	}
	if row.DraftRevision != ifMatchRevision {
		return Subscription{}, &Error{
			Status:  http.StatusPreconditionFailed,
			Code:    "PRECONDITION_FAILED",
			Message: fmt.Sprintf("草稿版本冲突（期望 rev.%d，当前 rev.%d），请刷新后重试。", ifMatchRevision, row.DraftRevision),
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE subscriptions SET encrypted_overrides = ?, draft_revision = draft_revision + 1, manual_draft = 1, updated_at = ? WHERE id = ? AND draft_revision = ?`,
		encrypted, now, id, ifMatchRevision)
	if err != nil {
		return Subscription{}, internalError(err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Subscription{}, &Error{
			Status:  http.StatusPreconditionFailed,
			Code:    "PRECONDITION_FAILED",
			Message: fmt.Sprintf("草稿版本冲突（期望 rev.%d），请刷新后重试。", ifMatchRevision),
		}
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.overrides_put", "subscription", id, row.Name, "success",
		fmt.Sprintf("更新本地覆写规则（共 %d 条）", len(normalized))); err != nil {
		return Subscription{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, internalError(err)
	}
	return s.GetSubscription(ctx, id)
}

// RotateSubscriptionToken revokes active download tokens and returns a new URL.
func (s *Service) RotateSubscriptionToken(ctx context.Context, actor, id string) (RotateTokenResponse, error) {
	row, err := s.loadSubscriptionRow(ctx, id)
	if err != nil {
		return RotateTokenResponse{}, err
	}
	rawToken, hash, mask, err := auth.NewSubscriptionToken()
	if err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	now := formatTime(s.now())
	tokenID := newID("tok_", 8)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE subscription_id = ? AND kind = 'subscription' AND revoked_at IS NULL`, now, id); err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO tokens (id, kind, subscription_id, name, token_hash, mask, scopes_json, created_at)
VALUES (?, 'subscription', ?, '', ?, ?, '[]', ?)`, tokenID, id, hash, mask, now); err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET updated_at = ? WHERE id = ?`, now, id); err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.token_rotate", "subscription", id, row.Name, "success", "轮换订阅下载令牌（旧地址已失效）"); err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return RotateTokenResponse{}, internalError(err)
	}
	sub, err := s.GetSubscription(ctx, id)
	if err != nil {
		return RotateTokenResponse{}, err
	}
	return RotateTokenResponse{Subscription: sub, OneTimeDownloadURL: s.downloadURL(rawToken, row.Slug)}, nil
}

// CreatePreview reads pinned inputs in a consistent read-only transaction,
// compiles outside the transaction, and persists an immutable preview.
func (s *Service) CreatePreview(ctx context.Context, actor, subscriptionID string) (SubscriptionPreview, error) {
	rtx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SubscriptionPreview{}, internalError(err)
	}
	row, err := s.loadSubscriptionRowWith(ctx, rtx, subscriptionID)
	if err != nil {
		_ = rtx.Rollback()
		return SubscriptionPreview{}, err
	}
	inputs, err := s.loadPreviewInputsWith(ctx, rtx, row)
	if err != nil {
		_ = rtx.Rollback()
		return SubscriptionPreview{}, err
	}
	if err := rtx.Commit(); err != nil {
		return SubscriptionPreview{}, internalError(err)
	}

	now := s.now()
	previewID := newID("prev_", 8)
	data, err := s.buildPreviewFromInputs(row, inputs, previewID, now, true)
	if err != nil {
		return SubscriptionPreview{}, err
	}
	encryptedArtifact, err := s.encrypt(data.artifact)
	if err != nil {
		return SubscriptionPreview{}, internalError(err)
	}
	diagnosticsJSON, _ := json.Marshal(data.preview.Diagnostics)
	summaryJSON, _ := json.Marshal(data.preview.ChangeSummary)
	risksJSON, _ := json.Marshal(data.preview.Risks)
	hitsJSON, _ := json.Marshal(data.preview.OverrideHits)
	// Avoid persisting diff_json in plaintext (it may contain sensitive args and is never read back).
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO previews (id, subscription_id, input_digest, artifact_digest, diagnostics_json, diff_json,
  encrypted_artifact, key_version, expires_at, created_by, created_at,
  change_summary_json, risks_json, override_hits_json, blocked, unchanged_from_active)
VALUES (?, ?, ?, ?, ?, '[]', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		previewID, subscriptionID, data.preview.InputDigest, data.preview.ArtifactDigest,
		string(diagnosticsJSON), encryptedArtifact, s.box.KeyVersion(), formatTime(data.expiresAt), actor, formatTime(now),
		string(summaryJSON), string(risksJSON), string(hitsJSON), boolToInt(data.preview.Blocked), boolToInt(data.preview.UnchangedFromActive)); err != nil {
		return SubscriptionPreview{}, internalError(err)
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM previews WHERE expires_at <= ?`, formatTime(now))
	_ = s.recordAudit(ctx, actor, "subscription.preview", "subscription", subscriptionID, row.Name, "success", "生成发布预览")
	return data.preview, nil
}

type storedPreview struct {
	ID             string
	SubscriptionID string
	InputDigest    string
	ArtifactDigest string
	Diagnostics    []DiagnosticItem
	DiffLines      []DiffLine
	Encrypted      []byte
	ExpiresAt      time.Time
	ChangeSummary  PreviewChangeSummary
	Risks          []RiskItem
	OverrideHits   []surge.OverrideHit
	Blocked        bool
	Unchanged      bool
	CreatedAt      string
}

func (s *Service) loadStoredPreview(ctx context.Context, previewID, subscriptionID string) (storedPreview, error) {
	return s.loadStoredPreviewWith(ctx, s.db, previewID, subscriptionID)
}

func (s *Service) loadStoredPreviewWith(ctx context.Context, q dbQueryer, previewID, subscriptionID string) (storedPreview, error) {
	var p storedPreview
	var diagnosticsJSON, diffJSON, summaryJSON, risksJSON, hitsJSON, expiresRaw, createdAt string
	var blocked, unchanged int
	err := q.QueryRowContext(ctx, `
SELECT id, subscription_id, input_digest, artifact_digest, diagnostics_json, diff_json, encrypted_artifact,
       expires_at, change_summary_json, risks_json, COALESCE(override_hits_json, '[]'), blocked, unchanged_from_active, created_at
FROM previews WHERE id = ? AND subscription_id = ?`, previewID, subscriptionID).Scan(
		&p.ID, &p.SubscriptionID, &p.InputDigest, &p.ArtifactDigest, &diagnosticsJSON, &diffJSON, &p.Encrypted,
		&expiresRaw, &summaryJSON, &risksJSON, &hitsJSON, &blocked, &unchanged, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storedPreview{}, conflict("PREVIEW_NOT_FOUND", "预览记录不存在或已失效，请重新生成预览")
	}
	if err != nil {
		return storedPreview{}, internalError(err)
	}
	var errParse error
	p.ExpiresAt, errParse = parseTime(expiresRaw)
	if errParse != nil {
		return storedPreview{}, internalError(errParse)
	}
	_ = json.Unmarshal([]byte(diagnosticsJSON), &p.Diagnostics)
	_ = json.Unmarshal([]byte(diffJSON), &p.DiffLines)
	_ = json.Unmarshal([]byte(summaryJSON), &p.ChangeSummary)
	_ = json.Unmarshal([]byte(risksJSON), &p.Risks)
	_ = json.Unmarshal([]byte(hitsJSON), &p.OverrideHits)
	if p.Diagnostics == nil {
		p.Diagnostics = []DiagnosticItem{}
	}
	if p.DiffLines == nil {
		p.DiffLines = []DiffLine{}
	}
	if p.Risks == nil {
		p.Risks = []RiskItem{}
	}
	if p.OverrideHits == nil {
		p.OverrideHits = []surge.OverrideHit{}
	}
	p.Blocked = blocked == 1
	p.Unchanged = unchanged == 1
	p.CreatedAt = createdAt
	return p, nil
}

// PublishRelease atomically activates a previously previewed artifact.
func (s *Service) PublishRelease(ctx context.Context, actor, subscriptionID string, req PublishRequest) (PublishResponse, error) {
	scope := "publish:" + subscriptionID
	now := s.now()
	nowStr := formatTime(now)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PublishResponse{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	reqHash := sha256Hex([]byte(req.PreviewID + "|" + req.ExpectedInputDigest + "|" + req.ExpectedArtifactDigest))
	if req.IdempotencyKey != "" {
		var cached string
		err := tx.QueryRowContext(ctx, `SELECT response_json FROM idempotency_keys WHERE scope = ? AND key = ?`, scope, req.IdempotencyKey).Scan(&cached)
		if err == nil {
			var env idempotencyEnvelope
			if json.Unmarshal([]byte(cached), &env) == nil && env.V == 1 && env.Ciphertext != "" {
				if env.ReqHash != reqHash {
					return PublishResponse{}, conflict("IDEMPOTENCY_KEY_CONFLICT", "幂等键已被用于不同的发布请求")
				}
				if rawCipher, decErr := base64.StdEncoding.DecodeString(env.Ciphertext); decErr == nil {
					if plain, openErr := s.decrypt(rawCipher); openErr == nil {
						var resp PublishResponse
						if json.Unmarshal(plain, &resp) == nil {
							return resp, nil
						}
					}
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return PublishResponse{}, internalError(err)
		}
	}
	row, err := s.loadSubscriptionRowWith(ctx, tx, subscriptionID)
	if err != nil {
		return PublishResponse{}, err
	}
	if actor == "unattended" && (row.AutoPublishPolicy != "safe" || row.ManualDraft || row.ActiveReleaseID == "") {
		return PublishResponse{}, conflict("AUTO_PUBLISH_BLOCKED", "订阅状态已变化，已停止自动发布")
	}
	stored, err := s.loadStoredPreviewWith(ctx, tx, req.PreviewID, subscriptionID)
	if err != nil {
		return PublishResponse{}, err
	}
	if !stored.ExpiresAt.After(now) {
		return PublishResponse{}, conflict("PREVIEW_EXPIRED", "当前预览已过期，请重新生成预览后再发布")
	}
	if stored.InputDigest != req.ExpectedInputDigest || stored.ArtifactDigest != req.ExpectedArtifactDigest {
		return PublishResponse{}, conflict("PREVIEW_STALE", "草稿或上游版本在预览后发生变化，已阻止使用过期预览覆盖线上发布。请刷新预览后再试。")
	}
	inputs, err := s.loadPreviewInputsWith(ctx, tx, row)
	if err != nil {
		return PublishResponse{}, err
	}
	current, err := s.buildPreviewFromInputs(row, inputs, stored.ID, now, false)
	if err != nil {
		return PublishResponse{}, err
	}
	if current.preview.InputDigest != stored.InputDigest || current.preview.ArtifactDigest != stored.ArtifactDigest {
		return PublishResponse{}, conflict("PREVIEW_STALE", "草稿或上游版本在预览后发生变化，已阻止使用过期预览覆盖线上发布。请刷新预览后再试。")
	}
	if stored.Blocked || current.preview.Blocked {
		return PublishResponse{}, unprocessable("COMPILE_BLOCKED", "草稿存在阻断级错误，无法发布，线上版本保持不变")
	}
	confirmed := make(map[string]bool, len(req.ConfirmedRiskIDs))
	for _, id := range req.ConfirmedRiskIDs {
		confirmed[id] = true
	}
	for _, risk := range stored.Risks {
		if !confirmed[risk.ID] {
			return PublishResponse{}, unprocessable("RISK_CONFIRMATION_REQUIRED", "存在尚未确认的风险项，请逐项勾选确认")
		}
	}
	for _, risk := range current.preview.Risks {
		if !confirmed[risk.ID] {
			return PublishResponse{}, unprocessable("RISK_CONFIRMATION_REQUIRED", "存在尚未确认的风险项，请逐项勾选确认")
		}
	}

	if inputs.active != nil && stored.ArtifactDigest != "" && inputs.active.SHA256 == stored.ArtifactDigest {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET updated_at = ?, manual_draft = 0 WHERE id = ?`, nowStr, subscriptionID); err != nil {
			return PublishResponse{}, internalError(err)
		}
		if err := s.recordAuditWith(ctx, tx, actor, "subscription.release_skip_duplicate", "subscription", subscriptionID, row.Name, "success", "产物哈希与当前线上版本一致，跳过重复发布"); err != nil {
			return PublishResponse{}, internalError(err)
		}
		updatedRow, err := s.loadSubscriptionRowWith(ctx, tx, subscriptionID)
		if err != nil {
			return PublishResponse{}, err
		}
		sub, err := s.hydrateSubscriptionWith(ctx, tx, updatedRow)
		if err != nil {
			return PublishResponse{}, err
		}
		activeCopy := *inputs.active
		activeCopy = s.maskReleaseRecordWith(ctx, tx, activeCopy)
		resp := PublishResponse{Subscription: sub, Release: &activeCopy, SkippedDuplicate: true}
		s.cacheIdempotencyWith(ctx, tx, scope, req.IdempotencyKey, reqHash, resp)
		if err := tx.Commit(); err != nil {
			return PublishResponse{}, internalError(err)
		}
		return resp, nil
	}

	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM releases WHERE subscription_id = ?`, subscriptionID).Scan(&seq); err != nil {
		return PublishResponse{}, internalError(err)
	}
	releaseID := fmt.Sprintf("rel_%s_%d_%s", row.Slug, seq, randomHex(2))
	snapshotJSON, _ := json.Marshal(current.inputSnapshot)
	encryptedSnapshot, err := s.encrypt(snapshotJSON)
	if err != nil {
		return PublishResponse{}, internalError(err)
	}
	// Strip effective argument values from unencrypted source_versions_json metadata.
	sourceVersions, _ := json.Marshal(summarizeSourceVersions(current.inputSnapshot))
	if _, err := tx.ExecContext(ctx, `
INSERT INTO releases (id, subscription_id, seq, encrypted_artifact, encrypted_input_snapshot, key_version,
  sha256, source_versions_json, pinned, created_by, rollback_from_release_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, NULL, ?)`,
		releaseID, subscriptionID, seq, stored.Encrypted, encryptedSnapshot, s.box.KeyVersion(), stored.ArtifactDigest, string(sourceVersions), actor, nowStr); err != nil {
		return PublishResponse{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET active_release_id = ?, last_published_at = ?, manual_draft = 0, updated_at = ? WHERE id = ?`,
		releaseID, nowStr, nowStr, subscriptionID); err != nil {
		return PublishResponse{}, internalError(err)
	}
	if err := s.pruneReleases(ctx, tx, subscriptionID, releaseID); err != nil {
		return PublishResponse{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.release_publish", "subscription", subscriptionID, row.Name, "success",
		fmt.Sprintf("原子发布版本 #%d（SHA-256 %s）", seq, shortSHA(stored.ArtifactDigest))); err != nil {
		return PublishResponse{}, internalError(err)
	}
	updatedRow, err := s.loadSubscriptionRowWith(ctx, tx, subscriptionID)
	if err != nil {
		return PublishResponse{}, err
	}
	sub, err := s.hydrateSubscriptionWith(ctx, tx, updatedRow)
	if err != nil {
		return PublishResponse{}, err
	}
	rel, err := s.loadReleaseRecordWith(ctx, tx, releaseID)
	if err != nil {
		return PublishResponse{}, err
	}
	rel = s.maskReleaseRecordWith(ctx, tx, rel)
	resp := PublishResponse{Subscription: sub, Release: &rel, SkippedDuplicate: false}
	s.cacheIdempotencyWith(ctx, tx, scope, req.IdempotencyKey, reqHash, resp)
	_, _ = tx.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE created_at <= ?`, formatTime(now.Add(-24*time.Hour)))
	if err := tx.Commit(); err != nil {
		return PublishResponse{}, internalError(err)
	}
	if actor != "unattended" {
		s.dispatchNotification(notify.EventPublish, "订阅已发布", fmt.Sprintf("%s 已发布第 %d 版", row.Name, seq))
	}
	return resp, nil
}

// pruneReleases removes old releases beyond RetainReleases while preserving the
// active release, pinned releases, and releases referenced by rollback records.
func (s *Service) pruneReleases(ctx context.Context, tx *sql.Tx, subscriptionID, activeID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, pinned FROM releases WHERE subscription_id = ? ORDER BY seq DESC`, subscriptionID)
	if err != nil {
		return err
	}
	type relInfo struct {
		id     string
		pinned bool
	}
	releases := make([]relInfo, 0)
	for rows.Next() {
		var info relInfo
		var pinned int
		if err := rows.Scan(&info.id, &pinned); err != nil {
			_ = rows.Close()
			return err
		}
		info.pinned = pinned == 1
		releases = append(releases, info)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	refRows, err := tx.QueryContext(ctx, `
SELECT DISTINCT rollback_from_release_id FROM releases
WHERE subscription_id = ? AND rollback_from_release_id IS NOT NULL AND rollback_from_release_id <> ''`, subscriptionID)
	if err != nil {
		return err
	}
	referenced := make(map[string]bool)
	for refRows.Next() {
		var refID string
		if err := refRows.Scan(&refID); err != nil {
			_ = refRows.Close()
			return err
		}
		referenced[refID] = true
	}
	err = refRows.Err()
	_ = refRows.Close()
	if err != nil {
		return err
	}
	for idx, rel := range releases {
		if idx < s.retainReleases || rel.pinned || rel.id == activeID || referenced[rel.id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM releases WHERE id = ?`, rel.id); err != nil {
			return err
		}
	}
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func (s *Service) cacheIdempotencyWith(ctx context.Context, q dbQueryer, scope, key, reqHash string, resp PublishResponse) {
	if strings.TrimSpace(key) == "" {
		return
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		return
	}
	cipherBytes, err := s.encrypt(encoded)
	if err != nil {
		return
	}
	envJSON, err := json.Marshal(idempotencyEnvelope{
		V:          1,
		ReqHash:    reqHash,
		Ciphertext: base64.StdEncoding.EncodeToString(cipherBytes),
	})
	if err != nil {
		return
	}
	_, _ = q.ExecContext(ctx, `
INSERT INTO idempotency_keys (scope, key, response_json, created_at) VALUES (?, ?, ?, ?)
ON CONFLICT(scope, key) DO UPDATE SET response_json = excluded.response_json, created_at = excluded.created_at`,
		scope, key, string(envJSON), formatTime(s.now()))
}

func (s *Service) loadSensitiveArgsMapWith(ctx context.Context, q dbQueryer, instanceIDs []string) map[string]map[string]bool {
	out := make(map[string]map[string]bool)
	seen := make(map[string]bool, len(instanceIDs))
	for _, id := range instanceIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var sensJSON string
		if err := q.QueryRowContext(ctx, `SELECT COALESCE(sensitive_args_json, '[]') FROM instances WHERE id = ?`, id).Scan(&sensJSON); err != nil {
			continue
		}
		var list []string
		if json.Unmarshal([]byte(sensJSON), &list) != nil || len(list) == 0 {
			continue
		}
		m := make(map[string]bool, len(list))
		for _, name := range list {
			m[name] = true
		}
		out[id] = m
	}
	return out
}

func (s *Service) maskReleaseRecordsWith(ctx context.Context, q dbQueryer, records []ReleaseRecord) []ReleaseRecord {
	if len(records) == 0 {
		return records
	}
	ids := make([]string, 0)
	for _, rec := range records {
		for _, snap := range rec.InputSnapshot {
			ids = append(ids, snap.InstanceID)
		}
	}
	sensMap := s.loadSensitiveArgsMapWith(ctx, q, ids)
	if len(sensMap) == 0 {
		return records
	}
	for ri := range records {
		for si := range records[ri].InputSnapshot {
			sens := sensMap[records[ri].InputSnapshot[si].InstanceID]
			if len(sens) == 0 || len(records[ri].InputSnapshot[si].EffectiveArgs) == 0 {
				continue
			}
			masked := make(map[string]string, len(records[ri].InputSnapshot[si].EffectiveArgs))
			for k, v := range records[ri].InputSnapshot[si].EffectiveArgs {
				if sens[k] && v != "" {
					masked[k] = sensitiveMask
				} else {
					masked[k] = v
				}
			}
			records[ri].InputSnapshot[si].EffectiveArgs = masked
		}
	}
	return records
}

func (s *Service) maskReleaseRecordWith(ctx context.Context, q dbQueryer, rec ReleaseRecord) ReleaseRecord {
	return s.maskReleaseRecordsWith(ctx, q, []ReleaseRecord{rec})[0]
}

const releaseSelectQuery = `
SELECT r.id, r.subscription_id, r.seq, r.sha256, r.encrypted_artifact, r.encrypted_input_snapshot,
       r.pinned, r.created_by, r.rollback_from_release_id, COALESCE(rr.seq, 0), r.created_at
FROM releases r LEFT JOIN releases rr ON rr.id = r.rollback_from_release_id`

func (s *Service) scanRelease(scanner interface{ Scan(dest ...any) error }) (ReleaseRecord, error) {
	var rec ReleaseRecord
	var encryptedArtifact, encryptedSnapshot []byte
	var rollbackID sql.NullString
	var rollbackSeq int
	var pinned int
	var artifact string
	err := scanner.Scan(&rec.ID, &rec.SubscriptionID, &rec.Seq, &rec.SHA256, &encryptedArtifact, &encryptedSnapshot,
		&pinned, &rec.CreatedBy, &rollbackID, &rollbackSeq, &rec.CreatedAt)
	if err != nil {
		return ReleaseRecord{}, err
	}
	rec.Pinned = pinned == 1
	rec.CreatedAt = normalizeTime(rec.CreatedAt)
	if rollbackID.Valid && rollbackID.String != "" {
		id := rollbackID.String
		rec.RollbackFromReleaseID = &id
		if rollbackSeq > 0 {
			seqCopy := rollbackSeq
			rec.RollbackFromSeq = &seqCopy
		}
	}
	artifact, err = s.decryptString(encryptedArtifact)
	if err != nil {
		return ReleaseRecord{}, err
	}
	rec.Artifact = artifact
	snapshotBytes, err := s.decrypt(encryptedSnapshot)
	if err != nil {
		return ReleaseRecord{}, err
	}
	rec.InputSnapshot = []ReleaseInputSnapshotItem{}
	if len(snapshotBytes) > 0 {
		_ = json.Unmarshal(snapshotBytes, &rec.InputSnapshot)
	}
	for i := range rec.InputSnapshot {
		if rec.InputSnapshot[i].EffectiveArgs == nil {
			rec.InputSnapshot[i].EffectiveArgs = map[string]string{}
		}
	}
	return rec, nil
}

func (s *Service) loadReleaseRecord(ctx context.Context, releaseID string) (ReleaseRecord, error) {
	return s.loadReleaseRecordWith(ctx, s.db, releaseID)
}

func (s *Service) loadReleaseRecordWith(ctx context.Context, q dbQueryer, releaseID string) (ReleaseRecord, error) {
	rec, err := s.scanRelease(q.QueryRowContext(ctx, releaseSelectQuery+` WHERE r.id = ?`, releaseID))
	if errors.Is(err, sql.ErrNoRows) {
		return ReleaseRecord{}, notFound("RELEASE_NOT_FOUND", "未找到指定发布记录")
	}
	if err != nil {
		return ReleaseRecord{}, internalError(err)
	}
	return rec, nil
}

// ListReleases returns releases for a subscription newest first.
func (s *Service) ListReleases(ctx context.Context, subscriptionID string) ([]ReleaseRecord, error) {
	records, _, err := s.ListReleasesPaged(ctx, subscriptionID, 0, 0)
	return records, err
}

// ListReleasesPaged returns releases for a subscription newest first and total count before pagination.
func (s *Service) ListReleasesPaged(ctx context.Context, subscriptionID string, limit, offset int) ([]ReleaseRecord, int, error) {
	if _, err := s.loadSubscriptionRow(ctx, subscriptionID); err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM releases WHERE subscription_id = ?`, subscriptionID).Scan(&total); err != nil {
		return nil, 0, internalError(err)
	}
	query := releaseSelectQuery + ` WHERE r.subscription_id = ? ORDER BY r.seq DESC`
	args := []any{subscriptionID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		if offset < 0 {
			offset = 0
		}
		args = append(args, limit, offset)
	} else if offset > 0 {
		query += ` LIMIT -1 OFFSET ?`
		args = append(args, offset)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, internalError(err)
	}
	defer func() { _ = rows.Close() }()
	records := make([]ReleaseRecord, 0)
	for rows.Next() {
		rec, err := s.scanRelease(rows)
		if err != nil {
			return nil, 0, internalError(err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, internalError(err)
	}
	records = s.maskReleaseRecordsWith(ctx, s.db, records)
	return records, total, nil
}

// TogglePinRelease toggles pinned state of a release.
func (s *Service) TogglePinRelease(ctx context.Context, actor, subscriptionID, releaseID string) (ReleaseRecord, error) {
	if _, err := s.loadSubscriptionRow(ctx, subscriptionID); err != nil {
		return ReleaseRecord{}, err
	}
	rec, err := s.loadReleaseRecord(ctx, releaseID)
	if err != nil {
		return ReleaseRecord{}, err
	}
	if rec.SubscriptionID != subscriptionID {
		return ReleaseRecord{}, notFound("RELEASE_NOT_FOUND", "未找到指定发布记录")
	}
	newPinned := !rec.Pinned
	if _, err := s.db.ExecContext(ctx, `UPDATE releases SET pinned = ? WHERE id = ?`, boolToInt(newPinned), releaseID); err != nil {
		return ReleaseRecord{}, internalError(err)
	}
	detail := fmt.Sprintf("已固定版本 #%d", rec.Seq)
	action := "release.pin"
	if !newPinned {
		detail = fmt.Sprintf("已取消固定版本 #%d", rec.Seq)
		action = "release.unpin"
	}
	_ = s.recordAudit(ctx, actor, action, "release", releaseID, fmt.Sprintf("版本 #%d", rec.Seq), "success", detail)
	updated, err := s.loadReleaseRecord(ctx, releaseID)
	if err != nil {
		return ReleaseRecord{}, err
	}
	updated = s.maskReleaseRecordWith(ctx, s.db, updated)
	return updated, nil
}

// RollbackSubscription copies a historical artifact into a new active release.
func (s *Service) RollbackSubscription(ctx context.Context, actor, subscriptionID, targetReleaseID string) (RollbackResponse, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RollbackResponse{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	row, err := s.loadSubscriptionRowWith(ctx, tx, subscriptionID)
	if err != nil {
		return RollbackResponse{}, err
	}
	target, err := s.loadReleaseRecordWith(ctx, tx, targetReleaseID)
	if err != nil {
		return RollbackResponse{}, err
	}
	if target.SubscriptionID != subscriptionID {
		return RollbackResponse{}, notFound("RELEASE_NOT_FOUND", "未找到目标回滚版本")
	}
	var encryptedArtifact, encryptedSnapshot []byte
	var sha, sourceVersions string
	err = tx.QueryRowContext(ctx, `
SELECT encrypted_artifact, encrypted_input_snapshot, sha256, source_versions_json
FROM releases WHERE id = ?`, targetReleaseID).Scan(&encryptedArtifact, &encryptedSnapshot, &sha, &sourceVersions)
	if err != nil {
		return RollbackResponse{}, internalError(err)
	}
	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM releases WHERE subscription_id = ?`, subscriptionID).Scan(&seq); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	releaseID := fmt.Sprintf("rel_%s_%d_%s", row.Slug, seq, randomHex(2))
	now := formatTime(s.now())
	if _, err := tx.ExecContext(ctx, `
INSERT INTO releases (id, subscription_id, seq, encrypted_artifact, encrypted_input_snapshot, key_version,
  sha256, source_versions_json, pinned, created_by, rollback_from_release_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		releaseID, subscriptionID, seq, encryptedArtifact, encryptedSnapshot, s.box.KeyVersion(), sha, sourceVersions, actor, targetReleaseID, now); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE subscriptions SET active_release_id = ?, auto_publish_policy = 'paused', last_published_at = ?, updated_at = ? WHERE id = ?`,
		releaseID, now, now, subscriptionID); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	if err := s.pruneReleases(ctx, tx, subscriptionID, releaseID); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "subscription.rollback", "subscription", subscriptionID, row.Name, "success",
		fmt.Sprintf("从版本 #%d 回滚生成新发布 #%d，已暂停自动发布并保留当前草稿", target.Seq, seq)); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return RollbackResponse{}, internalError(err)
	}
	s.dispatchNotification(notify.EventRollback, "订阅已回滚", fmt.Sprintf("%s 已从第 %d 版回滚为第 %d 版，并暂停自动发布", row.Name, target.Seq, seq))
	sub, err := s.GetSubscription(ctx, subscriptionID)
	if err != nil {
		return RollbackResponse{}, err
	}
	newRelease, err := s.loadReleaseRecord(ctx, releaseID)
	if err != nil {
		return RollbackResponse{}, err
	}
	newRelease = s.maskReleaseRecordWith(ctx, s.db, newRelease)
	return RollbackResponse{Subscription: sub, Release: newRelease}, nil
}

func etagMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	if strings.TrimSpace(header) == etag {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == etag || candidate == "*" {
			return true
		}
	}
	return false
}

// DownloadByToken returns the active artifact for a subscription download token.
func (s *Service) DownloadByToken(ctx context.Context, rawToken, slug, ifNoneMatch string) (DownloadResult, error) {
	if strings.TrimSpace(rawToken) == "" {
		return DownloadResult{}, notFound("SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
	}
	var tokenID, subscriptionID, subscriptionSlug, activeReleaseID string
	var expiresAt, revokedAt sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT t.id, t.expires_at, t.revoked_at, s.id, s.slug, COALESCE(s.active_release_id, '')
FROM tokens t JOIN subscriptions s ON s.id = t.subscription_id
WHERE t.token_hash = ? AND t.kind = 'subscription'`, auth.HashToken(rawToken)).Scan(
		&tokenID, &expiresAt, &revokedAt, &subscriptionID, &subscriptionSlug, &activeReleaseID)
	if errors.Is(err, sql.ErrNoRows) {
		return DownloadResult{}, notFound("SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
	}
	if err != nil {
		return DownloadResult{}, internalError(err)
	}
	if revokedAt.Valid {
		return DownloadResult{}, notFound("SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
	}
	if expiresAt.Valid && expiresAt.String != "" {
		exp, err := parseTime(expiresAt.String)
		if err != nil || !exp.After(s.now()) {
			return DownloadResult{}, notFound("SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
		}
	}
	if subscriptionSlug != slug {
		return DownloadResult{}, notFound("SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
	}
	if activeReleaseID == "" {
		return DownloadResult{}, notFound("NO_ACTIVE_RELEASE", "订阅尚未发布")
	}
	release, err := s.loadReleaseRecord(ctx, activeReleaseID)
	if err != nil {
		return DownloadResult{}, err
	}
	etag := `"` + release.SHA256 + `"`
	now := formatTime(s.now())
	if etagMatches(ifNoneMatch, etag) {
		_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, now, tokenID)
		if _, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET last_downloaded_at = ? WHERE id = ?`, now, subscriptionID); err != nil {
			return DownloadResult{}, internalError(err)
		}
		return DownloadResult{NotModified: true, ETag: etag, SHA256: release.SHA256}, nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, now, tokenID); err != nil {
		return DownloadResult{}, internalError(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET last_downloaded_at = ? WHERE id = ?`, now, subscriptionID); err != nil {
		return DownloadResult{}, internalError(err)
	}
	return DownloadResult{Artifact: []byte(release.Artifact), ETag: etag, SHA256: release.SHA256}, nil
}
