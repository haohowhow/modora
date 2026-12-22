// Package jobs manages periodic upstream checks, exponential backoff, and
// bounded concurrency for background tasks.
package jobs

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// TickFunc is a single scheduled task invocation.
type TickFunc func(ctx context.Context) error

// Scheduler coordinates background source refresh jobs.
type Scheduler struct {
	Interval     time.Duration
	Concurrency  int
	InitialDelay time.Duration
	// OnError receives errors returned by the tick callback; Run keeps scheduling.
	OnError func(error)
}

// NewScheduler creates a background job scheduler with bounded concurrency.
// The first tick runs after one interval so startup does not trigger a burst.
func NewScheduler(interval time.Duration, concurrency int) *Scheduler {
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	if concurrency <= 0 {
		concurrency = 5
	}
	return &Scheduler{
		Interval:     interval,
		Concurrency:  concurrency,
		InitialDelay: interval,
	}
}

// Run blocks until ctx is canceled, invoking tick on each scheduled interval.
// Ticks never overlap; the next tick is scheduled after the previous one returns.
func (s *Scheduler) Run(ctx context.Context, tick TickFunc) error {
	interval := s.Interval
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	delay := s.InitialDelay
	if delay < 0 {
		delay = 0
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if tick != nil {
				if err := runTickSafe(ctx, tick); err != nil && s.OnError != nil {
					s.OnError(err)
				}
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			timer.Reset(interval)
		}
	}
}

func runTickSafe(ctx context.Context, tick TickFunc) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("scheduler tick panicked: %v", rec)
		}
	}()
	return tick(ctx)
}

// RunConcurrent runs tasks with at most Scheduler.Concurrency active at once.
// Results are returned in input order. A nil task is treated as a no-op.
func (s *Scheduler) RunConcurrent(ctx context.Context, tasks []func(context.Context) error) []error {
	concurrency := s.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	results := make([]error, len(tasks))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i, task := range tasks {
		if task == nil {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			results[i] = ctx.Err()
			continue
		}
		wg.Add(1)
		go func(index int, fn func(context.Context) error) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if rec := recover(); rec != nil {
					results[index] = fmt.Errorf("task panicked: %v", rec)
				}
			}()
			results[index] = fn(ctx)
		}(i, task)
	}
	wg.Wait()
	return results
}
