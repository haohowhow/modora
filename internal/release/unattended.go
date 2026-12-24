package release

import (
	"context"
	"strings"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/jobs"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/unattended"
)

type sourceRefreshRunner struct {
	svc *Service
}

func (r *sourceRefreshRunner) Name() string { return "source-refresh" }

func (r *sourceRefreshRunner) Run(ctx context.Context) ([]unattended.Decision, error) {
	rows, err := r.svc.db.QueryContext(ctx, `
SELECT DISTINCT s.id
FROM sources s JOIN instances i ON i.source_id = s.id
WHERE s.kind = 'url' AND i.archived_at IS NULL
  AND (s.next_check_at IS NULL OR s.next_check_at = '' OR s.next_check_at <= ?)
ORDER BY s.id ASC`, formatTime(r.svc.now()))
	if err != nil {
		return nil, err
	}
	sourceIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		sourceIDs = append(sourceIDs, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}

	decisions := make([]unattended.Decision, len(sourceIDs))
	tasks := make([]func(context.Context) error, len(sourceIDs))
	for i, sourceID := range sourceIDs {
		i, sourceID := i, sourceID
		tasks[i] = func(taskCtx context.Context) error {
			now := r.svc.now()
			outcome, err := r.svc.checkSource(taskCtx, "unattended", sourceID)
			if err != nil {
				reason := "UPSTREAM_ERROR"
				if relErr, ok := err.(*Error); ok {
					reason = relErr.Code
				}
				r.svc.dispatchNotification(notify.EventError, "上游模块检查失败", sourceID+"："+err.Error())
				decisions[i] = unattended.Decision{
					TargetType:  "source",
					TargetID:    sourceID,
					TargetLabel: sourceID,
					Outcome:     unattended.OutcomeFailed,
					ReasonCode:  reason,
					RiskFlags:   []string{},
					Detail:      map[string]any{"error": err.Error()},
					CreatedAt:   now,
				}
				return nil
			}
			if outcome.Candidate == nil {
				reason := "NO_CHANGE"
				if outcome.NotModified {
					reason = "NOT_MODIFIED"
				}
				decisions[i] = unattended.Decision{
					TargetType:  "source",
					TargetID:    sourceID,
					TargetLabel: sourceID,
					Outcome:     unattended.OutcomeNoop,
					ReasonCode:  reason,
					RiskFlags:   []string{},
					CreatedAt:   now,
				}
				return nil
			}
			flags := outcome.Candidate.RiskFlags
			if flags == nil {
				flags = []string{}
			}
			if len(flags) > 0 && !unattended.DirectUpdate(ctx) {
				decisions[i] = unattended.Decision{
					TargetType:  "source",
					TargetID:    sourceID,
					TargetLabel: sourceID,
					Outcome:     unattended.OutcomePaused,
					ReasonCode:  "RISK_REVIEW_REQUIRED",
					RiskFlags:   append([]string{}, flags...),
					Detail:      map[string]any{"versionId": outcome.Candidate.VersionID, "summary": outcome.Candidate.Summary},
					CreatedAt:   now,
				}
				return nil
			}
			versionID := outcome.Candidate.VersionID
			// Promote the checked version for all instances sharing this source.
			var instanceID string
			err = r.svc.db.QueryRowContext(taskCtx, `SELECT id FROM instances WHERE source_id = ? AND archived_at IS NULL ORDER BY created_at ASC LIMIT 1`, sourceID).Scan(&instanceID)
			if err == nil {
				_, err = r.svc.acceptModuleCandidate(taskCtx, "unattended", instanceID, versionID)
			}
			if err != nil {
				decisions[i] = unattended.Decision{
					TargetType:  "source",
					TargetID:    sourceID,
					TargetLabel: sourceID,
					Outcome:     unattended.OutcomeFailed,
					ReasonCode:  "ACCEPT_CANDIDATE_FAILED",
					RiskFlags:   flags,
					Detail:      map[string]any{"error": err.Error()},
					CreatedAt:   now,
				}
				return nil
			}
			reason := "SAFE_SOURCE_UPDATE"
			if len(flags) > 0 {
				reason = "DIRECT_SOURCE_UPDATE"
			}
			decisions[i] = unattended.Decision{
				TargetType:  "source",
				TargetID:    sourceID,
				TargetLabel: sourceID,
				Outcome:     unattended.OutcomePublished,
				ReasonCode:  reason,
				RiskFlags:   flags,
				Detail:      map[string]any{"versionId": versionID},
				CreatedAt:   now,
			}
			return nil
		}
	}
	errs := jobs.NewScheduler(r.svc.checkInterval, fetch.DefaultConcurrency).RunConcurrent(ctx, tasks)
	out := make([]unattended.Decision, 0, len(decisions))
	for i, d := range decisions {
		if d.Outcome != "" {
			out = append(out, d)
			continue
		}
		if errs[i] != nil {
			out = append(out, unattended.Decision{
				TargetType:  "source",
				TargetID:    sourceIDs[i],
				TargetLabel: sourceIDs[i],
				Outcome:     unattended.OutcomeFailed,
				ReasonCode:  "TASK_ERROR",
				RiskFlags:   []string{},
				Detail:      map[string]any{"error": errs[i].Error()},
				CreatedAt:   r.svc.now(),
			})
		}
	}
	return out, nil
}

type autoPublishRunner struct {
	svc *Service
}

func (r *autoPublishRunner) Name() string { return "auto-publish" }

func (r *autoPublishRunner) Run(ctx context.Context) ([]unattended.Decision, error) {
	rows, err := r.svc.db.QueryContext(ctx, `SELECT id FROM subscriptions WHERE auto_publish_policy = 'safe' ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	subIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		subIDs = append(subIDs, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	decisions := make([]unattended.Decision, 0)
	for _, subID := range subIDs {
		now := r.svc.now()
		row, err := r.svc.loadSubscriptionRow(ctx, subID)
		if err != nil {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: subID,
				Outcome: unattended.OutcomeFailed, ReasonCode: "LOAD_FAILED", RiskFlags: []string{},
				Detail: map[string]any{"error": err.Error()}, CreatedAt: now,
			})
			continue
		}
		if row.ActiveReleaseID == "" {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeSkipped, ReasonCode: "NO_ACTIVE_RELEASE", RiskFlags: []string{},
				CreatedAt: now,
			})
			continue
		}
		active, err := r.svc.loadReleaseRecord(ctx, row.ActiveReleaseID)
		if err != nil {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeFailed, ReasonCode: "LOAD_RELEASE_FAILED", RiskFlags: []string{},
				Detail: map[string]any{"error": err.Error()}, CreatedAt: now,
			})
			continue
		}
		data, err := r.svc.compilePreviewData(ctx, row, "", now)
		if err != nil {
			r.svc.dispatchNotification(notify.EventError, "自动发布编译失败", row.Name+"："+err.Error())
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeFailed, ReasonCode: "COMPILE_FAILED", RiskFlags: []string{},
				Detail: map[string]any{"error": err.Error()}, CreatedAt: now,
			})
			continue
		}
		if data.preview.Blocked {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeSkipped, ReasonCode: "DRAFT_BLOCKED", RiskFlags: []string{},
				Detail: map[string]any{"diagnostics": len(data.preview.Diagnostics)}, CreatedAt: now,
			})
			continue
		}
		if active.SHA256 == data.preview.ArtifactDigest {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeNoop, ReasonCode: "NO_CHANGE", RiskFlags: []string{},
				CreatedAt: now,
			})
			continue
		}
		assessment := unattended.AssessChange(active.Artifact, string(data.artifact))
		riskFlagSet := make(map[string]bool)
		riskFlags := make([]string, 0)
		addFlag := func(flag string) {
			if flag != "" && !riskFlagSet[flag] {
				riskFlagSet[flag] = true
				riskFlags = append(riskFlags, flag)
			}
		}
		for _, risk := range assessment.Risks {
			addFlag(string(risk.Code))
		}
		_, unconfirmed := classifyAutoPublishRisks(active, data.preview.Risks)
		for _, flag := range unconfirmed {
			addFlag(flag)
		}
		if len(riskFlags) > 0 && !unattended.DirectUpdate(ctx) {
			nowStr := formatTime(now)
			if _, err := r.svc.db.ExecContext(ctx, `UPDATE subscriptions SET auto_publish_policy = 'paused', updated_at = ? WHERE id = ?`, nowStr, subID); err != nil {
				return nil, err
			}
			_ = r.svc.recordAudit(ctx, "unattended", "subscription.auto_pause", "subscription", subID, row.Name, "blocked",
				"检测到风险变更，已暂停自动发布："+strings.Join(riskFlags, ", "))
			r.svc.dispatchNotification(notify.EventAutoPause, "自动发布已暂停", row.Name+" 检测到风险变更："+strings.Join(riskFlags, ", "))
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomePaused, ReasonCode: "RISK_DETECTED", RiskFlags: riskFlags,
				Detail: map[string]any{"summary": "检测到风险变更，已暂停自动发布"}, CreatedAt: now,
			})
			continue
		}
		if row.ManualDraft {
			nowStr := formatTime(now)
			if _, err := r.svc.db.ExecContext(ctx, `UPDATE subscriptions SET auto_publish_policy = 'paused', updated_at = ? WHERE id = ?`, nowStr, subID); err != nil {
				return nil, err
			}
			_ = r.svc.recordAudit(ctx, "unattended", "subscription.auto_pause", "subscription", subID, row.Name, "blocked",
				"存在未发布的人工草稿，已暂停自动发布")
			r.svc.dispatchNotification(notify.EventAutoPause, "自动发布已暂停", row.Name+" 存在未发布的人工草稿")
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomePaused, ReasonCode: "MANUAL_DRAFT_PENDING", RiskFlags: []string{},
				Detail: map[string]any{"summary": "存在未发布的人工草稿，已暂停自动发布"}, CreatedAt: now,
			})
			continue
		}
		preview, err := r.svc.CreatePreview(ctx, "unattended", subID)
		if err != nil {
			r.svc.dispatchNotification(notify.EventError, "自动发布预览失败", row.Name+"："+err.Error())
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeFailed, ReasonCode: "PREVIEW_FAILED", RiskFlags: []string{},
				Detail: map[string]any{"error": err.Error()}, CreatedAt: now,
			})
			continue
		}
		// Re-check manual draft marker and content risk assessment on the persisted
		// preview to close the race window between initial compile and CreatePreview.
		freshRow, freshErr := r.svc.loadSubscriptionRow(ctx, subID)
		if freshErr != nil {
			r.svc.dispatchNotification(notify.EventError, "自动发布校验失败", row.Name+"："+freshErr.Error())
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeFailed, ReasonCode: "LOAD_FAILED", RiskFlags: []string{},
				Detail: map[string]any{"error": freshErr.Error()}, CreatedAt: now,
			})
			continue
		}
		if freshRow.AutoPublishPolicy != "safe" {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: freshRow.Name,
				Outcome: unattended.OutcomeSkipped, ReasonCode: "POLICY_CHANGED", RiskFlags: []string{},
				CreatedAt: now,
			})
			continue
		}
		reAssessment := unattended.AssessChange(active.Artifact, preview.Artifact)
		confirmed, previewUnconfirmed := classifyAutoPublishRisks(active, preview.Risks)
		seenUnconf := make(map[string]bool, len(previewUnconfirmed))
		for _, f := range previewUnconfirmed {
			seenUnconf[f] = true
		}
		for _, risk := range reAssessment.Risks {
			code := string(risk.Code)
			if code != "" && !seenUnconf[code] {
				seenUnconf[code] = true
				previewUnconfirmed = append(previewUnconfirmed, code)
			}
		}
		if len(previewUnconfirmed) > 0 && !unattended.DirectUpdate(ctx) {
			nowStr := formatTime(now)
			if _, err := r.svc.db.ExecContext(ctx, `UPDATE subscriptions SET auto_publish_policy = 'paused', updated_at = ? WHERE id = ?`, nowStr, subID); err != nil {
				return nil, err
			}
			_ = r.svc.recordAudit(ctx, "unattended", "subscription.auto_pause", "subscription", subID, freshRow.Name, "blocked",
				"检测到风险变更，已暂停自动发布："+strings.Join(previewUnconfirmed, ", "))
			r.svc.dispatchNotification(notify.EventAutoPause, "自动发布已暂停", freshRow.Name+" 检测到风险变更："+strings.Join(previewUnconfirmed, ", "))
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: freshRow.Name,
				Outcome: unattended.OutcomePaused, ReasonCode: "RISK_DETECTED", RiskFlags: previewUnconfirmed,
				Detail: map[string]any{"summary": "检测到风险变更，已暂停自动发布"}, CreatedAt: now,
			})
			continue
		}
		if freshRow.ManualDraft {
			nowStr := formatTime(now)
			if _, err := r.svc.db.ExecContext(ctx, `UPDATE subscriptions SET auto_publish_policy = 'paused', updated_at = ? WHERE id = ?`, nowStr, subID); err != nil {
				return nil, err
			}
			_ = r.svc.recordAudit(ctx, "unattended", "subscription.auto_pause", "subscription", subID, freshRow.Name, "blocked",
				"存在未发布的人工草稿，已暂停自动发布")
			r.svc.dispatchNotification(notify.EventAutoPause, "自动发布已暂停", freshRow.Name+" 存在未发布的人工草稿")
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: freshRow.Name,
				Outcome: unattended.OutcomePaused, ReasonCode: "MANUAL_DRAFT_PENDING", RiskFlags: []string{},
				Detail: map[string]any{"summary": "存在未发布的人工草稿，已暂停自动发布"}, CreatedAt: now,
			})
			continue
		}
		reason := "SAFE_AUTO_PUBLISH"
		if len(previewUnconfirmed) > 0 {
			reason = "DIRECT_AUTO_PUBLISH"
			confirmed = make([]string, 0, len(preview.Risks))
			for _, risk := range preview.Risks {
				confirmed = append(confirmed, risk.ID)
			}
		}
		resp, err := r.svc.PublishRelease(ctx, "unattended", subID, PublishRequest{
			PreviewID:              preview.ID,
			ExpectedInputDigest:    preview.InputDigest,
			ExpectedArtifactDigest: preview.ArtifactDigest,
			ConfirmedRiskIDs:       confirmed,
			IdempotencyKey:         "auto:" + preview.ID,
		})
		if err != nil {
			r.svc.dispatchNotification(notify.EventError, "自动发布失败", freshRow.Name+"："+err.Error())
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: freshRow.Name,
				Outcome: unattended.OutcomeFailed, ReasonCode: "PUBLISH_FAILED", RiskFlags: previewUnconfirmed,
				Detail: map[string]any{"error": err.Error()}, CreatedAt: now,
			})
			continue
		}
		if resp.SkippedDuplicate {
			decisions = append(decisions, unattended.Decision{
				TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
				Outcome: unattended.OutcomeNoop, ReasonCode: "DUPLICATE", RiskFlags: []string{},
				CreatedAt: now,
			})
			continue
		}
		detail := map[string]any{}
		if resp.Release != nil {
			detail["seq"] = resp.Release.Seq
			detail["releaseId"] = resp.Release.ID
			r.svc.dispatchNotification(notify.EventAutoPublish, "订阅已自动发布", row.Name+" 已自动发布新版本")
		}
		decisions = append(decisions, unattended.Decision{
			TargetType: "subscription", TargetID: subID, TargetLabel: row.Name,
			Outcome: unattended.OutcomePublished, ReasonCode: reason, RiskFlags: previewUnconfirmed,
			Detail: detail, CreatedAt: now,
		})
	}
	return decisions, nil
}

// SourceRefreshRunner returns the unattended runner that refreshes URL sources.
func (s *Service) SourceRefreshRunner() unattended.Runner {
	return &sourceRefreshRunner{svc: s}
}

// AutoPublishRunner returns the unattended runner that safely publishes changes.
func (s *Service) AutoPublishRunner() unattended.Runner {
	return &autoPublishRunner{svc: s}
}

func classifyAutoPublishRisks(active ReleaseRecord, risks []RiskItem) (confirmedIDs []string, unconfirmedCodes []string) {
	existingNonEmpty := make(map[string]bool)
	for _, item := range active.InputSnapshot {
		for argName, val := range item.EffectiveArgs {
			if val != "" {
				existingNonEmpty["risk-sens-"+item.InstanceID+"-"+argName] = true
			}
		}
	}
	confirmedIDs = make([]string, 0)
	unconfirmedCodes = make([]string, 0)
	seenCodes := make(map[string]bool)
	for _, risk := range risks {
		if risk.Code == "SENSITIVE_ARG_IN_ARTIFACT" && existingNonEmpty[risk.ID] {
			confirmedIDs = append(confirmedIDs, risk.ID)
			continue
		}
		if !seenCodes[risk.Code] {
			seenCodes[risk.Code] = true
			unconfirmedCodes = append(unconfirmedCodes, risk.Code)
		}
	}
	return confirmedIDs, unconfirmedCodes
}
