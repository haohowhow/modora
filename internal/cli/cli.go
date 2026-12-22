package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"modora.local/server/internal/config"
)

// GlobalOptions holds flags accepted before or after any CLI subcommand.
type GlobalOptions struct {
	URL          string
	URLSet       bool
	Token        string
	TokenSet     bool
	Direct       bool
	DBPath       string
	DBSet        bool
	KeyFile      string
	KeyFileSet   bool
	PublicURL    string
	PublicURLSet bool
	Actor        string
	TimeoutRaw   string
	Format       string
	Compact      bool
	Help         bool
}

// App encapsulates I/O streams, environment lookup, and backend factories for testability.
type App struct {
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	Getenv        func(string) string
	DirectOptions func(DirectOptions) DirectOptions
}

// NewApp returns an App wired to standard process stdio and os.Getenv.
func NewApp() *App {
	return &App{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Getenv: os.Getenv,
	}
}

// Run executes the CLI using default stdio and returns the process exit code.
func Run(ctx context.Context, args []string) int {
	return NewApp().Run(ctx, args)
}

// IsOpsCommand reports whether arg is one of the pre-existing server/ops subcommands
// handled directly by cmd/modora/main.go.
func IsOpsCommand(arg string) bool {
	switch arg {
	case "serve", "migrate", "admin", "backup", "restore", "verify", "mcp", "version":
		return true
	default:
		return false
	}
}

// Run parses args, executes the requested command, writes output/errors, and returns an exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	if a.Stdin == nil {
		a.Stdin = os.Stdin
	}
	if a.Stdout == nil {
		a.Stdout = os.Stdout
	}
	if a.Stderr == nil {
		a.Stderr = os.Stderr
	}
	if a.Getenv == nil {
		a.Getenv = os.Getenv
	}

	opts := GlobalOptions{
		Format: "json",
	}
	rest, err := extractGlobalFlags(args, &opts)
	if err != nil {
		return a.writeError(opts, err)
	}
	if opts.Compact {
		opts.Format = "compact"
	}
	switch opts.Format {
	case "", "json", "compact", "raw":
	default:
		return a.writeError(opts, usageError("invalid --format %q (must be json, compact, or raw)", opts.Format))
	}

	// Optional transparent `ctl` prefix so both `modora module list` and `modora ctl module list` work.
	if len(rest) > 0 && rest[0] == "ctl" {
		rest = rest[1:]
	}

	if len(rest) == 0 {
		if opts.Help {
			a.writeHelp(nil)
			return ExitOK
		}
		a.writeHelp(nil)
		return ExitUsage
	}

	cmd := rest[0]
	subArgs := rest[1:]

	if cmd == "help" {
		a.writeHelp(subArgs)
		return ExitOK
	}
	if opts.Help {
		a.writeHelp(rest)
		return ExitOK
	}
	if cmd == "schema" || cmd == "commands" {
		if err := a.runSchema(opts, subArgs); err != nil {
			return a.writeError(opts, err)
		}
		return ExitOK
	}

	// Validate top-level command before opening DB/HTTP backend so typos fail fast.
	canonical := canonicalResource(cmd)
	if canonical == "" {
		return a.writeError(opts, usageError("unknown command %q; run 'modora help' or 'modora schema'", cmd))
	}

	backend, err := a.openBackend(ctx, opts)
	if err != nil {
		return a.writeError(opts, err)
	}
	defer func() { _ = backend.Close() }()

	var runErr error
	switch canonical {
	case "status":
		runErr = a.runStatus(ctx, backend, opts, subArgs)
	case "health":
		runErr = a.runHealth(ctx, backend, opts, subArgs)
	case "meta":
		runErr = a.runMeta(ctx, backend, opts, subArgs)
	case "api":
		runErr = a.runAPI(ctx, backend, opts, subArgs)
	case "module":
		runErr = a.runModule(ctx, backend, opts, subArgs)
	case "subscription":
		runErr = a.runSubscription(ctx, backend, opts, subArgs)
	case "policy":
		runErr = a.runPolicy(ctx, backend, opts, subArgs)
	case "token":
		runErr = a.runToken(ctx, backend, opts, subArgs)
	case "notify":
		runErr = a.runNotify(ctx, backend, opts, subArgs)
	case "unattended":
		runErr = a.runUnattended(ctx, backend, opts, subArgs)
	case "audit":
		runErr = a.runAudit(ctx, backend, opts, subArgs)
	default:
		runErr = usageError("unknown command %q; run 'modora help' or 'modora schema'", cmd)
	}
	if runErr != nil {
		return a.writeError(opts, runErr)
	}
	return ExitOK
}

func canonicalResource(cmd string) string {
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "status":
		return "status"
	case "health":
		return "health"
	case "meta":
		return "meta"
	case "api":
		return "api"
	case "module", "modules", "mod":
		return "module"
	case "subscription", "subscriptions", "sub", "subs":
		return "subscription"
	case "policy", "policies":
		return "policy"
	case "token", "tokens":
		return "token"
	case "notify", "notification", "notifications":
		return "notify"
	case "unattended":
		return "unattended"
	case "audit", "audit-events":
		return "audit"
	default:
		return ""
	}
}

func (a *App) openBackend(ctx context.Context, opts GlobalOptions) (Backend, error) {
	if opts.Direct && opts.URLSet {
		return nil, usageError("--direct and --url cannot be combined")
	}

	token := opts.Token
	if !opts.TokenSet {
		token = strings.TrimSpace(a.Getenv("MODORA_API_TOKEN"))
	} else if strings.TrimSpace(opts.Token) == "" && strings.TrimSpace(a.Getenv("MODORA_API_TOKEN")) != "" {
		return nil, usageError("--token must not be empty when MODORA_API_TOKEN is set")
	}

	useDirect := opts.Direct || (!opts.URLSet && strings.TrimSpace(a.Getenv("MODORA_URL")) == "" && (opts.DBSet || opts.KeyFileSet))
	if useDirect {
		dbPath := "data/modora.db"
		if envDB := strings.TrimSpace(a.Getenv("MODORA_DB")); envDB != "" {
			dbPath = envDB
		}
		if opts.DBSet {
			dbPath = opts.DBPath
		}
		keyFile := strings.TrimSpace(a.Getenv("MODORA_KEY_FILE"))
		if opts.KeyFileSet {
			keyFile = opts.KeyFile
		}
		publicURL := strings.TrimRight(strings.TrimSpace(a.Getenv("MODORA_PUBLIC_URL")), "/")
		if opts.PublicURLSet {
			publicURL = strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/")
		}
		if publicURL != "" {
			if err := config.ValidatePublicURL(publicURL); err != nil {
				return nil, usageError("%s", err.Error())
			}
		} else {
			publicURL = defaultHTTPURL(a.Getenv("MODORA_LISTEN"))
		}
		retainReleases := 30
		if raw := strings.TrimSpace(a.Getenv("MODORA_RETAIN_RELEASES")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return nil, &CLIError{Code: "CONFIG_ERROR", Message: fmt.Sprintf("invalid MODORA_RETAIN_RELEASES %q: must be >= 1", raw), ExitCode: ExitError}
			}
			retainReleases = n
		}
		checkInterval := 6 * time.Hour
		if raw := strings.TrimSpace(a.Getenv("MODORA_CHECK_INTERVAL")); raw != "" {
			d, err := time.ParseDuration(raw)
			if err != nil || d <= 0 {
				return nil, &CLIError{Code: "CONFIG_ERROR", Message: fmt.Sprintf("invalid MODORA_CHECK_INTERVAL %q: must be a positive duration", raw), ExitCode: ExitError}
			}
			checkInterval = d
		}
		unattendedEnabled := false
		if raw := strings.TrimSpace(a.Getenv("MODORA_UNATTENDED")); raw != "" {
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, &CLIError{Code: "CONFIG_ERROR", Message: fmt.Sprintf("invalid MODORA_UNATTENDED %q: must be a boolean", raw), ExitCode: ExitError}
			}
			unattendedEnabled = b
		}
		dopts := DirectOptions{
			DBPath:            dbPath,
			KeyFile:           keyFile,
			PublicURL:         publicURL,
			RetainReleases:    retainReleases,
			CheckInterval:     checkInterval,
			UnattendedEnabled: unattendedEnabled,
			Token:             token,
			Actor:             opts.Actor,
		}
		if a.DirectOptions != nil {
			dopts = a.DirectOptions(dopts)
		}
		return NewDirectBackend(ctx, dopts)
	}

	baseURL := opts.URL
	if !opts.URLSet {
		baseURL = strings.TrimSpace(a.Getenv("MODORA_URL"))
	}
	if baseURL == "" {
		baseURL = defaultHTTPURL(a.Getenv("MODORA_LISTEN"))
	}

	timeout := 30 * time.Second
	rawTimeout := strings.TrimSpace(opts.TimeoutRaw)
	if rawTimeout == "" {
		rawTimeout = strings.TrimSpace(a.Getenv("MODORA_CLI_TIMEOUT"))
	}
	if rawTimeout != "" {
		d, err := time.ParseDuration(rawTimeout)
		if err != nil || d <= 0 {
			return nil, usageError("invalid timeout %q: must be a positive duration (e.g. 30s)", rawTimeout)
		}
		timeout = d
	}

	return NewHTTPBackend(baseURL, token, timeout), nil
}

func defaultHTTPURL(listen string) string {
	host := strings.TrimSpace(listen)
	if host == "" {
		host = "127.0.0.1:8765"
	}
	if strings.HasPrefix(host, ":") {
		host = "127.0.0.1" + host
	} else if strings.HasPrefix(host, "0.0.0.0:") {
		host = "127.0.0.1:" + strings.TrimPrefix(host, "0.0.0.0:")
	} else if strings.HasPrefix(host, "[::]:") {
		host = "127.0.0.1:" + strings.TrimPrefix(host, "[::]:")
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return strings.TrimRight(host, "/")
	}
	return "http://" + host
}

func (a *App) writeJSON(opts GlobalOptions, v any) error {
	var b []byte
	var err error
	if opts.Format == "compact" {
		b, err = json.Marshal(v)
	} else {
		b, err = json.MarshalIndent(v, "", "  ")
	}
	if err != nil {
		return &CLIError{Code: "ENCODE_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	_, err = a.Stdout.Write(append(b, '\n'))
	if err != nil {
		return &CLIError{Code: "IO_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return nil
}

func (a *App) writeRaw(content []byte) error {
	if _, err := a.Stdout.Write(content); err != nil {
		return &CLIError{Code: "IO_ERROR", Message: err.Error(), ExitCode: ExitError}
	}
	return nil
}

func (a *App) writeError(opts GlobalOptions, err error) int {
	var cliErr *CLIError
	if !errors.As(err, &cliErr) {
		cliErr = &CLIError{
			Code:     "INTERNAL_ERROR",
			Message:  err.Error(),
			ExitCode: ExitError,
		}
	}
	exitCode := cliErr.ExitCode
	if exitCode <= 0 {
		exitCode = ExitError
	}
	payload := map[string]any{"error": cliErr}
	var encoded []byte
	if opts.Format == "compact" {
		encoded, _ = json.Marshal(payload)
	} else {
		encoded, _ = json.MarshalIndent(payload, "", "  ")
	}
	_, _ = a.Stderr.Write(append(encoded, '\n'))
	return exitCode
}

func requireArgs(pos []string, min int, usage string) error {
	if len(pos) < min {
		return usageError("missing required arguments; usage: %s", usage)
	}
	return nil
}

func rejectExtraArgs(pos []string, max int, usage string) error {
	if len(pos) > max {
		return usageError("unexpected argument %q; usage: %s", pos[max], usage)
	}
	return nil
}

func ensureNonNilSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func writeListResult[T any](a *App, opts GlobalOptions, items []T, total int) error {
	return a.writeJSON(opts, map[string]any{
		"items": ensureNonNilSlice(items),
		"total": total,
	})
}

func mustWriteFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return &CLIError{Code: "IO_ERROR", Message: fmt.Sprintf("write %q: %v", path, err), ExitCode: ExitError}
	}
	return nil
}
