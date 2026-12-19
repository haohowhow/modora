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
