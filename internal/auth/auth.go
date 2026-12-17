// Package auth manages administrator sessions, CSRF protection, subscription
// download tokens, scoped API permissions, and master key loading.
package auth

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// Scope defines fine-grained authorization capabilities for human and Agent workflows.
type Scope string

const (
	ScopeRead       Scope = "read"
	ScopeWriteDraft Scope = "write_draft"
	ScopePublish    Scope = "publish"
	ScopeRollback   Scope = "rollback"
)

// KeyStatus summarizes whether the master encryption key is configured and valid.
type KeyStatus struct {
	Configured bool   `json:"configured"`
	Valid      bool   `json:"valid"`
	Error      string `json:"error,omitempty"`
}

// ValidateKeyFile checks that a configured master key file exists and holds at
// least 32 bytes of entropy (raw or hex-encoded). When path is empty, it reports
// Configured=false so local M0 development can still start while clearly flagging status.
func ValidateKeyFile(path string) KeyStatus {
	if strings.TrimSpace(path) == "" {
		return KeyStatus{Configured: false, Valid: true}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return KeyStatus{Configured: true, Valid: false, Error: fmt.Sprintf("read key file: %v", err)}
	}
	trimmed := strings.TrimSpace(string(raw))
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) >= 32 {
		return KeyStatus{Configured: true, Valid: true}
	}
	if len(raw) >= 32 {
		return KeyStatus{Configured: true, Valid: true}
	}
	return KeyStatus{
		Configured: true,
		Valid:      false,
		Error:      "master key must contain at least 32 bytes (or 64 hex chars)",
	}
}
