package cli

import (
	"context"
	"encoding/json"
	"strings"

	"modora.local/server/internal/release"
)

func (a *App) runPolicy(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora policy <list|set> [args]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "list", "get", "ls":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora policy list"); err != nil {
			return err
		}
		items, err := b.GetPolicies(ctx)
		if err != nil {
			return err
		}
		return writeListResult(a, opts, items, len(items))

	case "set":
		var jsonStr, filePath string
		var fromStdin bool
		fp := newFlagParser()
		fp.String("json", "", &jsonStr, nil)
		fp.String("file", "f", &filePath, nil)
		fp.Bool("stdin", "", &fromStdin, nil)
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}

		var policies []string
		raw, hasPayload, err := readInputBytes(jsonStr, filePath, fromStdin, a.Stdin)
		if err != nil {
			return err
		}
		if hasPayload {
			trimmed := strings.TrimSpace(string(raw))
			if strings.HasPrefix(trimmed, "[") {
				if err := json.Unmarshal([]byte(trimmed), &policies); err != nil {
					return usageError("invalid policies JSON array: %v", err)
				}
			} else {
				var wrapper struct {
					Policies []string `json:"policies"`
				}
				if err := decodeJSONStrict([]byte(trimmed), &wrapper); err != nil {
					return err
				}
				policies = wrapper.Policies
			}
		} else {
			policies = pos
		}
		out, err := b.UpdatePolicies(ctx, policies)
		if err != nil {
			return err
		}
		return writeListResult(a, opts, out, len(out))

	default:
		return usageError("unknown policy subcommand %q; run 'modora help policy'", action)
	}
}

func (a *App) runToken(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora token <list|create|revoke> [flags]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "list", "ls":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora token list"); err != nil {
			return err
		}
		items, err := b.ListTokens(ctx)
		if err != nil {
			return err
		}
		return writeListResult(a, opts, items, len(items))

	case "create", "new":
		var name, scopesCSV string
		var expiresDays int
		var expiresSet bool
		fp := newFlagParser()
		fp.String("name", "", &name, nil)
		fp.String("scopes", "", &scopesCSV, nil)
		fp.Int("expires-days", "", &expiresDays, &expiresSet)
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora token create --name NAME --scopes read,write_draft[,publish,rollback] [--expires-days N]"); err != nil {
			return err
		}
		if strings.TrimSpace(name) == "" {
			return usageError("--name is required")
		}
		scopes := splitCSV(scopesCSV)
		if len(scopes) == 0 {
			return usageError("--scopes is required (comma-separated: read,write_draft,publish,rollback)")
		}
		var expPtr *int
		if expiresSet {
			expPtr = &expiresDays
		}
		res, err := b.CreateToken(ctx, name, scopes, expPtr)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, res)

	case "revoke", "delete", "rm":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := requireArgs(pos, 1, "modora token revoke <id>"); err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 1, "modora token revoke <id>"); err != nil {
			return err
		}
		rec, err := b.RevokeToken(ctx, pos[0])
		if err != nil {
			return err
		}
		return a.writeJSON(opts, rec)

	default:
		return usageError("unknown token subcommand %q; run 'modora help token'", action)
	}
}

func (a *App) runNotify(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora notify <get|set|test> [flags]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "get", "show":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora notify get"); err != nil {
			return err
		}
		view, err := b.GetNotificationConfig(ctx)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, view)

	case "set", "update":
		var enabled, enabledSet bool
		var barkURL, webhookURL, eventsCSV string
		var barkSet, webhookSet, eventsSet bool
		var jsonStr, filePath string
		var fromStdin bool

		fp := newFlagParser()
		fp.Bool("enabled", "", &enabled, &enabledSet)
		fp.String("bark-url", "", &barkURL, &barkSet)
		fp.String("webhook-url", "", &webhookURL, &webhookSet)
		fp.String("events", "", &eventsCSV, &eventsSet)
		fp.String("json", "", &jsonStr, nil)
		fp.String("file", "f", &filePath, nil)
		fp.Bool("stdin", "", &fromStdin, nil)

		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora notify set [--enabled=BOOL] [--bark-url URL] [--webhook-url URL] [--events a,b] [--json JSON | --file PATH | --stdin]"); err != nil {
			return err
		}

		var req release.UpdateNotificationConfigRequest
		raw, hasPayload, err := readInputBytes(jsonStr, filePath, fromStdin, a.Stdin)
		if err != nil {
			return err
		}
		if hasPayload {
			if err := decodeJSONStrict(raw, &req); err != nil {
				return err
			}
		} else {
			current, err := b.GetNotificationConfig(ctx)
			if err != nil {
				return err
			}
			req.Enabled = current.Enabled
			req.Events = current.Events
		}

		if enabledSet {
			req.Enabled = enabled
		}
		if barkSet {
			req.BarkURL = &barkURL
		}
		if webhookSet {
			req.WebhookURL = &webhookURL
		}
		if eventsSet {
			req.Events = splitCSV(eventsCSV)
		}
		if !hasPayload && !enabledSet && !barkSet && !webhookSet && !eventsSet {
			return usageError("specify at least one of --enabled, --bark-url, --webhook-url, --events, --json, --file, or --stdin")
		}

		view, err := b.UpdateNotificationConfig(ctx, req)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, view)

	case "test":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora notify test"); err != nil {
			return err
		}
		results, err := b.TestNotification(ctx)
		if err != nil {
			return err
		}
		return writeListResult(a, opts, results, len(results))

	default:
		return usageError("unknown notify subcommand %q; run 'modora help notify'", action)
	}
}

func (a *App) runUnattended(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora unattended <status|enable|disable|run|runs|run-detail> [flags]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "status", "get":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora unattended status"); err != nil {
			return err
		}
		st, err := b.GetUnattendedStatus(ctx)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, st)

	case "enable":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora unattended enable"); err != nil {
			return err
		}
		st, err := b.SetUnattendedEnabled(ctx, true)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, st)

	case "disable":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora unattended disable"); err != nil {
			return err
		}
		st, err := b.SetUnattendedEnabled(ctx, false)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, st)

	case "run", "trigger":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora unattended run"); err != nil {
			return err
		}
		run, err := b.TriggerUnattendedRun(ctx)
		if err != nil {
			return err
		}
		return a.writeJSON(opts, run)

	case "runs":
		var limit int
		fp := newFlagParser()
		fp.Int("limit", "", &limit, nil)
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 0, "modora unattended runs [--limit N]"); err != nil {
			return err
		}
		runs, err := b.ListUnattendedRuns(ctx, limit)
		if err != nil {
			return err
		}
		return writeListResult(a, opts, runs, len(runs))

	case "run-detail", "get-run", "show-run":
		fp := newFlagParser()
		pos, err := fp.Parse(rest)
		if err != nil {
			return err
		}
		if err := requireArgs(pos, 1, "modora unattended run-detail <run-id>"); err != nil {
			return err
		}
		if err := rejectExtraArgs(pos, 1, "modora unattended run-detail <run-id>"); err != nil {
			return err
		}
		detail, err := b.GetUnattendedRun(ctx, pos[0])
		if err != nil {
			return err
		}
		return a.writeJSON(opts, detail)

	default:
		return usageError("unknown unattended subcommand %q; run 'modora help unattended'", action)
	}
}

func (a *App) runAudit(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) > 0 && (strings.ToLower(args[0]) == "list" || strings.ToLower(args[0]) == "ls") {
		args = args[1:]
	}
	var query, action, actor string
	var limit, offset int

	fp := newFlagParser()
	fp.String("q", "", &query, nil)
	fp.String("query", "", &query, nil)
	fp.String("action", "", &action, nil)
	fp.String("actor-filter", "", &actor, nil)
	fp.Int("limit", "", &limit, nil)
	fp.Int("offset", "", &offset, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora audit [list] [--q STR] [--action ACTION] [--actor-filter ACTOR] [--limit N] [--offset N]"); err != nil {
		return err
	}
	items, total, err := b.ListAuditEvents(ctx, release.AuditFilter{
		Query:  query,
		Action: action,
		Actor:  actor,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return err
	}
	return writeListResult(a, opts, items, total)
}
