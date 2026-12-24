package release

import (
	"context"
	"testing"

	"modora.local/server/internal/unattended"
)

func TestUnattendedRunnersSafeUpdateThenRiskPause(t *testing.T) {
	testUnattendedUpdates(t, false)
}

func TestUnattendedDirectUpdate(t *testing.T) {
	testUnattendedUpdates(t, true)
}

func testUnattendedUpdates(t *testing.T, direct bool) {
	t.Helper()
	ctx := context.Background()
	svc, fetcher := newReleaseTestService(t)

	base := "#!name=Remote\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,a.example.com,{{{policy}}}\n[MITM]\nhostname = %APPEND% a.example.com\n"
	fetcher.body = []byte(base)
	mod, err := svc.ImportURL(ctx, "admin", "https://modules.example.com/a.sgmodule", "")
	if err != nil {
		t.Fatalf("ImportURL: %v", err)
	}
	created, err := svc.CreateSubscription(ctx, "admin", "Remote", "remote", "ios", "", "safe")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.UpdateSubscriptionMembers(ctx, "admin", created.Subscription.ID, []SubscriptionMember{{InstanceID: mod.ID, Enabled: true, Overrides: map[string]string{}}}, created.Subscription.DraftRevision)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.CreatePreview(ctx, "admin", sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishRelease(ctx, "admin", sub.ID, PublishRequest{
		PreviewID: preview.ID, ExpectedInputDigest: preview.InputDigest, ExpectedArtifactDigest: preview.ArtifactDigest,
	}); err != nil {
		t.Fatalf("initial publish: %v", err)
	}

	// Safe upstream rule addition: source runner promotes it automatically.
	safeUpdated := base + "[Rule]\nDOMAIN,b.example.com,DIRECT\n" // duplicate section merges in parser
	fetcher.body = []byte(safeUpdated)
	sourceRunner := svc.SourceRefreshRunner()
	if sourceRunner.Name() != "source-refresh" {
		t.Fatalf("runner name = %q", sourceRunner.Name())
	}
	decisions, err := sourceRunner.Run(ctx)
	if err != nil {
		t.Fatalf("source runner: %v", err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != unattended.OutcomePublished || decisions[0].ReasonCode != "SAFE_SOURCE_UPDATE" {
		t.Fatalf("source decisions = %+v", decisions)
	}

	autoRunner := svc.AutoPublishRunner()
	if autoRunner.Name() != "auto-publish" {
		t.Fatalf("runner name = %q", autoRunner.Name())
	}
	decisions, err = autoRunner.Run(ctx)
	if err != nil {
		t.Fatalf("auto runner: %v", err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != unattended.OutcomePublished || decisions[0].ReasonCode != "SAFE_AUTO_PUBLISH" {
		t.Fatalf("auto decisions = %+v", decisions)
	}
	releases, err := svc.ListReleases(ctx, sub.ID)
	if err != nil || len(releases) != 2 || releases[0].Seq != 2 {
		t.Fatalf("releases = %+v err=%v", releases, err)
	}

	// Risky upstream script addition: source runner leaves candidate for review.
	risky := safeUpdated + "[Script]\nlazy = type=http-request, script-path=https://example.com/a.js\n"
	fetcher.body = []byte(risky)
	decisions, err = sourceRunner.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != unattended.OutcomePaused || len(decisions[0].RiskFlags) == 0 {
		t.Fatalf("risky source decisions = %+v", decisions)
	}
	if direct {
		scheduler := unattended.NewService(unattended.NewRepository(svc.db), unattended.Options{})
		for _, runner := range []unattended.Runner{sourceRunner, autoRunner} {
			if err := scheduler.RegisterRunner(runner); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := scheduler.UpdateMode(ctx, true, &direct, "admin"); err != nil {
			t.Fatal(err)
		}
		run, err := scheduler.RunOnce(ctx, unattended.TriggerSchedule)
		if err != nil {
			t.Fatal(err)
		}
		if fetcher.last.ETag != "" {
			t.Fatal("pending candidate was not revalidated")
		}
		_, decisions, err := scheduler.GetRun(ctx, run.ID)
		if err != nil || len(decisions) != 2 {
			t.Fatalf("direct decisions = %+v err=%v", decisions, err)
		}
		for _, d := range decisions {
			if d.Outcome != unattended.OutcomePublished || len(d.RiskFlags) == 0 ||
				(d.ReasonCode != "DIRECT_SOURCE_UPDATE" && d.ReasonCode != "DIRECT_AUTO_PUBLISH") {
				t.Fatalf("unexpected direct update decision: %+v", d)
			}
		}
		releases, err := svc.ListReleases(ctx, sub.ID)
		if err != nil || len(releases) != 3 {
			t.Fatalf("direct releases = %+v err=%v", releases, err)
		}
		return
	}
	// If the user accepts it, auto-publish detects the risk and pauses the subscription.
	accepted, err := svc.AcceptModuleCandidate(ctx, "admin", mod.ID)
	if err != nil || accepted.CandidateUpdate != nil {
		t.Fatalf("accept risky candidate = %+v err=%v", accepted, err)
	}
	decisions, err = autoRunner.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Outcome != unattended.OutcomePaused || decisions[0].ReasonCode != "RISK_DETECTED" {
		t.Fatalf("risky auto decisions = %+v", decisions)
	}
	after, err := svc.GetSubscription(ctx, sub.ID)
	if err != nil || after.AutoPublishPolicy != "paused" {
		t.Fatalf("subscription policy = %+v err=%v", after, err)
	}
}
