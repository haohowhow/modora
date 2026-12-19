package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modora.local/server/internal/secret"
	"modora.local/server/migrations"
)

func TestBackupIntegrityAndInspect(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "live.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	box, err := secret.New([]byte("master-key-material-32-bytes-ok!"))
	if err != nil {
		t.Fatalf("secret.New: %v", err)
	}
	if err := st.VerifyOrInitKeyCanary(ctx, box, true); err != nil {
		t.Fatalf("VerifyOrInitKeyCanary: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO subscriptions (id, slug, name) VALUES ('sub_1', 'daily', 'Daily')`); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}

	backupPath := filepath.Join(dir, "backups", "snap.db")
	if err := st.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	// Refuses to overwrite existing destination.
	if err := st.Backup(ctx, backupPath); err == nil {
		t.Fatal("expected Backup to refuse overwriting existing file")
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %o, want 0600", info.Mode().Perm())
	}

	report, err := InspectBackupOrDB(ctx, backupPath, box)
	if err != nil {
		t.Fatalf("InspectBackupOrDB: %v", err)
	}
	if !report.IntegrityOK || !report.KeyChecked || !report.KeyValid || report.SubscriptionCount != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}

	wrongBox, _ := secret.New([]byte("wrong-key-material-32-bytes-nope"))
	if _, err := InspectBackupOrDB(ctx, backupPath, wrongBox); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("wrong key inspect err = %v, want ErrKeyMismatch", err)
	}
}

func TestVerifyKeyCanaryPreCanaryFallback(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	goodBox, _ := secret.New([]byte("good-legacy-key-material-32bytes"))
	badBox, _ := secret.New([]byte("bad-legacy-key-material-32-bytes"))
	enc, err := goodBox.Encrypt([]byte("#!name=Legacy\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO sources (id, kind, label) VALUES ('src_1', 'text', 'local')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO source_versions (id, source_id, sha256, encrypted_raw) VALUES ('ver_1', 'src_1', 'abc', ?)`, enc); err != nil {
		t.Fatal(err)
	}

	if err := st.VerifyKeyCanary(ctx, badBox); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("bad key legacy verify err = %v, want ErrKeyMismatch", err)
	}
	if err := st.VerifyOrInitKeyCanary(ctx, goodBox, true); err != nil {
		t.Fatalf("good key VerifyOrInitKeyCanary: %v", err)
	}
	if err := st.VerifyKeyCanary(ctx, badBox); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("bad key canary verify err = %v, want ErrKeyMismatch", err)
	}
}

func TestEncryptedBackupAndRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.db")
	st, err := Open(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Migrate(ctx, migrations.FS); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New([]byte("roundtrip-key-material-32-bytes!"))
	wrongBox, _ := secret.New([]byte("different-key-material-32-bytes!"))
	if err := st.VerifyOrInitKeyCanary(ctx, box, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO subscriptions (id, slug, name) VALUES ('sub_rt', 'rt', 'Roundtrip')`); err != nil {
		t.Fatal(err)
	}
	plainSnap := filepath.Join(dir, "snap.db")
	if err := st.Backup(ctx, plainSnap); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	rawSnap, err := os.ReadFile(plainSnap)
	if err != nil {
		t.Fatal(err)
	}
	encBytes, err := box.Encrypt(rawSnap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrongBox.Decrypt(encBytes); err == nil {
		t.Fatal("expected wrong key decryption failure")
	}
	restoredBytes, err := box.Decrypt(encBytes)
	if err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(restoredPath, restoredBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := InspectBackupOrDB(ctx, restoredPath, box)
	if err != nil || !report.IntegrityOK || !report.KeyValid || report.SubscriptionCount != 1 {
		t.Fatalf("restored report = %+v err=%v", report, err)
	}
}
