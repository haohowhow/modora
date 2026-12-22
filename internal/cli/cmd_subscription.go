package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"modora.local/server/internal/release"
	"modora.local/server/internal/surge"
)

func (a *App) runSubscription(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora sub <list|get|create|update|rotate-token|members|set-members|add-member|remove-member|overrides|set-overrides|add-override|remove-override|scripts|lock-script|unlock-script|preview|publish|releases|pin-release|rollback|download> [flags]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "list", "ls":
		return a.runSubList(ctx, b, opts, rest)
	case "get", "show":
		return a.runSubGet(ctx, b, opts, rest)
	case "create", "new":
		return a.runSubCreate(ctx, b, opts, rest)
	case "update", "patch":
		return a.runSubUpdate(ctx, b, opts, rest)
	case "rotate-token":
		return a.runSubRotateToken(ctx, b, opts, rest)
	case "members":
		return a.runSubMembers(ctx, b, opts, rest)
	case "set-members":
		return a.runSubSetMembers(ctx, b, opts, rest)
	case "add-member":
		return a.runSubAddMember(ctx, b, opts, rest)
	case "remove-member", "rm-member":
		return a.runSubRemoveMember(ctx, b, opts, rest)
	case "overrides":
		return a.runSubOverrides(ctx, b, opts, rest)
	case "set-overrides":
		return a.runSubSetOverrides(ctx, b, opts, rest)
	case "add-override":
		return a.runSubAddOverride(ctx, b, opts, rest)
	case "remove-override", "rm-override":
		return a.runSubRemoveOverride(ctx, b, opts, rest)
	case "scripts":
		return a.runSubScripts(ctx, b, opts, rest)
	case "lock-script", "lock-scripts":
		return a.runSubLockScript(ctx, b, opts, rest)
	case "unlock-script":
		return a.runSubUnlockScript(ctx, b, opts, rest)
	case "preview":
		return a.runSubPreview(ctx, b, opts, rest)
	case "publish":
		return a.runSubPublish(ctx, b, opts, rest)
	case "releases":
		return a.runSubReleases(ctx, b, opts, rest)
	case "pin-release", "pin":
		return a.runSubPinRelease(ctx, b, opts, rest)
	case "rollback":
		return a.runSubRollback(ctx, b, opts, rest)
	case "download":
		return a.runSubDownload(ctx, b, opts, rest)
	default:
		return usageError("unknown subscription subcommand %q; run 'modora help subscription'", action)
	}
}

func (a *App) runSubList(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var query string
	var limit, offset int

	fp := newFlagParser()
	fp.String("q", "", &query, nil)
	fp.String("query", "", &query, nil)
	fp.Int("limit", "", &limit, nil)
	fp.Int("offset", "", &offset, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora sub list [--q STR] [--limit N] [--offset N]"); err != nil {
		return err
	}
	items, total, err := b.ListSubscriptions(ctx, release.SubscriptionFilter{
		Query:  query,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return err
	}
	return writeListResult(a, opts, items, total)
}

func (a *App) runSubGet(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub get <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub get <id>"); err != nil {
		return err
	}
	item, err := b.GetSubscription(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runSubCreate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var in CreateSubscriptionInput
	fp := newFlagParser()
	fp.String("name", "", &in.Name, nil)
	fp.String("slug", "", &in.Slug, nil)
	fp.String("platform", "", &in.Platform, nil)
	fp.String("core-version", "", &in.CoreVersion, nil)
	fp.String("auto-publish", "", &in.AutoPublishPolicy, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora sub create --name NAME --slug SLUG [--platform ios|macos|tvos] [--core-version VER] [--auto-publish manual|safe|paused]"); err != nil {
		return err
	}
	if strings.TrimSpace(in.Name) == "" {
		return usageError("--name is required")
	}
	if strings.TrimSpace(in.Slug) == "" {
		return usageError("--slug is required")
	}
	resp, err := b.CreateSubscription(ctx, in)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, resp)
}

func (a *App) runSubUpdate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var name, platform, coreVersion, autoPublish string
	var nameSet, platformSet, coreSet, autoSet bool

	fp := newFlagParser()
	fp.String("name", "", &name, &nameSet)
	fp.String("platform", "", &platform, &platformSet)
	fp.String("core-version", "", &coreVersion, &coreSet)
	fp.String("auto-publish", "", &autoPublish, &autoSet)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub update <id> [--name NAME] [--platform P] [--core-version V] [--auto-publish POLICY]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub update <id> ..."); err != nil {
		return err
	}

	var in UpdateSubscriptionInput
	if nameSet {
		in.Name = &name
	}
	if platformSet {
		in.Platform = &platform
	}
	if coreSet {
		in.CoreVersion = &coreVersion
	}
	if autoSet {
		in.AutoPublishPolicy = &autoPublish
	}
	if in.Name == nil && in.Platform == nil && in.CoreVersion == nil && in.AutoPublishPolicy == nil {
		return usageError("specify at least one of --name, --platform, --core-version, or --auto-publish")
	}
	item, err := b.UpdateSubscription(ctx, pos[0], in)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runSubRotateToken(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub rotate-token <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub rotate-token <id>"); err != nil {
		return err
	}
	resp, err := b.RotateSubscriptionToken(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, resp)
}

func (a *App) runSubMembers(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub members <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub members <id>"); err != nil {
		return err
	}
	sub, err := b.GetSubscription(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, map[string]any{
		"subscriptionId": sub.ID,
		"draftRevision":  sub.DraftRevision,
		"members":        ensureNonNilSlice(sub.Members),
	})
}

func (a *App) runSubSetMembers(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool
	var jsonStr, filePath string
	var fromStdin bool

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	fp.String("json", "", &jsonStr, nil)
	fp.String("file", "f", &filePath, nil)
	fp.Bool("stdin", "", &fromStdin, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub set-members <id> --if-match REV (--json JSON | --file PATH | --stdin)"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub set-members <id> ..."); err != nil {
		return err
	}
	if !ifMatchSet {
		return usageError("--if-match <draftRevision> is required for set-members")
	}

	raw, ok, err := readInputBytes(jsonStr, filePath, fromStdin, a.Stdin)
	if err != nil {
		return err
	}
	if !ok {
		return usageError("provide members via --json, --file, or --stdin (JSON array or {\"members\": [...]})")
	}

	members, err := parseMembersJSON(raw)
	if err != nil {
		return err
	}
	sub, err := b.UpdateSubscriptionMembers(ctx, pos[0], members, ifMatch)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, sub)
}

func parseMembersJSON(raw []byte) ([]release.SubscriptionMember, error) {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		var list []release.SubscriptionMember
		if err := decodeJSONStrict([]byte(trimmed), &list); err != nil {
			return nil, usageError("invalid members JSON array: %v", err)
		}
		return list, nil
	}
	var wrapper struct {
		Members []release.SubscriptionMember `json:"members"`
	}
	if err := decodeJSONStrict([]byte(trimmed), &wrapper); err != nil {
		return nil, err
	}
	if wrapper.Members == nil {
		return []release.SubscriptionMember{}, nil
	}
	return wrapper.Members, nil
}

func (a *App) runSubAddMember(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool
	var position int
	var positionSet bool
	var enabled bool
	var enabledSet bool
	var disable bool
	var overridePairs []string

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	fp.Int("position", "", &position, &positionSet)
	fp.Bool("enabled", "", &enabled, &enabledSet)
	fp.Bool("disable", "", &disable, nil)
	fp.StringSlice("override", "", &overridePairs)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub add-member <subscription-id> <module-id> [--if-match REV] [--position N] [--enabled=BOOL] [--override K=V ...]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub add-member <subscription-id> <module-id> ..."); err != nil {
		return err
	}

	subID, modID := pos[0], pos[1]
	sub, err := b.GetSubscription(ctx, subID)
	if err != nil {
		return err
	}
	rev := sub.DraftRevision
	if ifMatchSet {
		rev = ifMatch
	}

	memberEnabled := true
	if enabledSet {
		memberEnabled = enabled
	} else if disable {
		memberEnabled = false
	}

	overrides := map[string]string{}
	for _, pair := range overridePairs {
		k, v, err := parseKeyValue(pair)
		if err != nil {
			return err
		}
		overrides[k] = v
	}

	// Update in-place if already a member (and optionally move to --position), otherwise insert.
	next := make([]release.SubscriptionMember, 0, len(sub.Members)+1)
	var existing *release.SubscriptionMember
	for _, m := range sub.Members {
		if m.InstanceID == modID {
			cp := m
			if enabledSet || disable {
				cp.Enabled = memberEnabled
			}
			if len(overrides) > 0 {
				if cp.Overrides == nil {
					cp.Overrides = map[string]string{}
				}
				for k, v := range overrides {
					cp.Overrides[k] = v
				}
			}
			existing = &cp
			if positionSet {
				continue
			}
			next = append(next, cp)
			continue
		}
		next = append(next, m)
	}
	if existing == nil || positionSet {
		var item release.SubscriptionMember
		if existing != nil {
			item = *existing
		} else {
			item = release.SubscriptionMember{
				InstanceID: modID,
				Enabled:    memberEnabled,
				Overrides:  overrides,
			}
		}
		if positionSet && position >= 0 && position < len(next) {
			next = append(next[:position], append([]release.SubscriptionMember{item}, next[position:]...)...)
		} else {
			next = append(next, item)
		}
	}
	for i := range next {
		next[i].Position = i
	}

	updated, err := b.UpdateSubscriptionMembers(ctx, subID, next, rev)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, updated)
}

func (a *App) runSubRemoveMember(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub remove-member <subscription-id> <module-id> [--if-match REV]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub remove-member <subscription-id> <module-id> [--if-match REV]"); err != nil {
		return err
	}

	subID, modID := pos[0], pos[1]
	sub, err := b.GetSubscription(ctx, subID)
	if err != nil {
		return err
	}
	rev := sub.DraftRevision
	if ifMatchSet {
		rev = ifMatch
	}

	next := make([]release.SubscriptionMember, 0, len(sub.Members))
	found := false
	for _, m := range sub.Members {
		if m.InstanceID == modID {
			found = true
			continue
		}
		next = append(next, m)
	}
	if !found {
		return &CLIError{
			Code:     "MEMBER_NOT_FOUND",
			Message:  "instance " + modID + " is not in subscription " + subID,
			Status:   http.StatusNotFound,
			ExitCode: ExitNotFound,
		}
	}
	for i := range next {
		next[i].Position = i
	}

	updated, err := b.UpdateSubscriptionMembers(ctx, subID, next, rev)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, updated)
}

func (a *App) runSubOverrides(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub overrides <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub overrides <id>"); err != nil {
		return err
	}
	sub, err := b.GetSubscription(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, map[string]any{
		"subscriptionId": sub.ID,
		"draftRevision":  sub.DraftRevision,
		"overrides":      ensureNonNilSlice(sub.Overrides),
	})
}

func (a *App) runSubSetOverrides(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool
	var jsonStr, filePath string
	var fromStdin bool

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	fp.String("json", "", &jsonStr, nil)
	fp.String("file", "f", &filePath, nil)
	fp.Bool("stdin", "", &fromStdin, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub set-overrides <id> --if-match REV (--json JSON | --file PATH | --stdin)"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub set-overrides <id> ..."); err != nil {
		return err
	}
	if !ifMatchSet {
		return usageError("--if-match <draftRevision> is required for set-overrides")
	}

	raw, ok, err := readInputBytes(jsonStr, filePath, fromStdin, a.Stdin)
	if err != nil {
		return err
	}
	if !ok {
		return usageError("provide overrides via --json, --file, or --stdin (JSON array or {\"overrides\": [...]})")
	}

	overrides, err := parseOverridesJSON(raw)
	if err != nil {
		return err
	}
	sub, err := b.UpdateSubscriptionOverrides(ctx, pos[0], overrides, ifMatch)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, sub)
}

func parseOverridesJSON(raw []byte) ([]surge.OverrideRule, error) {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		var list []surge.OverrideRule
		if err := decodeJSONStrict([]byte(trimmed), &list); err != nil {
			return nil, usageError("invalid overrides JSON array: %v", err)
		}
		return list, nil
	}
	var wrapper struct {
		Overrides []surge.OverrideRule `json:"overrides"`
	}
	if err := decodeJSONStrict([]byte(trimmed), &wrapper); err != nil {
		return nil, err
	}
	if wrapper.Overrides == nil {
		return []surge.OverrideRule{}, nil
	}
	return wrapper.Overrides, nil
}

func (a *App) runSubAddOverride(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool
	var rule surge.OverrideRule
	var enabled, enabledSet, disable bool

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	fp.String("id", "", &rule.ID, nil)
	fp.String("section", "", &rule.Section, nil)
	fp.String("action", "", &rule.Action, nil)
	fp.String("match-type", "", &rule.MatchType, nil)
	fp.String("match", "", &rule.Match, nil)
	fp.String("value", "", &rule.Value, nil)
	fp.String("comment", "", &rule.Comment, nil)
	fp.Bool("enabled", "", &enabled, &enabledSet)
	fp.Bool("disable", "", &disable, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub add-override <id> --section SEC --action append|remove|replace [--match-type exact|contains|regex] [--match STR] [--value STR] [--comment STR] [--if-match REV]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub add-override <id> ..."); err != nil {
		return err
	}
	if strings.TrimSpace(rule.Section) == "" || strings.TrimSpace(rule.Action) == "" {
		return usageError("--section and --action are required")
	}
	rule.Enabled = true
	if enabledSet && disable {
		return usageError("cannot combine --enabled with --disable")
	}
	if enabledSet {
		rule.Enabled = enabled
	} else if disable {
		rule.Enabled = false
	}
	if strings.TrimSpace(rule.ID) == "" {
		var raw [6]byte
		_, _ = rand.Read(raw[:])
		rule.ID = "ovr_" + hex.EncodeToString(raw[:])
	}

	sub, err := b.GetSubscription(ctx, pos[0])
	if err != nil {
		return err
	}
	rev := sub.DraftRevision
	if ifMatchSet {
		rev = ifMatch
	}
	next := append(append([]surge.OverrideRule{}, sub.Overrides...), rule)
	updated, err := b.UpdateSubscriptionOverrides(ctx, pos[0], next, rev)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, updated)
}

func (a *App) runSubRemoveOverride(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var ifMatch int
	var ifMatchSet bool

	fp := newFlagParser()
	fp.Int("if-match", "", &ifMatch, &ifMatchSet)
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub remove-override <subscription-id> <override-id> [--if-match REV]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub remove-override <subscription-id> <override-id> [--if-match REV]"); err != nil {
		return err
	}

	sub, err := b.GetSubscription(ctx, pos[0])
	if err != nil {
		return err
	}
	rev := sub.DraftRevision
	if ifMatchSet {
		rev = ifMatch
	}
	next := make([]surge.OverrideRule, 0, len(sub.Overrides))
	found := false
	for _, r := range sub.Overrides {
		if r.ID == pos[1] {
			found = true
			continue
		}
		next = append(next, r)
	}
	if !found {
		return &CLIError{
			Code:     "OVERRIDE_NOT_FOUND",
			Message:  "override " + pos[1] + " is not in subscription " + pos[0],
			Status:   http.StatusNotFound,
			ExitCode: ExitNotFound,
		}
	}
	updated, err := b.UpdateSubscriptionOverrides(ctx, pos[0], next, rev)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, updated)
}

func (a *App) runSubScripts(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub scripts <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub scripts <id>"); err != nil {
		return err
	}
	items, err := b.ListSubscriptionScripts(ctx, pos[0])
	if err != nil {
		return err
	}
	return writeListResult(a, opts, items, len(items))
}

func (a *App) runSubLockScript(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var scriptName, origURL string
	var lockAll bool

	fp := newFlagParser()
	fp.String("name", "", &scriptName, nil)
	fp.String("script-url", "", &origURL, nil)
	fp.Bool("all", "", &lockAll, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub lock-script <id> (--all | --script-url URL [--name NAME])"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub lock-script <id> ..."); err != nil {
		return err
	}
	if lockAll {
		locks, err := b.LockAllSubscriptionScripts(ctx, pos[0])
		if err != nil {
			return err
		}
		return writeListResult(a, opts, locks, len(locks))
	}
	if strings.TrimSpace(origURL) == "" {
		return usageError("specify --all or --script-url URL")
	}
	rec, err := b.LockSubscriptionScript(ctx, pos[0], scriptName, origURL)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, rec)
}

func (a *App) runSubUnlockScript(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub unlock-script <subscription-id> <lock-id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub unlock-script <subscription-id> <lock-id>"); err != nil {
		return err
	}
	if err := b.UnlockSubscriptionScript(ctx, pos[0], pos[1]); err != nil {
		return err
	}
	return a.writeJSON(opts, map[string]any{"ok": true, "subscriptionId": pos[0], "lockId": pos[1]})
}

func (a *App) runSubPreview(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var artifactOnly, summary bool
	var outFile string

	fp := newFlagParser()
	fp.Bool("artifact", "", &artifactOnly, nil)
	fp.Bool("summary", "", &summary, nil)
	fp.String("out", "o", &outFile, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub preview <id> [--artifact] [--summary] [--out FILE]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub preview <id> ..."); err != nil {
		return err
	}

	preview, err := b.CreatePreview(ctx, pos[0])
	if err != nil {
		return err
	}
	if outFile != "" {
		if err := mustWriteFile(outFile, []byte(preview.Artifact)); err != nil {
			return err
		}
	}
	if artifactOnly || opts.Format == "raw" {
		return a.writeRaw([]byte(preview.Artifact))
	}
	if summary {
		return a.writeJSON(opts, map[string]any{
			"id":                  preview.ID,
			"subscriptionId":      preview.SubscriptionID,
			"draftRevision":       preview.DraftRevision,
			"inputDigest":         preview.InputDigest,
			"artifactDigest":      preview.ArtifactDigest,
			"artifactBytes":       len(preview.Artifact),
			"diffLineCount":       len(preview.DiffLines),
			"changeSummary":       preview.ChangeSummary,
			"diagnostics":         ensureNonNilSlice(preview.Diagnostics),
			"risks":               ensureNonNilSlice(preview.Risks),
			"overrideHits":        ensureNonNilSlice(preview.OverrideHits),
			"unchangedFromActive": preview.UnchangedFromActive,
			"blocked":             preview.Blocked,
			"expiresAt":           preview.ExpiresAt,
			"createdAt":           preview.CreatedAt,
		})
	}
	return a.writeJSON(opts, preview)
}

func (a *App) runSubPublish(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var previewID, inputDigest, artifactDigest, idempotencyKey string
	var confirmRisks []string
	var fromPreview, confirmAllRisks bool

	fp := newFlagParser()
	fp.String("preview-id", "", &previewID, nil)
	fp.String("input-digest", "", &inputDigest, nil)
	fp.String("artifact-digest", "", &artifactDigest, nil)
	fp.StringSlice("confirm-risk", "", &confirmRisks)
	fp.Bool("confirm-all-risks", "", &confirmAllRisks, nil)
	fp.String("idempotency-key", "", &idempotencyKey, nil)
	fp.Bool("from-preview", "", &fromPreview, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub publish <id> (--preview-id ID --input-digest SHA --artifact-digest SHA | --from-preview) [--confirm-risk ID ...] [--confirm-all-risks] [--idempotency-key KEY]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub publish <id> ..."); err != nil {
		return err
	}

	subID := pos[0]
	if fromPreview {
		preview, err := b.CreatePreview(ctx, subID)
		if err != nil {
			return err
		}
		if preview.Blocked {
			return &CLIError{
				Code:     "PREVIEW_BLOCKED",
				Message:  "subscription preview has blocking compiler diagnostics; fix errors before publishing",
				Status:   http.StatusUnprocessableEntity,
				Details:  map[string]any{"previewId": preview.ID, "diagnostics": preview.Diagnostics},
				ExitCode: ExitConflict,
			}
		}
		if len(preview.Risks) > 0 {
			if confirmAllRisks {
				confirmRisks = make([]string, 0, len(preview.Risks))
				for _, r := range preview.Risks {
					confirmRisks = append(confirmRisks, r.ID)
				}
			} else {
				confirmed := map[string]bool{}
				for _, id := range confirmRisks {
					confirmed[id] = true
				}
				missing := make([]release.RiskItem, 0)
				for _, r := range preview.Risks {
					if !confirmed[r.ID] {
						missing = append(missing, r)
					}
				}
				if len(missing) > 0 {
					return &CLIError{
						Code:    "RISK_CONFIRMATION_REQUIRED",
						Message: "preview contains unconfirmed risks; review and pass --confirm-risk <id> or --confirm-all-risks",
						Status:  http.StatusConflict,
						Details: map[string]any{
							"previewId":      preview.ID,
							"inputDigest":    preview.InputDigest,
							"artifactDigest": preview.ArtifactDigest,
							"risks":          missing,
						},
						ExitCode: ExitConflict,
					}
				}
			}
		}
		previewID = preview.ID
		inputDigest = preview.InputDigest
		artifactDigest = preview.ArtifactDigest
	} else {
		if strings.TrimSpace(previewID) == "" || strings.TrimSpace(inputDigest) == "" || strings.TrimSpace(artifactDigest) == "" {
			return usageError("specify --preview-id, --input-digest, and --artifact-digest (or use --from-preview)")
		}
	}

	if confirmRisks == nil {
		confirmRisks = []string{}
	}
	resp, err := b.PublishRelease(ctx, subID, release.PublishRequest{
		PreviewID:              previewID,
		ExpectedInputDigest:    inputDigest,
		ExpectedArtifactDigest: artifactDigest,
		ConfirmedRiskIDs:       confirmRisks,
		IdempotencyKey:         idempotencyKey,
	})
	if err != nil {
		return err
	}
	return a.writeJSON(opts, resp)
}

func (a *App) runSubReleases(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var limit, offset int
	var summary bool
	fp := newFlagParser()
	fp.Int("limit", "", &limit, nil)
	fp.Int("offset", "", &offset, nil)
	fp.Bool("summary", "", &summary, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora sub releases <id> [--summary] [--limit N] [--offset N]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora sub releases <id> ..."); err != nil {
		return err
	}
	items, total, err := b.ListReleases(ctx, pos[0], limit, offset)
	if err != nil {
		return err
	}
	if summary {
		for i := range items {
			items[i].Artifact = ""
		}
	}
	return writeListResult(a, opts, items, total)
}

func (a *App) runSubPinRelease(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub pin-release <subscription-id> <release-id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub pin-release <subscription-id> <release-id>"); err != nil {
		return err
	}
	item, err := b.TogglePinRelease(ctx, pos[0], pos[1])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runSubRollback(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub rollback <subscription-id> <release-id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub rollback <subscription-id> <release-id>"); err != nil {
		return err
	}
	resp, err := b.RollbackSubscription(ctx, pos[0], pos[1])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, resp)
}

func (a *App) runSubDownload(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var outFile string
	fp := newFlagParser()
	fp.String("out", "o", &outFile, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 2, "modora sub download <sub-token> <slug> [--out FILE]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 2, "modora sub download <sub-token> <slug> [--out FILE]"); err != nil {
		return err
	}

	slug := strings.TrimSuffix(pos[1], ".sgmodule")
	res, err := b.DownloadSubscription(ctx, pos[0], slug)
	if err != nil {
		return err
	}
	if outFile != "" {
		if err := mustWriteFile(outFile, res.Artifact); err != nil {
			return err
		}
		return a.writeJSON(opts, map[string]any{
			"ok":     true,
			"slug":   slug,
			"out":    outFile,
			"bytes":  len(res.Artifact),
			"etag":   res.ETag,
			"sha256": res.SHA256,
		})
	}
	if opts.Format == "raw" {
		return a.writeRaw(res.Artifact)
	}
	return a.writeJSON(opts, map[string]any{
		"slug":     slug,
		"etag":     res.ETag,
		"sha256":   res.SHA256,
		"bytes":    len(res.Artifact),
		"artifact": string(res.Artifact),
	})
}
