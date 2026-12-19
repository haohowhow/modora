package secret

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBoxRoundTripAndWrongKey(t *testing.T) {
	box, err := New([]byte("test key material"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plaintext := []byte("sensitive module content\n")
	ciphertext, err := box.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Contains(ciphertext, plaintext) {
		t.Fatal("ciphertext unexpectedly contains plaintext")
	}
	got, err := box.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("Decrypt = %q, want %q", got, plaintext)
	}

	other, _ := New([]byte("different key"))
	if _, err := other.Decrypt(ciphertext); err == nil {
		t.Fatal("wrong key unexpectedly decrypted ciphertext")
	}
}

func TestLoadKeyFileHexAndRaw(t *testing.T) {
	dir := t.TempDir()
	hexPath := filepath.Join(dir, "hex.key")
	if err := os.WriteFile(hexPath, []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(hexPath); err != nil {
		t.Fatalf("Load hex: %v", err)
	}
	rawPath := filepath.Join(dir, "raw.key")
	if err := os.WriteFile(rawPath, bytes.Repeat([]byte("k"), 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(rawPath); err != nil {
		t.Fatalf("Load raw: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("expected missing key file error")
	}
	if _, err := Load(""); err != nil {
		t.Fatalf("ephemeral Load: %v", err)
	}
}
