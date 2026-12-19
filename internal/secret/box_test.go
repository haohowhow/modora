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

func TestSignAndVerifyToken(t *testing.T) {
	box, err := New([]byte("hmac-test-key-material-32-bytes!"))
	if err != nil {
		t.Fatal(err)
	}
	tok1 := box.SignToken("script-asset", "deadbeef")
	tok2 := box.SignToken("script-asset", "deadbeef")
	if len(tok1) != 32 || tok1 != tok2 {
		t.Fatalf("SignToken not deterministic 32 hex chars: %q vs %q", tok1, tok2)
	}
	if !box.VerifyToken("script-asset", "deadbeef", tok1) {
		t.Fatal("VerifyToken rejected valid token")
	}
	if box.VerifyToken("other-purpose", "deadbeef", tok1) {
		t.Fatal("VerifyToken accepted wrong purpose")
	}
	if box.VerifyToken("script-asset", "cafebabe", tok1) {
		t.Fatal("VerifyToken accepted wrong subject")
	}
	if box.VerifyToken("script-asset", "deadbeef", tok1[:31]+"0") && tok1[31] != '0' {
		t.Fatal("VerifyToken accepted tampered token")
	}
	other, _ := New([]byte("different-hmac-key-material-32!!"))
	if other.VerifyToken("script-asset", "deadbeef", tok1) {
		t.Fatal("VerifyToken accepted token signed by different key")
	}
}
