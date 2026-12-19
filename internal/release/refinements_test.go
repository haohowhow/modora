package release

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

func newCustomReleaseService(t *testing.T, opts Options) (*Service, *fakeFetcher) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	box, _ := secret.New([]byte("test key material"))
	fetcher := &fakeFetcher{}
	if opts.Clock == nil {
		fixed := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
		opts.Clock = func() time.Time { return fixed }
	}
	if opts.PublicURL == "" {
		opts.PublicURL = "https://modora.example.com"
	}
	return NewService(st.DB(), box, fetcher, opts), fetcher
}

func TestMemberOverrideValidation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newReleaseTestService(t)
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "text", RawContent: readInput(t, "a.sgmodule")})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Daily", "daily", "ios", "", "manual")
	if err != nil {
		t.Fatal(err)
	}
	subID := created.Subscription.ID
	_, err = svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"unknown": "x"}},
	}, created.Subscription.DraftRevision)
	var relErr *Error
	if !errors.As(err, &relErr) || relErr.Code != "UNKNOWN_ARGUMENT" {
		t.Fatalf("unknown override error = %v", err)
	}
	_, err = svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"policy": "bad\nvalue"}},
	}, created.Subscription.DraftRevision)
	if !errors.As(err, &relErr) || relErr.Code != "INVALID_ARG_VALUE" {
		t.Fatalf("invalid override value error = %v", err)
	}
	// Valid override is preserved and used in preview artifact.
	updated, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"policy": "REJECT"}},
	}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatalf("valid override: %v", err)
	}
	if updated.DraftRevision != created.Subscription.DraftRevision+1 {
		t.Fatalf("draft revision = %d", updated.DraftRevision)
	}
	preview, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Artifact, "DOMAIN,a.example.com,REJECT") {
		t.Fatalf("override not reflected in artifact:\n%s", preview.Artifact)
	}
}

func TestReleaseRetentionPrunesOldButKeepsPinnedActive(t *testing.T) {
	ctx := context.Background()
	svc, _ := newCustomReleaseService(t, Options{RetainReleases: 2})
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "text", RawContent: readInput(t, "a.sgmodule")})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Retention", "retention", "ios", "", "manual")
	if err != nil {
		t.Fatal(err)
	}
	subID := created.Subscription.ID
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision); err != nil {
		t.Fatal(err)
	}
	publishPolicy := func(policy string) ReleaseRecord {
		t.Helper()
		if _, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{Set: map[string]string{"policy": policy}, Unset: []string{}}); err != nil {
			t.Fatalf("patch policy %s: %v", policy, err)
		}
		preview, err := svc.CreatePreview(ctx, "admin", subID)
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		resp, err := svc.PublishRelease(ctx, "admin", subID, PublishRequest{
			PreviewID: preview.ID, ExpectedInputDigest: preview.InputDigest, ExpectedArtifactDigest: preview.ArtifactDigest,
		})
		if err != nil {
			t.Fatalf("publish: %v", err)
		}
		return *resp.Release
	}
	r1 := publishPolicy("REJECT-TINY")
	if _, err := svc.TogglePinRelease(ctx, "admin", subID, r1.ID); err != nil {
		t.Fatal(err)
	}
	r2 := publishPolicy("PROXY")
	r3 := publishPolicy("DIRECT")
	r4 := publishPolicy("REJECT")
	if r2.Seq != 2 || r4.Seq != 4 {
		t.Fatalf("unexpected sequence numbers: %+v %+v", r2, r4)
	}
	releases, err := svc.ListReleases(ctx, subID)
	if err != nil {
		t.Fatal(err)
	}
	seqs := make([]int, 0, len(releases))
	for _, rel := range releases {
		seqs = append(seqs, rel.Seq)
	}
	if len(releases) != 3 || seqs[0] != 4 || seqs[1] != 3 || seqs[2] != 1 {
		t.Fatalf("retained release seqs = %v, want [4 3 1] (r3=%d)", seqs, r3.Seq)
	}
	// Rollback target referenced by new release must also survive pruning.
	rb, err := svc.RollbackSubscription(ctx, "admin", subID, r3.ID)
	if err != nil {
		t.Fatalf("rollback to r3: %v", err)
	}
	releases, err = svc.ListReleases(ctx, subID)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[int]bool{}
	for _, rel := range releases {
		kept[rel.Seq] = true
	}
	if !kept[rb.Release.Seq] || !kept[r3.Seq] || !kept[r1.Seq] {
		t.Fatalf("rollback retention lost protected releases: %v", kept)
	}
}

func TestSourceFailureBackoffAndReset(t *testing.T) {
	ctx := context.Background()
	svc, fetcher := newReleaseTestService(t)
	base := "#!name=Remote\n[Rule]\nDOMAIN,a.example.com,DIRECT\n"
	fetcher.body = []byte(base)
	mod, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule", "")
	if err != nil {
		t.Fatal(err)
	}
	fetcher.err = &fetch.Error{Code: "UPSTREAM_TIMEOUT", Message: "timed out"}
	_, err = svc.CheckModuleUpdate(ctx, "admin", mod.ID)
	var relErr *Error
	if !errors.As(err, &relErr) || relErr.Code != "UPSTREAM_TIMEOUT" {
		t.Fatalf("check failure error = %v", err)
	}
	var failures int
	var nextCheck, lastError string
	if err := svc.db.QueryRowContext(ctx, `SELECT consecutive_failures, COALESCE(next_check_at, ''), last_error FROM sources WHERE id = ?`, mod.SourceID).Scan(&failures, &nextCheck, &lastError); err != nil {
		t.Fatal(err)
	}
	if failures != 1 || nextCheck == "" || !strings.Contains(lastError, "timed out") {
		t.Fatalf("backoff state = failures %d next %q err %q", failures, nextCheck, lastError)
	}
	// Source runner respects the backoff window at the same clock time.
	decisions, err := svc.SourceRefreshRunner().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 0 {
		t.Fatalf("source runner ignored backoff: %+v", decisions)
	}
	// Manual success resets backoff state.
	fetcher.err = nil
	fetcher.body = []byte(base)
	if _, err := svc.CheckModuleUpdate(ctx, "admin", mod.ID); err != nil {
		t.Fatalf("check success: %v", err)
	}
	var nextNull *string
	if err := svc.db.QueryRowContext(ctx, `SELECT consecutive_failures, next_check_at, last_error FROM sources WHERE id = ?`, mod.SourceID).Scan(&failures, &nextNull, &lastError); err != nil {
		t.Fatal(err)
	}
	if failures != 0 || nextNull != nil || lastError != "" {
		t.Fatalf("backoff not reset: failures=%d next=%v err=%q", failures, nextNull, lastError)
	}
	if sourceRetryDelay(1, 6*time.Hour) != 5*time.Minute || sourceRetryDelay(2, 6*time.Hour) != 10*time.Minute ||
		sourceRetryDelay(3, 6*time.Hour) != 20*time.Minute || sourceRetryDelay(4, 6*time.Hour) != 6*time.Hour {
		t.Fatal("unexpected retry delay schedule")
	}
}

func TestAutoPublishPausesOnManualDraft(t *testing.T) {
	ctx := context.Background()
	svc, fetcher := newReleaseTestService(t)
	base := "#!name=Remote\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,a.example.com,{{{policy}}}\n"
	fetcher.body = []byte(base)
	mod, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule", "")
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Remote", "remote", "ios", "", "safe")
	if err != nil {
		t.Fatal(err)
	}
	subID := created.Subscription.ID
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision); err != nil {
		t.Fatal(err)
	}
	preview, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID: preview.ID, ExpectedInputDigest: preview.InputDigest, ExpectedArtifactDigest: preview.ArtifactDigest,
	}); err != nil {
		t.Fatal(err)
	}
	// Manual argument edit marks the subscription as having a manual draft.
	if _, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{Set: map[string]string{"policy": "REJECT"}, Unset: []string{}}); err != nil {
		t.Fatal(err)
	}
	decisions, err := svc.AutoPublishRunner().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != "paused" || decisions[0].ReasonCode != "MANUAL_DRAFT_PENDING" {
		t.Fatalf("auto decisions = %+v", decisions)
	}
	after, err := svc.GetSubscription(ctx, subID)
	if err != nil || after.AutoPublishPolicy != "paused" {
		t.Fatalf("subscription = %+v err=%v", after, err)
	}
}

type perURLFakeFetcher struct {
	fn func(req fetch.Request) (fetch.Response, error)
}

func (f perURLFakeFetcher) Fetch(_ context.Context, req fetch.Request) (fetch.Response, error) {
	return f.fn(req)
}

func TestMembersManualDraftAndImportValidatorsAndCheckAllResilience(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("test key material"))
	fixed := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var failURL string
	fetcher := perURLFakeFetcher{fn: func(req fetch.Request) (fetch.Response, error) {
		if req.URL == failURL {
			return fetch.Response{}, &fetch.Error{Code: "UPSTREAM_TIMEOUT", Message: "boom"}
		}
		return fetch.Response{
			StatusCode:   200,
			Body:         []byte("#!name=U\n[Rule]\nDOMAIN,u.example.com,DIRECT\n"),
			ETag:         `"etag-init"`,
			LastModified: "Mon, 01 Dec 2026 00:00:00 GMT",
		}, nil
	}}
	svc := NewService(st.DB(), box, fetcher, Options{
		PublicURL: "https://modora.example.com",
		Clock:     func() time.Time { return fixed },
	})

	// ImportURL persists ETag & LastModified.
	modOK, err := svc.ImportURL(ctx, "admin", "https://ok.example.com/a.sgmodule", "OK")
	if err != nil {
		t.Fatal(err)
	}
	var etag, lastMod string
	if err := st.DB().QueryRowContext(ctx, `SELECT etag, last_modified FROM sources WHERE id = ?`, modOK.SourceID).Scan(&etag, &lastMod); err != nil {
		t.Fatal(err)
	}
	if etag != `"etag-init"` || lastMod != "Mon, 01 Dec 2026 00:00:00 GMT" {
		t.Fatalf("persisted validators = %q / %q", etag, lastMod)
	}

	modFail, err := svc.ImportURL(ctx, "admin", "https://fail.example.com/b.sgmodule", "Fail")
	if err != nil {
		t.Fatal(err)
	}
	failURL = "https://fail.example.com/b.sgmodule"
	_ = modFail

	// CheckAllUpdates completes and counts failed sources instead of aborting.
	checkRes, err := svc.CheckAllUpdates(ctx, "admin")
	if err != nil {
		t.Fatalf("CheckAllUpdates returned error: %v", err)
	}
	if checkRes.Checked != 2 || checkRes.Failed != 1 {
		t.Fatalf("CheckAllUpdates = %+v, want checked=2 failed=1", checkRes)
	}

	// UpdateSubscriptionMembers marks manual_draft = 1 so auto-publish pauses.
	modExtra, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "text", RawContent: "#!name=Extra\n[Rule]\nDOMAIN,e.example.com,DIRECT\n"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Safe", "safe", "ios", "", "safe")
	if err != nil {
		t.Fatal(err)
	}
	subID := created.Subscription.ID
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{{InstanceID: modOK.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID: p1.ID, ExpectedInputDigest: p1.InputDigest, ExpectedArtifactDigest: p1.ArtifactDigest,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: modOK.ID, Enabled: true, Overrides: map[string]string{}},
		{InstanceID: modExtra.ID, Enabled: true, Overrides: map[string]string{}},
	}, sub.DraftRevision); err != nil {
		t.Fatal(err)
	}
	decisions, err := svc.AutoPublishRunner().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != "paused" || decisions[0].ReasonCode != "MANUAL_DRAFT_PENDING" {
		t.Fatalf("expected MANUAL_DRAFT_PENDING after member edit, got %+v", decisions)
	}
}

func TestSensitiveArgMaskingAndAutoPublishRiskPause(t *testing.T) {
	ctx := context.Background()
	svc, fetcher := newReleaseTestService(t)
	base := "#!name=Sec\n#!arguments=api_token:\n[Rule]\nDOMAIN,a.example.com,DIRECT\n"
	fetcher.body = []byte(base)
	mod, err := svc.ImportURL(ctx, "admin", "https://sec.example.com/sec.sgmodule", "Sec")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{"api_token": "top-secret-999"}, Unset: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	views, err := svc.GetModuleArguments(ctx, mod.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || !views[0].IsSensitive || *views[0].CustomValue != "••••••••" || *views[0].EffectiveValue != "••••••••" {
		t.Fatalf("expected masked sensitive argument, got %+v", views)
	}

	// Candidate introduces a referenced sensitive placeholder and disables cert verify -> auto-publish pauses.
	withCertOff := "#!name=Sec\n#!arguments=api_token:\n[Rule]\nDOMAIN,{{{api_token}}}.example.com,DIRECT\n[MITM]\nskip-server-cert-verify = true\n"
	created, err := svc.CreateSubscription(ctx, "admin", "SecSub", "secsub", "ios", "", "safe")
	if err != nil {
		t.Fatal(err)
	}
	subID := created.Subscription.ID
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision); err != nil {
		t.Fatal(err)
	}
	p1, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishRelease(ctx, "admin", subID, PublishRequest{
		PreviewID: p1.ID, ExpectedInputDigest: p1.InputDigest, ExpectedArtifactDigest: p1.ArtifactDigest,
	}); err != nil {
		t.Fatal(err)
	}
	// Replace accepted version directly as if an approved source update landed without manual_draft.
	enc, _ := svc.encryptString(withCertOff)
	if _, err := svc.db.ExecContext(ctx, `UPDATE source_versions SET encrypted_raw = ? WHERE source_id = ?`, enc, mod.SourceID); err != nil {
		t.Fatal(err)
	}
	// Preview compiles real secret (not mask) and surfaces both sensitive and cert-verify risks.
	p2, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p2.Artifact, "top-secret-999.example.com") {
		t.Fatalf("compiled artifact did not substitute real secret:\n%s", p2.Artifact)
	}
	decisions, err := svc.AutoPublishRunner().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != "paused" || decisions[0].ReasonCode != "RISK_DETECTED" {
		t.Fatalf("expected RISK_DETECTED pause, got %+v", decisions)
	}
}
