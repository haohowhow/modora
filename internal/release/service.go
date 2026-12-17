// Package release coordinates deterministic previews, diffs, atomic publishing,
// and rollback for Modora subscriptions.
package release

import (
	"context"
	"errors"
)

// ErrNotImplemented is returned until M3 implements preview/publish/rollback flows.
var ErrNotImplemented = errors.New("release service not yet implemented (scheduled for M3)")

// Service orchestrates subscription compilation, preview persistence, and atomic activation.
type Service struct{}

// NewService creates a placeholder release service for M0 wiring.
func NewService() *Service {
	return &Service{}
}

// CreatePreview is a placeholder for M3 preview generation.
func (s *Service) CreatePreview(_ context.Context, _ string) error {
	return ErrNotImplemented
}
