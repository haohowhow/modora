package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modora.local/server/internal/release"
)

func (a *App) runModule(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	if len(args) == 0 {
		return usageError("usage: modora module <list|get|import|clone|update|archive|check-update|check-updates|accept-update|dismiss-update|args|set-args> [flags]")
	}
	action := strings.ToLower(args[0])
	rest := args[1:]

	switch action {
	case "list", "ls":
		return a.runModuleList(ctx, b, opts, rest)
	case "get", "show":
		return a.runModuleGet(ctx, b, opts, rest)
	case "import", "add":
		return a.runModuleImport(ctx, b, opts, rest)
	case "clone", "duplicate":
		return a.runModuleClone(ctx, b, opts, rest)
	case "update", "patch":
		return a.runModuleUpdate(ctx, b, opts, rest)
	case "archive", "delete", "rm":
		return a.runModuleArchive(ctx, b, opts, rest)
	case "check-update":
		return a.runModuleCheckUpdate(ctx, b, opts, rest)
	case "check-updates", "check-all":
		return a.runModuleCheckAllUpdates(ctx, b, opts, rest)
	case "accept-update":
		return a.runModuleAcceptUpdate(ctx, b, opts, rest)
	case "dismiss-update":
		return a.runModuleDismissUpdate(ctx, b, opts, rest)
	case "args", "arguments":
		return a.runModuleArgs(ctx, b, opts, rest)
	case "set-args", "set-arguments":
		return a.runModuleSetArgs(ctx, b, opts, rest)
	default:
		return usageError("unknown module subcommand %q; run 'modora help module'", action)
	}
}

func (a *App) runModuleList(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var query, kind string
	var enabled, enabledSet bool
	var hasUpdate, hasUpdateSet bool
	var summary bool
	var limit, offset int

	fp := newFlagParser()
	fp.String("q", "", &query, nil)
	fp.String("query", "", &query, nil)
	fp.String("kind", "", &kind, nil)
	fp.Bool("enabled", "", &enabled, &enabledSet)
	fp.Bool("has-update", "", &hasUpdate, &hasUpdateSet)
	fp.Bool("summary", "", &summary, nil)
	fp.Int("limit", "", &limit, nil)
	fp.Int("offset", "", &offset, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora module list [--q STR] [--kind url|text|file] [--enabled=BOOL] [--has-update=BOOL] [--summary] [--limit N] [--offset N]"); err != nil {
		return err
	}

	filter := release.ModuleFilter{
		Query:  query,
		Kind:   strings.ToLower(strings.TrimSpace(kind)),
		Limit:  limit,
		Offset: offset,
	}
	if enabledSet {
		filter.Enabled = &enabled
	}
	if hasUpdateSet {
		filter.HasUpdate = &hasUpdate
	}
	items, total, err := b.ListModules(ctx, filter)
	if err != nil {
		return err
	}
	if summary {
		for i := range items {
			items[i].RawContent = ""
			if items[i].CandidateUpdate != nil {
				cand := *items[i].CandidateUpdate
				cand.RawContent = ""
				items[i].CandidateUpdate = &cand
			}
		}
	}
	return writeListResult(a, opts, items, total)
}

func (a *App) runModuleGet(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module get <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module get <id>"); err != nil {
		return err
	}
	item, err := b.GetModule(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleImport(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var urls []string
	var filePath, textContent, alias, label, kind string
	var fromStdin bool

	fp := newFlagParser()
	fp.StringSlice("from-url", "", &urls)
	fp.StringSlice("source-url", "u", &urls)
	fp.String("file", "f", &filePath, nil)
	fp.String("text", "", &textContent, nil)
	fp.Bool("stdin", "", &fromStdin, nil)
	fp.String("alias", "", &alias, nil)
	fp.String("label", "", &label, nil)
	fp.String("kind", "", &kind, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	// Positional URLs are also accepted for convenience (e.g. `modora module import https://...`).
	for _, p := range pos {
		if strings.HasPrefix(p, "https://") || strings.HasPrefix(p, "http://") {
			urls = append(urls, p)
		} else if filePath == "" && textContent == "" && !fromStdin {
			filePath = p
		} else {
			return usageError("unexpected positional argument %q; usage: modora module import (--source-url URL... | --file PATH | --text CONTENT | --stdin) [--alias NAME] [--label LABEL]", p)
		}
	}

	modes := 0
	if len(urls) > 0 {
		modes++
	}
	if filePath != "" {
		modes++
	}
	if textContent != "" {
		modes++
	}
	if fromStdin {
		modes++
	}
	if modes == 0 {
		return usageError("specify one of --source-url (or positional URL), --file, --text, or --stdin")
	}
	if modes > 1 {
		return usageError("specify only one import source (--source-url, --file, --text, or --stdin)")
	}

	if len(urls) > 0 {
		results, err := b.BatchImportURLs(ctx, urls)
		if err != nil {
			return err
		}
		// Single URL import: apply custom alias if requested and return the module directly on success.
		if len(urls) == 1 && len(results) == 1 {
			r := results[0]
			if r.Status != "success" {
				code := r.ErrorCode
				if code == "" {
					code = "IMPORT_FAILED"
				}
				return &CLIError{
					Code:     code,
					Message:  r.ErrorMessage,
					ExitCode: ExitError,
				}
			}
			if strings.TrimSpace(alias) != "" {
				updated, err := b.UpdateModule(ctx, r.InstanceID, &alias, nil)
				if err != nil {
					return err
				}
				return a.writeJSON(opts, updated)
			}
			mod, err := b.GetModule(ctx, r.InstanceID)
			if err != nil {
				return a.writeJSON(opts, r)
			}
			return a.writeJSON(opts, mod)
		}
		succeeded, failed := 0, 0
		for _, r := range results {
			if r.Status == "success" {
				succeeded++
			} else {
				failed++
			}
		}
		return a.writeJSON(opts, map[string]any{
			"results":   ensureNonNilSlice(results),
			"succeeded": succeeded,
			"failed":    failed,
		})
	}

	var rawContent string
	inKind := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case filePath != "":
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return &CLIError{Code: "IO_ERROR", Message: "read module file: " + err.Error(), ExitCode: ExitError}
		}
		rawContent = string(raw)
		if inKind == "" {
			inKind = "file"
		}
		if label == "" {
			label = filepath.Base(filePath)
		}
	case fromStdin:
		raw, err := io.ReadAll(a.Stdin)
		if err != nil {
			return &CLIError{Code: "IO_ERROR", Message: "read stdin: " + err.Error(), ExitCode: ExitError}
		}
		rawContent = string(raw)
		if inKind == "" {
			inKind = "text"
		}
	default:
		rawContent = textContent
		if inKind == "" {
			inKind = "text"
		}
	}

	mod, err := b.ImportTextModule(ctx, release.ImportTextRequest{
		Kind:        inKind,
		Alias:       alias,
		SourceLabel: label,
		RawContent:  rawContent,
	})
	if err != nil {
		return err
	}
	return a.writeJSON(opts, mod)
}

func (a *App) runModuleClone(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var alias string
	fp := newFlagParser()
	fp.String("alias", "", &alias, nil)
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module clone <source-module-id> [--alias NAME]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module clone <source-module-id> [--alias NAME]"); err != nil {
		return err
	}
	item, err := b.CloneModule(ctx, pos[0], alias)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleUpdate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var alias string
	var aliasSet bool
	var enabled, enabledSet bool
	var enableFlag, disableFlag bool

	fp := newFlagParser()
	fp.String("alias", "", &alias, &aliasSet)
	fp.Bool("enabled", "", &enabled, &enabledSet)
	fp.Bool("enable", "", &enableFlag, nil)
	fp.Bool("disable", "", &disableFlag, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module update <id> [--alias NAME] [--enabled=BOOL | --enable | --disable]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module update <id> [--alias NAME] [--enabled=BOOL | --enable | --disable]"); err != nil {
		return err
	}
	if enableFlag && disableFlag {
		return usageError("cannot combine --enable and --disable")
	}

	var aliasPtr *string
	if aliasSet {
		aliasPtr = &alias
	}
	var enabledPtr *bool
	if enabledSet {
		enabledPtr = &enabled
	} else if enableFlag {
		v := true
		enabledPtr = &v
	} else if disableFlag {
		v := false
		enabledPtr = &v
	}
	if aliasPtr == nil && enabledPtr == nil {
		return usageError("specify at least one of --alias, --enabled, --enable, or --disable")
	}

	item, err := b.UpdateModule(ctx, pos[0], aliasPtr, enabledPtr)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleArchive(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module archive <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module archive <id>"); err != nil {
		return err
	}
	if err := b.ArchiveModule(ctx, pos[0]); err != nil {
		return err
	}
	return a.writeJSON(opts, map[string]any{"ok": true, "archived": true, "id": pos[0]})
}

func (a *App) runModuleCheckUpdate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module check-update <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module check-update <id>"); err != nil {
		return err
	}
	item, err := b.CheckModuleUpdate(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleCheckAllUpdates(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora module check-updates"); err != nil {
		return err
	}
	res, err := b.CheckAllModuleUpdates(ctx)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, res)
}

func (a *App) runModuleAcceptUpdate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module accept-update <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module accept-update <id>"); err != nil {
		return err
	}
	item, err := b.AcceptModuleCandidate(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleDismissUpdate(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module dismiss-update <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module dismiss-update <id>"); err != nil {
		return err
	}
	item, err := b.DismissModuleCandidate(ctx, pos[0])
	if err != nil {
		return err
	}
	return a.writeJSON(opts, item)
}

func (a *App) runModuleArgs(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module args <id>"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module args <id>"); err != nil {
		return err
	}
	items, err := b.GetModuleArguments(ctx, pos[0])
	if err != nil {
		return err
	}
	return writeListResult(a, opts, items, len(items))
}

func (a *App) runModuleSetArgs(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var setPairs, unsetKeys []string
	var sensitiveCSV string
	var sensitiveSet, clearSensitive bool
	var jsonStr, filePath string
	var fromStdin bool

	fp := newFlagParser()
	fp.StringSlice("set", "s", &setPairs)
	fp.StringSlice("unset", "u", &unsetKeys)
	fp.String("sensitive", "", &sensitiveCSV, &sensitiveSet)
	fp.Bool("clear-sensitive", "", &clearSensitive, nil)
	fp.String("json", "", &jsonStr, nil)
	fp.String("file", "f", &filePath, nil)
	fp.Bool("stdin", "", &fromStdin, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := requireArgs(pos, 1, "modora module set-args <id> [--set KEY=VAL ...] [--unset KEY ...] [--sensitive a,b | --clear-sensitive] [--json JSON | --file PATH | --stdin]"); err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 1, "modora module set-args <id> ..."); err != nil {
		return err
	}

	req := release.PatchArgumentsRequest{
		Set:   map[string]string{},
		Unset: []string{},
	}

	raw, hasPayload, err := readInputBytes(jsonStr, filePath, fromStdin, a.Stdin)
	if err != nil {
		return err
	}
	if hasPayload {
		if err := decodeJSONStrict(raw, &req); err != nil {
			return err
		}
		if req.Set == nil {
			req.Set = map[string]string{}
		}
		if req.Unset == nil {
			req.Unset = []string{}
		}
	}

	for _, pair := range setPairs {
		k, v, err := parseKeyValue(pair)
		if err != nil {
			return err
		}
		req.Set[k] = v
	}
	for _, k := range unsetKeys {
		req.Unset = append(req.Unset, k)
	}
	if clearSensitive {
		empty := []string{}
		req.SensitiveArgs = &empty
	} else if sensitiveSet {
		parsed := splitCSV(sensitiveCSV)
		req.SensitiveArgs = &parsed
	}

	if !hasPayload && len(req.Set) == 0 && len(req.Unset) == 0 && req.SensitiveArgs == nil {
		return usageError("specify at least one of --set, --unset, --sensitive, --clear-sensitive, --json, --file, or --stdin")
	}

	resp, err := b.PatchModuleArguments(ctx, pos[0], req)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, resp)
}
