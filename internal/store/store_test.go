package store

import (
	"context"
	"path/filepath"
	"testing"

	"modora.local/server/migrations"
)

func TestOpenAndIdempotentMigrate(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "modora.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = st.Close() }()

	var fkEnabled int
	if err := st.DB().QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fkEnabled); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fkEnabled)
	}

	applied, err := st.Migrate(ctx, migrations.FS)
	if err != nil {
		t.Fatalf("first Migrate() error: %v", err)
	}
	if applied == 0 {
		t.Fatalf("first Migrate() applied = 0, want >= 1")
	}

	appliedAgain, err := st.Migrate(ctx, migrations.FS)
	if err != nil {
		t.Fatalf("second Migrate() error: %v", err)
	}
	if appliedAgain != 0 {
		t.Fatalf("second Migrate() applied = %d, want 0 (idempotent)", appliedAgain)
	}

	ver, err := st.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion() error: %v", err)
	}
	if ver == "" {
		t.Fatalf("SchemaVersion() returned empty string")
	}
}
