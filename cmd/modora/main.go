package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/fetch"
	"modora.local/server/internal/httpapi"
	"modora.local/server/internal/jobs"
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
	case "serve":
		if err := runServe(logger); err != nil {
			logger.Error("server exited with error", "error", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "usage: modora [serve|migrate|admin init|version]\n")
		os.Exit(2)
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
		fmt.Fprint(os.Stderr, "Admin password (min 8 chars): ")
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	}
	if err := authSvc.InitAdmin(context.Background(), "admin", password); err != nil {
		return err
	}
	fmt.Println("administrator initialized")
	return nil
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
	}()

	assets, embedded := webui.Assets()
	router := httpapi.NewRouter(httpapi.Options{
		Build:      config.CurrentBuildInfo(),
		Store:      st,
		KeyFile:    cfg.KeyFile,
		WebAssets:  assets,
		Unattended: unattendedSvc,
		Auth:       authSvc,
		Release:    releaseSvc,
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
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
