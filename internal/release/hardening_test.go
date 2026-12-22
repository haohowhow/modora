package release

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/notify"
)

func TestComputeDiffLargeInputBounded(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 0; i < 30000; i++ {
		if i == 15000 {
			oldB.WriteString("DOMAIN,old.example.com,DIRECT\n")
			newB.WriteString("DOMAIN,new.example.com,REJECT\n")
			continue
		}
		line := fmt.Sprintf("DOMAIN,host-%d.example.com,DIRECT\n", i)
		oldB.WriteString(line)
		newB.WriteString(line)
	}
	start := time.Now()
	diff := computeDiff(oldB.String(), newB.String())
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("computeDiff took too long: %v", elapsed)
	}
	if len(diff) == 0 {
		t.Fatal("expected non-empty diff")
	}

	// Force LCS cell limit fallback (>2M cells) and ensure it still returns a deterministic diff.
	var fbOld, fbNew strings.Builder
	for i := 0; i < 1600; i++ {
		fbOld.WriteString(fmt.Sprintf("OLD,%d\n", i))
		fbNew.WriteString(fmt.Sprintf("NEW,%d\n", i))
	}
	fb := computeDiff(strings.TrimSuffix(fbOld.String(), "\n"), strings.TrimSuffix(fbNew.String(), "\n"))
	if len(fb) != 3200 {
		t.Fatalf("fallback diff len = %d, want 3200", len(fb))
	}
}

func TestReleaseHardeningAtRestSecrecyIdempotencyStaleAndValidation(t *testing.T) {
	ctx := context.Background()
	scriptSecretURL := "https://cdn.example.com/private/script_tok_secret_123.js"
	scriptBody := []byte("console.log('ok');\n")
	fetcher := perURLFakeFetcher{fn: func(req fetch.Request) (fetch.Response, error) {
		return fetch.Response{StatusCode: http.StatusOK, Body: scriptBody}, nil
	}}
	svc, notifier := newM6TestService(t, fetcher)

	// Subscription name containing newline rejected (400).
	if _, err := svc.CreateSubscription(ctx, "admin", "Bad\nName", "bad-name", "ios", "5.24", "manual"); err == nil {
		t.Fatal("expected error for subscription name with newline")
	} else if relErr, ok := err.(*Error); !ok || relErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 error, got %v", err)
	}

	argSecret := "super_secret_token_value_999"
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{
		Kind:       "text",
		Alias:      "HardMod",
		RawContent: "#!name=HardMod\n#!arguments=api_token:init\n[Rule]\nDOMAIN,{{{api_token}}}.example.com,DIRECT\n[Script]\ns1 = type=generic, script-path=" + scriptSecretURL + "\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Sentinel mask rejected when no prior sensitive custom value exists.
	if _, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{"api_token": sensitiveMask},
	}); err == nil {
		t.Fatal("expected sentinel mask rejection on new sensitive argument")
	}

	if _, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{"api_token": argSecret},
	}); err != nil {
		t.Fatal(err)
	}

	subResp, err := svc.CreateSubscription(ctx, "admin", "Hard Sub", "hard-sub", "ios", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	subID := subResp.Subscription.ID

	// Sentinel mask rejected when no prior sensitive member override exists.
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"api_token": sensitiveMask}},
	}, subResp.Subscription.DraftRevision); err == nil {
		t.Fatal("expected sentinel mask rejection on new sensitive member override")
	}

	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}},
	}, subResp.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent LockSubscriptionScript for the same SHA must both succeed.
	var wg sync.WaitGroup
	lockErrs := make([]error, 2)
	for i := 0; i < 2; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, lockErrs[i] = svc.LockSubscriptionScript(ctx, "admin", subID, "s1", scriptSecretURL)
		}()
	}
	wg.Wait()
	for i, lerr := range lockErrs {
		if lerr != nil {
			t.Fatalf("concurrent LockSubscriptionScript[%d] failed: %v", i, lerr)
		}
	}

	// Create preview & publish release #1 with idempotency key.
	p1, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	confirm := make([]string, 0, len(p1.Risks))
	for _, r := range p1.Risks {
		confirm = append(confirm, r.ID)
	}
	pub1, err := svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID:              p1.ID,
		ExpectedInputDigest:    p1.InputDigest,
		ExpectedArtifactDigest: p1.ArtifactDigest,
		ConfirmedRiskIDs:       confirm,
		IdempotencyKey:         "idem-key-1",
	})
	if err != nil || pub1.Release == nil {
		t.Fatalf("publish #1 failed: %+v err=%v", pub1, err)
	}

	// Verify at-rest secrecy across DB columns.
	var sourceVersionsJSON, diffJSON, idemRespJSON, storedOrigURL string
	if err := svc.db.QueryRowContext(ctx, `SELECT source_versions_json FROM releases WHERE id = ?`, pub1.Release.ID).Scan(&sourceVersionsJSON); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.QueryRowContext(ctx, `SELECT diff_json FROM previews WHERE id = ?`, p1.ID).Scan(&diffJSON); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.QueryRowContext(ctx, `SELECT response_json FROM idempotency_keys WHERE key = 'idem-key-1'`).Scan(&idemRespJSON); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.QueryRowContext(ctx, `SELECT original_url FROM subscription_script_locks WHERE subscription_id = ? LIMIT 1`, subID).Scan(&storedOrigURL); err != nil {
		t.Fatal(err)
	}
	for col, val := range map[string]string{
		"releases.source_versions_json":          sourceVersionsJSON,
		"previews.diff_json":                     diffJSON,
		"idempotency_keys.response_json":         idemRespJSON,
		"subscription_script_locks.original_url": storedOrigURL,
	} {
		if strings.Contains(val, argSecret) || strings.Contains(val, "script_tok_secret_123") {
			t.Fatalf("%s leaked plaintext secret at rest: %s", col, val)
		}
	}

	// Reusing idempotency key with different payload -> 409 IDEMPOTENCY_KEY_CONFLICT.
	_, err = svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID:              p1.ID,
		ExpectedInputDigest:    p1.InputDigest,
		ExpectedArtifactDigest: "different-digest",
		ConfirmedRiskIDs:       confirm,
		IdempotencyKey:         "idem-key-1",
	})
	var relErr *Error
	if !errors.As(err, &relErr) || relErr.Status != http.StatusConflict || relErr.Code != "IDEMPOTENCY_KEY_CONFLICT" {
		t.Fatalf("expected 409 IDEMPOTENCY_KEY_CONFLICT, got %v", err)
	}

	// Stale preview after rollback -> 409 PREVIEW_STALE.
	sub, err = svc.GetSubscription(ctx, subID)
	if err != nil {
		t.Fatal(err)
	}
	sub, err = svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: false, Overrides: map[string]string{}},
	}, sub.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RollbackSubscription(ctx, "admin", subID, pub1.Release.ID); err != nil {
		t.Fatal(err)
	}
	_, err = svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID:              p2.ID,
		ExpectedInputDigest:    p2.InputDigest,
		ExpectedArtifactDigest: p2.ArtifactDigest,
	})
	if !errors.As(err, &relErr) || relErr.Status != http.StatusConflict || relErr.Code != "PREVIEW_STALE" {
		t.Fatalf("expected 409 PREVIEW_STALE after rollback, got %v", err)
	}

	// Enable EventError notifications and verify sourceRefreshRunner dispatches EventError
	// and never emits an invalid empty Outcome on cancellation.
	bark := "https://api.day.app/err-key"
	if _, err := svc.UpdateNotificationConfig(ctx, "admin", UpdateNotificationConfigRequest{
		Enabled: true,
		BarkURL: &bark,
		Events:  []string{notify.EventError},
	}); err != nil {
		t.Fatal(err)
	}
	errFetcher := perURLFakeFetcher{fn: func(_ fetch.Request) (fetch.Response, error) {
		return fetch.Response{}, &fetch.Error{Code: "UPSTREAM_TIMEOUT", Message: "timed out"}
	}}
	svc.fetcher = errFetcher
	if _, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule", "ErrMod"); err == nil {
		// ImportURL will fail with errFetcher; seed via working fetcher then swap.
	}
	svc.fetcher = perURLFakeFetcher{fn: func(_ fetch.Request) (fetch.Response, error) {
		return fetch.Response{StatusCode: http.StatusOK, Body: []byte("#!name=URLMod\n[Rule]\nDOMAIN,u.example.com,DIRECT\n")}, nil
	}}
	urlMod, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule", "URLMod")
	if err != nil {
		t.Fatal(err)
	}
	// Reset next_check_at so runner picks it up.
	_, _ = svc.db.ExecContext(ctx, `UPDATE sources SET next_check_at = '' WHERE id = ?`, urlMod.SourceID)
	svc.fetcher = errFetcher
	decisions, err := svc.SourceRefreshRunner().Run(ctx)
	if err != nil {
		t.Fatalf("sourceRefreshRunner.Run failed: %v", err)
	}
	for _, d := range decisions {
		if d.Outcome == "" {
			t.Fatalf("unexpected empty Outcome in decision: %+v", d)
		}
	}
	svc.WaitNotifications(2 * time.Second)
	notifier.mu.Lock()
	sawErr := false
	for _, m := range notifier.msgs {
		if m.Event == notify.EventError {
			sawErr = true
		}
	}
	notifier.mu.Unlock()
	if !sawErr {
		t.Fatalf("expected EventError notification dispatched, got %+v", notifier.msgs)
	}

	// Canceled context in sourceRefreshRunner must not emit empty Outcome.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = svc.db.ExecContext(ctx, `UPDATE sources SET next_check_at = '' WHERE id = ?`, urlMod.SourceID)
	cancelDecisions, _ := svc.SourceRefreshRunner().Run(cancelCtx)
	for _, d := range cancelDecisions {
		if d.Outcome == "" {
			t.Fatalf("canceled run emitted empty Outcome: %+v", d)
		}
	}

	// Concurrent AcceptModuleCandidate must not null accepted_version_id.
	svc.fetcher = perURLFakeFetcher{fn: func(_ fetch.Request) (fetch.Response, error) {
		return fetch.Response{StatusCode: http.StatusOK, Body: []byte("#!name=URLMod\n[Rule]\nDOMAIN,u2.example.com,DIRECT\n")}, nil
	}}
	_, _ = svc.db.ExecContext(ctx, `UPDATE sources SET next_check_at = '' WHERE id = ?`, urlMod.SourceID)
	if _, err := svc.CheckModuleUpdate(ctx, "admin", urlMod.ID); err != nil {
		t.Fatal(err)
	}
	acceptErrs := make([]error, 2)
	var awg sync.WaitGroup
	for i := 0; i < 2; i++ {
		i := i
		awg.Add(1)
		go func() {
			defer awg.Done()
			_, acceptErrs[i] = svc.AcceptModuleCandidate(ctx, "admin", urlMod.ID)
		}()
	}
	awg.Wait()
	var acceptedVer string
	if err := svc.db.QueryRowContext(ctx, `SELECT COALESCE(accepted_version_id, '') FROM sources WHERE id = ?`, urlMod.SourceID).Scan(&acceptedVer); err != nil {
		t.Fatal(err)
	}
	if acceptedVer == "" {
		t.Fatalf("concurrent AcceptModuleCandidate nulled accepted_version_id (errs=%v)", acceptErrs)
	}
}
