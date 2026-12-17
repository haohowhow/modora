package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/httpapi"
	"modora.local/server/internal/store"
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
	return fmt.Errorf("admin init is scheduled for M3 (authentication & credential setup)")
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

	assets, embedded := webui.Assets()
	router := httpapi.NewRouter(httpapi.Options{
		Build:     config.CurrentBuildInfo(),
		Store:     st,
		KeyFile:   cfg.KeyFile,
		WebAssets: assets,
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
