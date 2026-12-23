package release

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/migrations"
)

type fakeFetcher struct {
	body []byte
	err  error
	last fetch.Request
}

func (f *fakeFetcher) Fetch(_ context.Context, req fetch.Request) (fetch.Response, error) {
	f.last = req
	if f.err != nil {
		return fetch.Response{}, f.err
	}
	return fetch.Response{Body: f.body, StatusCode: 200, ETag: `"etag-1"`}, nil
}

func newReleaseTestService(t *testing.T) (*Service, *fakeFetcher) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	box, err := secret.New([]byte("test key material"))
	if err != nil {
		t.Fatalf("secret.New: %v", err)
	}
	fetcher := &fakeFetcher{}
	fixed := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	svc := NewService(st.DB(), box, fetcher, Options{
		PublicURL: "https://modora.example.com",
		Clock:     func() time.Time { return fixed },
	})
	return svc, fetcher
}

func readInput(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "inputs", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

func tokenFromURL(t *testing.T, raw string) (token, slug string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse download url: %v", err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "sub" {
		t.Fatalf("unexpected download path %q", u.Path)
	}
	return parts[1], strings.TrimSuffix(parts[2], ".sgmodule")
}

func TestEndToEndPreviewPublishDownloadRollback(t *testing.T) {
	ctx := context.Background()
	svc, _ := newReleaseTestService(t)

	modA, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "text", SourceLabel: "a.sgmodule", RawContent: readInput(t, "a.sgmodule")})
	if err != nil {
		t.Fatalf("ImportText A: %v", err)
	}
	modB, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "file", SourceLabel: "b.sgmodule", RawContent: readInput(t, "b.sgmodule")})
	if err != nil {
		t.Fatalf("ImportText B: %v", err)
	}
	if modA.UpstreamName != "A" || modB.Kind != "file" || len(modA.ArgumentDefs) != 1 {
		t.Fatalf("modules = %+v %+v", modA, modB)
	}

	// Patch A policy to REJECT.
	setVal := "REJECT"
	patched, err := svc.PatchModuleArguments(ctx, "admin", modA.ID, PatchArgumentsRequest{
		Set:   map[string]string{"policy": setVal},
		Unset: []string{},
	})
	if err != nil {
		t.Fatalf("PatchModuleArguments: %v", err)
	}
	if patched.Module.CustomValues["policy"] != "REJECT" || patched.Module.Revision != 2 {
		t.Fatalf("patched module = %+v", patched.Module)
	}

	created, err := svc.CreateSubscription(ctx, "admin", "Modora Daily", "daily", "ios", "5.24", "manual")
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	if created.OneTimeDownloadURL == "" || created.Subscription.ActiveReleaseID != nil || !created.Subscription.HasPendingDraft {
		t.Fatalf("created = %+v", created)
	}
	rawToken, urlSlug := tokenFromURL(t, created.OneTimeDownloadURL)
	if urlSlug != "daily" {
		t.Fatalf("slug = %q", urlSlug)
	}

	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{
		{InstanceID: modA.ID, Enabled: true, Overrides: map[string]string{}},
		{InstanceID: modB.ID, Enabled: true, Overrides: map[string]string{}},
	}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatalf("UpdateSubscriptionMembers: %v", err)
	}
	if len(sub.Members) != 2 || sub.Members[0].Position != 0 || sub.Members[1].Position != 1 {
		t.Fatalf("members = %+v", sub.Members)
	}

	preview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	golden, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "daily.sgmodule"))
	if err != nil {
		t.Fatal(err)
	}
	if preview.Blocked || preview.Artifact != string(golden) {
		t.Fatalf("preview blocked=%v\nartifact:\n%s\nwant:\n%s", preview.Blocked, preview.Artifact, golden)
	}

	published, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID:              preview.ID,
		ExpectedInputDigest:    preview.InputDigest,
		ExpectedArtifactDigest: preview.ArtifactDigest,
		ConfirmedRiskIDs:       []string{},
		IdempotencyKey:         "idem-1",
	})
	if err != nil {
		t.Fatalf("PublishRelease: %v", err)
	}
	if published.SkippedDuplicate || published.Release == nil || published.Release.Seq != 1 || published.Release.Artifact != string(golden) {
		t.Fatalf("published = %+v", published)
	}
	if published.Subscription.HasPendingDraft || published.Subscription.ActiveReleaseID == nil || *published.Subscription.ActiveReleaseID != published.Release.ID {
		t.Fatalf("published subscription = %+v", published.Subscription)
	}
	if published.Subscription.LastPublishedAt == nil {
		t.Fatal("expected lastPublishedAt")
	}

	// Idempotent replay returns the cached response.
	replayed, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID:              preview.ID,
		ExpectedInputDigest:    preview.InputDigest,
		ExpectedArtifactDigest: preview.ArtifactDigest,
		IdempotencyKey:         "idem-1",
	})
	if err != nil || replayed.Release == nil || replayed.Release.ID != published.Release.ID {
		t.Fatalf("replay = %+v, err=%v", replayed, err)
	}

	// Download with strong ETag and 304 handling.
	download, err := svc.DownloadByToken(ctx, rawToken, "daily", "")
	if err != nil {
		t.Fatalf("DownloadByToken: %v", err)
	}
	if string(download.Artifact) != string(golden) || download.ETag == "" || download.NotModified {
		t.Fatalf("download = %+v artifact=%s", download, download.Artifact)
	}
	notModified, err := svc.DownloadByToken(ctx, rawToken, "daily", download.ETag)
	if err != nil || !notModified.NotModified {
		t.Fatalf("304 download = %+v, err=%v", notModified, err)
	}
	if _, err := svc.DownloadByToken(ctx, rawToken, "wrong-slug", ""); err == nil {
		t.Fatal("expected slug mismatch error")
	}
	if _, err := svc.DownloadByToken(ctx, "sub_tok_invalid", "daily", ""); err == nil {
		t.Fatal("expected invalid token error")
	}

	// Rotate token invalidates the old token.
	rotated, err := svc.RotateSubscriptionToken(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatalf("RotateSubscriptionToken: %v", err)
	}
	if _, err := svc.DownloadByToken(ctx, rawToken, "daily", ""); err == nil {
		t.Fatal("old token still works after rotation")
	}
	newToken, _ := tokenFromURL(t, rotated.OneTimeDownloadURL)
	if _, err := svc.DownloadByToken(ctx, newToken, "daily", ""); err != nil {
		t.Fatalf("new token download: %v", err)
	}

	// Rollback creates a new release and pauses auto-publish.
	rolled, err := svc.RollbackSubscription(ctx, "admin", sub.ID, published.Release.ID)
	if err != nil {
		t.Fatalf("RollbackSubscription: %v", err)
	}
	if rolled.Release.Seq != 2 || rolled.Subscription.AutoPublishPolicy != "paused" || rolled.Subscription.ActiveReleaseID == nil || *rolled.Subscription.ActiveReleaseID != rolled.Release.ID {
		t.Fatalf("rollback = %+v", rolled)
	}
	if rolled.Release.RollbackFromReleaseID == nil || *rolled.Release.RollbackFromReleaseID != published.Release.ID {
		t.Fatalf("rollback source = %+v", rolled.Release)
	}
}

func TestPreviewStaleBlockedAndArchiveGuard(t *testing.T) {
	ctx := context.Background()
	svc, _ := newReleaseTestService(t)

	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{Kind: "text", RawContent: "#!name=Bad\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,a.example.com,{{{Policy}}}\n"})
	if err != nil {
		t.Fatalf("ImportText: %v", err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Daily", "daily", "ios", "", "manual")
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}},
	}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatalf("UpdateSubscriptionMembers: %v", err)
	}
	preview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	if !preview.Blocked || len(preview.Diagnostics) == 0 {
		t.Fatalf("expected blocked preview with diagnostic: %+v", preview)
	}
	_, err = svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: preview.ID, ExpectedInputDigest: preview.InputDigest, ExpectedArtifactDigest: preview.ArtifactDigest,
	})
	var relErr *Error
	if !errors.As(err, &relErr) || relErr.Code != "COMPILE_BLOCKED" {
		t.Fatalf("publish blocked error = %v", err)
	}

	// Archive is blocked while referenced.
	err = svc.ArchiveModule(ctx, "admin", mod.ID)
	if !errors.As(err, &relErr) || relErr.Status != 409 || relErr.Code != "MODULE_IN_USE" {
		t.Fatalf("archive in-use error = %v", err)
	}
	// Remove members then archive.
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", sub.ID, []SubscriptionMember{}, sub.DraftRevision); err != nil {
		t.Fatalf("clear members: %v", err)
	}
	if err := svc.ArchiveModule(ctx, "admin", mod.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, err := svc.GetModule(ctx, mod.ID); err == nil {
		t.Fatal("archived module still returned")
	}
}

func TestURLSourceCheckCandidateAcceptAndStalePreview(t *testing.T) {
	ctx := context.Background()
	svc, fetcher := newReleaseTestService(t)

	base := "#!name=Remote\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,a.example.com,{{{policy}}}\n[MITM]\nhostname = %APPEND% a.example.com\n"
	fetcher.body = []byte(base)
	mod, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule?token=secret", "Remote A")
	if err != nil {
		t.Fatalf("ImportURL: %v", err)
	}
	if strings.Contains(mod.SourceLabel, "secret") || mod.MaskedURL != "https://modules.example.com/a.sgmodule" {
		t.Fatalf("source label leaked query: %+v", mod)
	}
	if fetcher.last.URL != "https://modules.example.com/a.sgmodule?token=secret" {
		t.Fatalf("fetcher URL = %q", fetcher.last.URL)
	}

	// Same content -> no candidate.
	updated, err := svc.CheckModuleUpdate(ctx, "admin", mod.ID)
	if err != nil {
		t.Fatalf("CheckModuleUpdate unchanged: %v", err)
	}
	if updated.CandidateUpdate != nil {
		t.Fatalf("unexpected candidate: %+v", updated.CandidateUpdate)
	}

	// New content with risk flags creates candidate.
	candidateRaw := base + "[Script]\nlazy = type=http-request, script-path=https://example.com/a.js\n[MITM]\nhostname = %APPEND% b.example.com\n"
	fetcher.body = []byte(candidateRaw)
	updated, err = svc.CheckModuleUpdate(ctx, "admin", mod.ID)
	if err != nil {
		t.Fatalf("CheckModuleUpdate candidate: %v", err)
	}
	if updated.CandidateUpdate == nil || len(updated.CandidateUpdate.RiskFlags) == 0 {
		t.Fatalf("candidate = %+v", updated.CandidateUpdate)
	}

	// Create subscription, preview before accepting, then accept -> old preview stale.
	created, err := svc.CreateSubscription(ctx, "admin", "Remote", "remote", "ios", "", "manual")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	oldPreview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	firstPublish, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: oldPreview.ID, ExpectedInputDigest: oldPreview.InputDigest, ExpectedArtifactDigest: oldPreview.ArtifactDigest,
		IdempotencyKey: "first-publish",
	})
	if err != nil || firstPublish.Release == nil {
		t.Fatalf("first publish: %+v err=%v", firstPublish, err)
	}
	accepted, err := svc.AcceptModuleCandidate(ctx, "admin", mod.ID)
	if err != nil {
		t.Fatalf("AcceptModuleCandidate: %v", err)
	}
	if accepted.CandidateUpdate != nil || accepted.SHA256 == mod.SHA256 || accepted.RawContent != candidateRaw {
		t.Fatalf("accepted = %+v", accepted)
	}
	newSub, err := svc.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if newSub.DraftRevision <= sub.DraftRevision {
		t.Fatalf("draft revision did not increase: %d -> %d", sub.DraftRevision, newSub.DraftRevision)
	}
	_, err = svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: oldPreview.ID, ExpectedInputDigest: oldPreview.InputDigest, ExpectedArtifactDigest: oldPreview.ArtifactDigest,
	})
	var relErr *Error
	if !errors.As(err, &relErr) || relErr.Code != "PREVIEW_STALE" {
		t.Fatalf("stale publish error = %v", err)
	}

	// New preview has risk items that require confirmation.
	newPreview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(newPreview.Risks) == 0 {
		t.Fatalf("expected risk items, got %+v", newPreview)
	}
	_, err = svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: newPreview.ID, ExpectedInputDigest: newPreview.InputDigest, ExpectedArtifactDigest: newPreview.ArtifactDigest,
	})
	if !errors.As(err, &relErr) || relErr.Code != "RISK_CONFIRMATION_REQUIRED" {
		t.Fatalf("unconfirmed risks error = %v", err)
	}
	riskIDs := make([]string, 0, len(newPreview.Risks))
	for _, r := range newPreview.Risks {
		riskIDs = append(riskIDs, r.ID)
	}
	published, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: newPreview.ID, ExpectedInputDigest: newPreview.InputDigest, ExpectedArtifactDigest: newPreview.ArtifactDigest,
		ConfirmedRiskIDs: riskIDs, IdempotencyKey: "publish-remote",
	})
	if err != nil {
		t.Fatalf("confirmed publish: %v", err)
	}
	if published.Release == nil || published.Release.Seq != 2 {
		t.Fatalf("published = %+v", published)
	}
}

func TestLiveParseStaleArgumentDefs(t *testing.T) {
	ctx := context.Background()
	svc, _ := newReleaseTestService(t)

	raw := "#!name=ExtendedMod\n#!arguments=Feed.AD:true,隐藏顶栏推荐:0\n[Script]\ns1 = type=http-response,script-path=https://example.com/a.js,argument=\"a={{{Feed.AD}}}&b={{{隐藏顶栏推荐}}}\"\n"
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{
		Kind:        "file",
		Alias:       "extended",
		SourceLabel: "extended.sgmodule",
		RawContent:  raw,
	})
	if err != nil {
		t.Fatalf("ImportText: %v", err)
	}
	if _, err := svc.db.ExecContext(ctx, `UPDATE source_versions SET arguments_json = '[]' WHERE source_id = ?`, mod.SourceID); err != nil {
		t.Fatalf("corrupt arguments_json: %v", err)
	}

	gotMod, err := svc.GetModule(ctx, mod.ID)
	if err != nil {
		t.Fatalf("GetModule: %v", err)
	}
	if len(gotMod.ArgumentDefs) != 2 || gotMod.ArgumentDefs[0].Name != "Feed.AD" || gotMod.ArgumentDefs[1].Name != "隐藏顶栏推荐" {
		t.Fatalf("GetModule ArgumentDefs = %+v, want Feed.AD and 隐藏顶栏推荐", gotMod.ArgumentDefs)
	}

	argViews, err := svc.GetModuleArguments(ctx, mod.ID)
	if err != nil {
		t.Fatalf("GetModuleArguments: %v", err)
	}
	if len(argViews) != 2 || argViews[0].Name != "Feed.AD" || argViews[1].Name != "隐藏顶栏推荐" {
		t.Fatalf("GetModuleArguments = %+v", argViews)
	}

	patched, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{
			"Feed.AD": "false",
			"隐藏顶栏推荐":  "1",
		},
	})
	if err != nil {
		t.Fatalf("PatchModuleArguments: %v", err)
	}
	if patched.Module.CustomValues["Feed.AD"] != "false" || patched.Module.CustomValues["隐藏顶栏推荐"] != "1" {
		t.Fatalf("patched CustomValues = %+v", patched.Module.CustomValues)
	}

	created, err := svc.CreateSubscription(ctx, "admin", "ExtSub", "extsub", "ios", "", "manual")
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{{
		InstanceID: mod.ID,
		Enabled:    true,
		Overrides: map[string]string{
			"Feed.AD": "true",
			"隐藏顶栏推荐":  "0",
		},
	}}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatalf("UpdateSubscriptionMembers: %v", err)
	}
	if sub.Members[0].Overrides["Feed.AD"] != "true" || sub.Members[0].Overrides["隐藏顶栏推荐"] != "0" {
		t.Fatalf("member overrides = %+v", sub.Members[0].Overrides)
	}
}
