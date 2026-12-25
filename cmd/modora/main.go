package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/cli"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/httpapi"
	"modora.local/server/internal/jobs"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/store"
	"modora.local/server/internal/unattended"
	"modora.local/server/internal/webui"
	"modora.local/server/migrations"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "version":
		info := config.CurrentBuildInfo()
		fmt.Printf("modora %s (commit=%s build_time=%s)\n", info.Version, info.Commit, info.BuildTime)
	case "migrate":
		if err := runMigrate(logger); err != nil {
			logger.Error("migration failed", "error", err)
			os.Exit(1)
		}
	case "admin":
		if err := runAdmin(os.Args[2:]); err != nil {
			logger.Error("admin command failed", "error", err)
			os.Exit(1)
		}
	case "backup":
		if err := runBackup(os.Args[2:], logger); err != nil {
			logger.Error("backup failed", "error", err)
			os.Exit(1)
		}
	case "restore":
		if err := runRestore(os.Args[2:], logger); err != nil {
			logger.Error("restore failed", "error", err)
			os.Exit(1)
		}
	case "verify":
		if err := runVerify(); err != nil {
			logger.Error("verify failed", "error", err)
			os.Exit(1)
		}
	case "mcp":
		if err := runMCP(logger); err != nil {
			logger.Error("mcp server failed", "error", err)
			os.Exit(1)
		}
	case "serve":
		if len(os.Args) > 2 && (os.Args[2] == "-h" || os.Args[2] == "--help") {
			fmt.Println("usage: modora serve (starts HTTP server, embedded Web UI, and unattended scheduler)")
			return
		}
		if err := runServe(logger); err != nil {
			logger.Error("server exited with error", "error", err)
			os.Exit(1)
		}
	default:
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := cli.Run(ctx, os.Args[1:])
		stop()
		os.Exit(code)
	}
}

func runMigrate(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	applied, err := st.Migrate(context.Background(), migrations.FS)
	if err != nil {
		return err
	}
	ver, _ := st.SchemaVersion(context.Background())
	logger.Info("database migrations complete", "db", cfg.DBPath, "applied", applied, "schema_version", ver)
	return nil
}

func runAdmin(args []string) error {
	if len(args) == 0 || args[0] != "init" {
		return fmt.Errorf("usage: modora admin init")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		return err
	}
	authSvc := auth.NewService(st.DB(), time.Now)
	exists, err := authSvc.AdminExists(context.Background())
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("administrator already initialized")
	}
	password := os.Getenv("MODORA_ADMIN_PASSWORD")
	if password == "" {
		var err error
		password, err = readAdminPassword()
		if err != nil {
			return err
		}
	}
	if err := authSvc.InitAdmin(context.Background(), "admin", password); err != nil {
		return err
	}
	fmt.Println("administrator initialized")
	return nil
}

func runBackup(args []string, logger *slog.Logger) error {
	var encrypt bool
	var outPath string
	for _, arg := range args {
		switch arg {
		case "--encrypt":
			encrypt = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unknown flag %q (usage: modora backup <output-path> [--encrypt])", arg)
			}
			if outPath != "" {
				return fmt.Errorf("unexpected extra argument %q (usage: modora backup <output-path> [--encrypt])", arg)
			}
			outPath = arg
		}
	}
	if outPath == "" {
		return errors.New("usage: modora backup <output-path> [--encrypt]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		return fmt.Errorf("stat database %q: %w", cfg.DBPath, err)
	}
	if _, err := os.Stat(outPath); err == nil {
		return fmt.Errorf("backup destination %q already exists", outPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat backup destination %q: %w", outPath, err)
	}

	var box *secret.Box
	if encrypt {
		if cfg.KeyFile == "" {
			return errors.New("MODORA_KEY_FILE is required for --encrypt backups")
		}
		if ks := auth.ValidateKeyFile(cfg.KeyFile); !ks.Valid {
			return fmt.Errorf("invalid MODORA_KEY_FILE %q: %s", cfg.KeyFile, ks.Error)
		}
		box, err = secret.Load(cfg.KeyFile)
		if err != nil {
			return fmt.Errorf("load encryption key: %w", err)
		}
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	if !encrypt {
		if err := st.Backup(ctx, outPath); err != nil {
			return err
		}
		logger.Info("backup completed", "path", outPath, "encrypted", false)
		return nil
	}

	dir := filepath.Dir(outPath)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create backup directory %q: %w", dir, err)
		}
	}
	tmpPlainFile, err := os.CreateTemp("", ".modora-plain-*.db")
	if err != nil {
		return fmt.Errorf("create temp plaintext snapshot: %w", err)
	}
	tmpPlain := tmpPlainFile.Name()
	_ = os.Chmod(tmpPlain, 0o600)
	_ = tmpPlainFile.Close()
	_ = os.Remove(tmpPlain)
	defer func() { _ = os.Remove(tmpPlain) }()

	if err := st.Backup(ctx, tmpPlain); err != nil {
		return err
	}
	plainBytes, err := os.ReadFile(tmpPlain)
	if err != nil {
		return fmt.Errorf("read temp snapshot: %w", err)
	}
	cipherBytes, err := box.Encrypt(plainBytes)
	if err != nil {
		return fmt.Errorf("encrypt backup: %w", err)
	}
	tmpEncFile, err := os.CreateTemp(dir, ".modora-enc-*.bin")
	if err != nil {
		return fmt.Errorf("create temp encrypted backup: %w", err)
	}
	tmpEnc := tmpEncFile.Name()
	cleanupEnc := true
	defer func() {
		if cleanupEnc {
			_ = os.Remove(tmpEnc)
		}
	}()
	if _, err := tmpEncFile.Write(cipherBytes); err != nil {
		_ = tmpEncFile.Close()
		return fmt.Errorf("write encrypted backup: %w", err)
	}
	if err := tmpEncFile.Close(); err != nil {
		return fmt.Errorf("close encrypted backup: %w", err)
	}
	if err := os.Chmod(tmpEnc, 0o600); err != nil {
		return fmt.Errorf("chmod encrypted backup: %w", err)
	}
	if err := os.Rename(tmpEnc, outPath); err != nil {
		return fmt.Errorf("finalize encrypted backup: %w", err)
	}
	cleanupEnc = false
	logger.Info("backup completed", "path", outPath, "encrypted", true)
	return nil
}

func runRestore(args []string, logger *slog.Logger) error {
	var decrypt, force bool
	var srcPath string
	for _, arg := range args {
		switch arg {
		case "--decrypt":
			decrypt = true
		case "--force":
			force = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unknown flag %q (usage: modora restore <backup-path> [--decrypt] [--force])", arg)
			}
			if srcPath != "" {
				return fmt.Errorf("unexpected extra argument %q (usage: modora restore <backup-path> [--decrypt] [--force])", arg)
			}
			srcPath = arg
		}
	}
	if srcPath == "" {
		return errors.New("usage: modora restore <backup-path> [--decrypt] [--force]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !force {
		if _, err := os.Stat(cfg.DBPath); err == nil {
			return fmt.Errorf("database %q already exists; pass --force to overwrite", cfg.DBPath)
		}
	}

	var box *secret.Box
	if cfg.KeyFile != "" {
		if ks := auth.ValidateKeyFile(cfg.KeyFile); !ks.Valid {
			return fmt.Errorf("invalid MODORA_KEY_FILE %q: %s", cfg.KeyFile, ks.Error)
		}
		box, err = secret.Load(cfg.KeyFile)
		if err != nil {
			return fmt.Errorf("load encryption key: %w", err)
		}
	}
	if decrypt && box == nil {
		return errors.New("MODORA_KEY_FILE is required for --decrypt restores")
	}

	dbDir := filepath.Dir(cfg.DBPath)
	if dbDir != "." && dbDir != "" {
		if err := os.MkdirAll(dbDir, 0o750); err != nil {
			return fmt.Errorf("create db directory %q: %w", dbDir, err)
		}
	}
	tmpFile, err := os.CreateTemp(dbDir, ".modora-restore-*.db")
	if err != nil {
		return fmt.Errorf("create temp restore file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}()

	if decrypt {
		cipherBytes, err := os.ReadFile(srcPath)
		if err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("read backup file: %w", err)
		}
		plainBytes, err := box.Decrypt(cipherBytes)
		if err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("decrypt backup: %w", err)
		}
		if _, err := tmpFile.Write(plainBytes); err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("write restored db: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return fmt.Errorf("close restored db: %w", err)
		}
	} else {
		in, err := os.Open(srcPath)
		if err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("open backup file: %w", err)
		}
		_, copyErr := io.Copy(tmpFile, in)
		_ = in.Close()
		closeErr := tmpFile.Close()
		if copyErr != nil {
			return fmt.Errorf("copy backup file: %w", copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close restored db: %w", closeErr)
		}
	}

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod restored db: %w", err)
	}
	report, err := store.InspectBackupOrDB(context.Background(), tmpPath, box)
	if err != nil {
		return fmt.Errorf("restore validation failed: %w", err)
	}
	if err := os.Rename(tmpPath, cfg.DBPath); err != nil {
		return fmt.Errorf("replace database file: %w", err)
	}
	_ = os.Remove(cfg.DBPath + "-wal")
	_ = os.Remove(cfg.DBPath + "-shm")
	cleanup = false
	logger.Info("restore completed", "db", cfg.DBPath, "schema_version", report.SchemaVersion, "instances", report.InstanceCount, "subscriptions", report.SubscriptionCount)
	return nil
}

func runVerify() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		return fmt.Errorf("stat database %q: %w", cfg.DBPath, err)
	}
	var box *secret.Box
	if cfg.KeyFile != "" {
		if ks := auth.ValidateKeyFile(cfg.KeyFile); !ks.Valid {
			return fmt.Errorf("invalid MODORA_KEY_FILE %q: %s", cfg.KeyFile, ks.Error)
		}
		box, err = secret.Load(cfg.KeyFile)
		if err != nil {
			return fmt.Errorf("load encryption key: %w", err)
		}
	}
	report, inspectErr := store.InspectBackupOrDB(context.Background(), cfg.DBPath, box)
	encoded, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(encoded))
	return inspectErr
}

func runMCP(logger *slog.Logger) error {
	rawToken := strings.TrimSpace(os.Getenv("MODORA_API_TOKEN"))
	if rawToken == "" {
		return errors.New("MODORA_API_TOKEN is required for modora mcp")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.KeyFile != "" {
		if ks := auth.ValidateKeyFile(cfg.KeyFile); !ks.Valid {
			return fmt.Errorf("invalid MODORA_KEY_FILE %q: %s", cfg.KeyFile, ks.Error)
		}
	}
	box, err := secret.Load(cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("load encryption key: %w", err)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Migrate(context.Background(), migrations.FS); err != nil {
		return err
	}
	if err := st.VerifyOrInitKeyCanary(context.Background(), box, cfg.KeyFile != ""); err != nil {
		return fmt.Errorf("verify encryption key against database: %w", err)
	}
	authSvc := auth.NewService(st.DB(), time.Now)
	tokenInfo, ok, err := authSvc.VerifyAPIToken(context.Background(), rawToken)
	if err != nil {
		return fmt.Errorf("verify API token: %w", err)
	}
	if !ok {
		return errors.New("MODORA_API_TOKEN is invalid, expired, or revoked")
	}
	releaseSvc := release.NewService(st.DB(), box, fetch.NewClient(), release.Options{
		PublicURL:      effectivePublicURL(cfg),
		RetainReleases: cfg.RetainReleases,
		CheckInterval:  cfg.CheckInterval,
		Clock:          time.Now,
	})
	mcpSrv := mcp.NewServer(releaseSvc, config.CurrentBuildInfo().Version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	actor := tokenInfo.Name
	if actor == "" {
		actor = "mcp"
	}
	logger.Info("modora mcp stdio server started", "actor", actor)
	validate := func(checkCtx context.Context) (string, []string, bool, error) {
		tok, valid, verifyErr := authSvc.VerifyAPIToken(checkCtx, rawToken)
		if verifyErr != nil {
			return "", nil, false, verifyErr
		}
		if !valid {
			return "", nil, false, nil
		}
		name := tok.Name
		if name == "" {
			name = "mcp"
		}
		return name, tok.Scopes, true, nil
	}
	return mcpSrv.ServeStdioWithValidator(ctx, os.Stdin, os.Stdout, validate)
}

func effectivePublicURL(cfg config.Config) string {
	if cfg.PublicURL != "" {
		return cfg.PublicURL
	}
	host := cfg.Listen
	if strings.HasPrefix(host, ":") {
		host = "127.0.0.1" + host
	} else if strings.HasPrefix(host, "0.0.0.0:") {
		host = "127.0.0.1:" + strings.TrimPrefix(host, "0.0.0.0:")
	}
	return "http://" + host
}

func runServe(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if cfg.KeyFile != "" {
		ks := auth.ValidateKeyFile(cfg.KeyFile)
		if !ks.Valid {
			return fmt.Errorf("invalid MODORA_KEY_FILE %q: %s", cfg.KeyFile, ks.Error)
		}
	}
	box, err := secret.Load(cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("load encryption key: %w", err)
	}
	if cfg.KeyFile == "" {
		logger.Warn("MODORA_KEY_FILE not configured; using an ephemeral development key (data will not survive restart)")
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	applied, err := st.Migrate(context.Background(), migrations.FS)
	if err != nil {
		return err
	}
	if applied > 0 {
		logger.Info("applied pending migrations on startup", "count", applied)
	}
	if err := st.VerifyOrInitKeyCanary(context.Background(), box, cfg.KeyFile != ""); err != nil {
		return fmt.Errorf("verify encryption key against database: %w", err)
	}

	authSvc := auth.NewService(st.DB(), time.Now)
	releaseSvc := release.NewService(st.DB(), box, fetch.NewClient(), release.Options{
		PublicURL:      effectivePublicURL(cfg),
		RetainReleases: cfg.RetainReleases,
		CheckInterval:  cfg.CheckInterval,
		Clock:          time.Now,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	unattendedRepo := unattended.NewRepository(st.DB())
	initCtx, cancelInit := context.WithTimeout(ctx, 5*time.Second)
	if _, err := unattendedRepo.EnsureMode(initCtx, cfg.UnattendedEnabled, time.Now().UTC()); err != nil {
		cancelInit()
		stop()
		return err
	}
	unattendedSvc := unattended.NewService(unattendedRepo, unattended.Options{Interval: cfg.CheckInterval})
	if err := unattendedSvc.RegisterRunner(releaseSvc.SourceRefreshRunner()); err != nil {
		cancelInit()
		stop()
		return err
	}
	if err := unattendedSvc.RegisterRunner(releaseSvc.AutoPublishRunner()); err != nil {
		cancelInit()
		stop()
		return err
	}
	staleRuns, err := unattendedSvc.Reconcile(initCtx)
	cancelInit()
	if err != nil {
		stop()
		return err
	}
	if staleRuns > 0 {
		logger.Warn("marked interrupted unattended runs as failed", "count", staleRuns)
	}

	scheduler := jobs.NewScheduler(cfg.CheckInterval, 5)
	scheduler.OnError = func(err error) {
		logger.Error("unattended scheduler tick failed", "error", err)
	}
	var schedulerWG sync.WaitGroup
	schedulerWG.Add(1)
	go func() {
		defer schedulerWG.Done()
		err := scheduler.Run(ctx, func(tickCtx context.Context) error {
			_, runErr := unattendedSvc.RunOnce(tickCtx, unattended.TriggerSchedule)
			if errors.Is(runErr, unattended.ErrDisabled) || errors.Is(runErr, unattended.ErrAlreadyRunning) {
				return nil
			}
			return runErr
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("unattended scheduler stopped", "error", err)
		}
	}()
	defer func() {
		stop()
		schedulerWG.Wait()
		releaseSvc.WaitNotifications(3 * time.Second)
	}()

	mcpSrv := mcp.NewServer(releaseSvc, config.CurrentBuildInfo().Version)
	assets, embedded := webui.Assets()
	router := httpapi.NewRouter(httpapi.Options{
		ConsoleAuth: cfg.ConsoleAuth,
		Build:       config.CurrentBuildInfo(),
		Store:       st,
		KeyFile:     cfg.KeyFile,
		Box:         box,
		Logger:      logger,
		WebAssets:   assets,
		Unattended:  unattendedSvc,
		Auth:        authSvc,
		Release:     releaseSvc,
		MCP:         mcpSrv,
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("modora server listening",
			"addr", cfg.Listen,
			"db", cfg.DBPath,
			"version", config.Version,
			"webui_embedded", embedded,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
