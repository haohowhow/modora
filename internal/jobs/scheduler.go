// Package jobs manages periodic upstream checks, exponential backoff, and
// bounded concurrency for background tasks.
package jobs

import (
	"context"
	"time"
)

// Scheduler coordinates background source refresh jobs.
type Scheduler struct {
	Interval    time.Duration
	Concurrency int
}

// NewScheduler creates a background job scheduler with bounded concurrency.
func NewScheduler(interval time.Duration, concurrency int) *Scheduler {
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	if concurrency <= 0 {
		concurrency = 5
	}
	return &Scheduler{
		Interval:    interval,
		Concurrency: concurrency,
	}
}

// Run blocks until ctx is canceled. Actual source check jobs are wired in M5.
func (s *Scheduler) Run(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}
