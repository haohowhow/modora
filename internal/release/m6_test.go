package release

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/surge"
	"modora.local/server/migrations"
)

type recordingNotifier struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func (n *recordingNotifier) Send(_ context.Context, cfg notify.Config, msg notify.Message) []notify.ChannelResult {
	n.mu.Lock()
	n.msgs = append(n.msgs, msg)
	n.mu.Unlock()
	var results []notify.ChannelResult
	if cfg.BarkURL != "" {
		results = append(results, notify.ChannelResult{Channel: "bark", Success: true, Status: 200})
	}
	if cfg.WebhookURL != "" {
		results = append(results, notify.ChannelResult{Channel: "webhook", Success: true, Status: 200})
	}
	return results
}

func newM6TestService(t *testing.T, fetcher fetch.Fetcher) (*Service, *recordingNotifier) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m6.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("m6-test-master-key-32-bytes-ok!!"))
	notifier := &recordingNotifier{}
	fixed := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	svc := NewService(st.DB(), box, fetcher, Options{
		PublicURL: "https://modora.example.com",
		Clock:     func() time.Time { return fixed },
		Notifier:  notifier,
	})
	return svc, notifier
}

func TestSensitiveMaskingAndSentinelPreservation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newM6TestService(t, &fakeFetcher{})
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{
		Kind:       "text",
		Alias:      "SecMod",
		RawContent: "#!name=SecMod\n#!arguments=api_token:init,policy:DIRECT\n[Rule]\nDOMAIN,{{{api_token}}}.example.com,{{{policy}}}\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	patched, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{"api_token": "real-secret-xyz", "policy": "REJECT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if patched.Module.CustomValues["api_token"] != sensitiveMask || patched.Module.CustomValues["policy"] != "REJECT" {
		t.Fatalf("expected masked api_token on module response, got %+v", patched.Module.CustomValues)
	}
	// Updating another field while sending back the mask sentinel must preserve the real secret.
	patched2, err := svc.PatchModuleArguments(ctx, "admin", mod.ID, PatchArgumentsRequest{
		Set: map[string]string{"api_token": sensitiveMask, "policy": "DIRECT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if patched2.Module.CustomValues["api_token"] != sensitiveMask {
		t.Fatalf("expected masked api_token, got %+v", patched2.Module.CustomValues)
	}
	list, err := svc.ListModules(ctx)
	if err != nil || len(list) != 1 || list[0].CustomValues["api_token"] != sensitiveMask {
		t.Fatalf("ListModules leaked secret: %+v err=%v", list, err)
	}

	sub, err := svc.CreateSubscription(ctx, "admin", "TV", "tv-main", "tvos", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	subID := sub.Subscription.ID
	if _, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}},
	}, sub.Subscription.DraftRevision); err != nil {
		t.Fatal(err)
	}
	preview, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Artifact, "real-secret-xyz.example.com,DIRECT") {
		t.Fatalf("sentinel overwrote real secret in preview:\n%s", preview.Artifact)
	}

	// Sensitive member override must be masked in GetSubscription, compiled in plaintext,
	// and preserved when re-submitting the mask sentinel.
	subUpdated, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"api_token": "member-secret-999"}},
	}, sub.Subscription.DraftRevision+1)
	if err != nil {
		t.Fatal(err)
	}
	if subUpdated.Members[0].Overrides["api_token"] != sensitiveMask {
		t.Fatalf("GetSubscription leaked sensitive member override: %+v", subUpdated.Members[0].Overrides)
	}
	subResaved, err := svc.UpdateSubscriptionMembers(ctx, "admin", subID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{"api_token": sensitiveMask}},
	}, subUpdated.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	if subResaved.Members[0].Overrides["api_token"] != sensitiveMask {
		t.Fatalf("expected masked member override after sentinel resave: %+v", subResaved.Members[0].Overrides)
	}
	preview2, err := svc.CreatePreview(ctx, "admin", subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview2.Artifact, "member-secret-999.example.com,DIRECT") {
		t.Fatalf("sentinel overwrote sensitive member override in preview:\n%s", preview2.Artifact)
	}
}

func TestSubscriptionOverridesAndHitStats(t *testing.T) {
	ctx := context.Background()
	svc, _ := newM6TestService(t, &fakeFetcher{})
	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{
		Kind:       "text",
		RawContent: "#!name=Base\n[Rule]\nDOMAIN,a.example.com,DIRECT\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Daily", "daily", "ios", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}},
	}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}

	// Reject stale If-Match.
	if _, err := svc.UpdateSubscriptionOverrides(ctx, "admin", sub.ID, []surge.OverrideRule{}, sub.DraftRevision+5); err == nil {
		t.Fatal("expected 412 precondition error")
	}
	// Reject forbidden section.
	if _, err := svc.UpdateSubscriptionOverrides(ctx, "admin", sub.ID, []surge.OverrideRule{
		{Enabled: true, Section: "Proxy", Action: "append", Value: "X = direct"},
	}, sub.DraftRevision); err == nil {
		t.Fatal("expected forbidden override error")
	}

	sub, err = svc.UpdateSubscriptionOverrides(ctx, "admin", sub.ID, []surge.OverrideRule{
		{ID: "ov1", Enabled: true, Section: "Rule", Action: "append", Value: "DOMAIN,ov.example.com,REJECT", Comment: "add ov"},
	}, sub.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	if !sub.ManualDraft || len(sub.Overrides) != 1 {
		t.Fatalf("unexpected subscription overrides state: %+v", sub)
	}
	preview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Artifact, "DOMAIN,ov.example.com,REJECT") {
		t.Fatalf("override missing from preview:\n%s", preview.Artifact)
	}
	if len(preview.OverrideHits) != 1 || preview.OverrideHits[0].Hits != 1 {
		t.Fatalf("OverrideHits = %+v", preview.OverrideHits)
	}
}

func TestScriptLockingLifecycleAndAssetServing(t *testing.T) {
	ctx := context.Background()
	scriptBody := []byte("console.log('locked-v1');\n")
	fetcher := perURLFakeFetcher{fn: func(req fetch.Request) (fetch.Response, error) {
		return fetch.Response{StatusCode: 200, Body: scriptBody}, nil
	}}
	svc, _ := newM6TestService(t, fetcher)

	mod, err := svc.ImportText(ctx, "admin", ImportTextRequest{
		Kind:       "text",
		RawContent: "#!name=WithScript\n[Script]\ndemo = type=http-request, pattern=^https://a\\.com, script-path=https://cdn.example.com/demo.js\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "ScriptsSub", "scripts-sub", "ios", "5.24", "manual")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{
		{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}},
	}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}

	scripts, err := svc.ListSubscriptionScripts(ctx, sub.ID)
	if err != nil || len(scripts) != 1 || scripts[0].Locked {
		t.Fatalf("ListSubscriptionScripts = %+v err=%v", scripts, err)
	}
	lock, err := svc.LockSubscriptionScript(ctx, "admin", sub.ID, scripts[0].ScriptName, scripts[0].OriginalURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lock.PinnedURL, "/sub-asset/") || !strings.HasSuffix(lock.PinnedURL, lock.SHA256+".js") {
		t.Fatalf("unexpected pinned URL: %s", lock.PinnedURL)
	}

	preview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Artifact, lock.PinnedURL) {
		t.Fatalf("preview did not rewrite script-path:\n%s", preview.Artifact)
	}
	pub, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID:              preview.ID,
		ExpectedInputDigest:    preview.InputDigest,
		ExpectedArtifactDigest: preview.ArtifactDigest,
	})
	if err != nil || pub.Release == nil {
		t.Fatalf("publish failed: %+v err=%v", pub, err)
	}

	u, _ := url.Parse(lock.PinnedURL)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	token := parts[1]
	dl, err := svc.DownloadScriptAsset(ctx, token, lock.SHA256, "")
	if err != nil || string(dl.Artifact) != string(scriptBody) {
		t.Fatalf("DownloadScriptAsset = %+v err=%v", dl, err)
	}
	dl304, err := svc.DownloadScriptAsset(ctx, token, lock.SHA256, dl.ETag)
	if err != nil || !dl304.NotModified {
		t.Fatalf("expected 304 on ETag match: %+v err=%v", dl304, err)
	}
	if _, err := svc.DownloadScriptAsset(ctx, "invalid-token-00000000000000000", lock.SHA256, ""); err == nil {
		t.Fatal("expected 404 on invalid token")
	}

	// Unlock removes the lock for future drafts while keeping historical snapshots accessible.
	if err := svc.UnlockSubscriptionScript(ctx, "admin", sub.ID, lock.ID); err != nil {
		t.Fatal(err)
	}
	if dlAfter, err := svc.DownloadScriptAsset(ctx, token, lock.SHA256, ""); err != nil || string(dlAfter.Artifact) != string(scriptBody) {
		t.Fatalf("historical snapshot must remain downloadable after unlock: err=%v", err)
	}
}

func TestNotificationConfigMaskingAndDispatch(t *testing.T) {
	ctx := context.Background()
	svc, notifier := newM6TestService(t, &fakeFetcher{})
	bark := "https://api.day.app/secret-bark-key"
	bad := "http://insecure.example.com/hook"
	if _, err := svc.UpdateNotificationConfig(ctx, "admin", UpdateNotificationConfigRequest{
		Enabled: true, BarkURL: &bad, Events: []string{notify.EventPublish},
	}); err == nil {
		t.Fatal("expected error for insecure http notification URL")
	}
	view, err := svc.UpdateNotificationConfig(ctx, "admin", UpdateNotificationConfigRequest{
		Enabled: true, BarkURL: &bark, Events: []string{notify.EventPublish},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.BarkConfigured || view.BarkURL != "https://api.day.app/••••••" {
		t.Fatalf("expected masked bark URL, got %+v", view)
	}
	// Saving back the masked sentinel must keep the stored Bark URL intact.
	masked := view.BarkURL
	view2, err := svc.UpdateNotificationConfig(ctx, "admin", UpdateNotificationConfigRequest{
		Enabled: true, BarkURL: &masked, Events: []string{notify.EventPublish},
	})
	if err != nil || !view2.BarkConfigured {
		t.Fatalf("expected bark URL preserved: %+v err=%v", view2, err)
	}
	results, err := svc.TestNotification(ctx, "admin")
	if err != nil || len(results) != 1 || !results[0].Success {
		t.Fatalf("TestNotification = %+v err=%v", results, err)
	}
	notifier.mu.Lock()
	count := len(notifier.msgs)
	notifier.mu.Unlock()
	if count != 1 {
		t.Fatalf("expected 1 dispatched message, got %d", count)
	}
}
