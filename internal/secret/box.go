// Package secret provides authenticated encryption for sensitive data at rest.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Box encrypts and decrypts values with AES-256-GCM.
type Box struct {
	aead cipher.AEAD
}

// New derives an AES-256 key from arbitrary key material.
func New(material []byte) (*Box, error) {
	if len(material) == 0 {
		return nil, errors.New("key material must not be empty")
	}
	sum := sha256.Sum256(material)
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, fmt.Errorf("new cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new gcm: %w", err)
	}
	return &Box{aead: aead}, nil
}

// NewEphemeral creates a process-local key for development when no key file is configured.
func NewEphemeral() (*Box, error) {
	var key [32]byte
	if _, err := io.ReadFull(rand.Reader, key[:]); err != nil {
		return nil, fmt.Errorf("generate ephemeral key: %w", err)
	}
	return New(key[:])
}

// Load reads the configured master key file. Hex-encoded 32+ byte keys and raw
// 32+ byte keys are accepted, matching auth.ValidateKeyFile.
func Load(path string) (*Box, error) {
	if strings.TrimSpace(path) == "" {
		return NewEphemeral()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) >= 32 {
		return New(decoded)
	}
	if len(raw) < 32 {
		return nil, errors.New("master key must contain at least 32 bytes (or 64 hex chars)")
	}
	return New(raw)
}

// KeyVersion returns the active encryption key version identifier.
func (b *Box) KeyVersion() int { return 1 }

// Encrypt returns nonce||ciphertext for plaintext.
func (b *Box) Encrypt(plaintext []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, errors.New("encryption box is not initialized")
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt opens nonce||ciphertext.
func (b *Box) Decrypt(ciphertext []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, errors.New("encryption box is not initialized")
	}
	nonceSize := b.aead.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}
	nonce, data := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := b.aead.Open(nil, nonce, data, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	return plaintext, nil
}
