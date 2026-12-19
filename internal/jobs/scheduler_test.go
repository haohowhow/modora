package jobs

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerRunsTicksAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ticks := make(chan struct{}, 16)
	s := NewScheduler(5*time.Millisecond, 2)
	s.InitialDelay = time.Millisecond
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx, func(context.Context) error {
			ticks <- struct{}{}
			return nil
		})
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-ticks:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for tick %d", i+1)
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop after cancel")
	}
}

func TestSchedulerReportsErrorsAndContinues(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 16)
	ticks := make(chan struct{}, 16)
	s := NewScheduler(5*time.Millisecond, 1)
	s.InitialDelay = time.Millisecond
	s.OnError = func(err error) { errCh <- err }
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx, func(context.Context) error {
			ticks <- struct{}{}
			return errors.New("tick failed")
		})
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-ticks:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for tick %d", i+1)
		}
		select {
		case err := <-errCh:
			if err == nil || err.Error() != "tick failed" {
				t.Fatalf("OnError got %v", err)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for error %d", i+1)
		}
	}
	cancel()
	<-done
}

func TestSchedulerRunConcurrentBoundsAndCollectsErrors(t *testing.T) {
	ctx := context.Background()
	s := NewScheduler(time.Hour, 2)

	var active atomic.Int32
	var maxActive atomic.Int32
	tasks := make([]func(context.Context) error, 6)
	for i := range tasks {
		index := i
		tasks[index] = func(context.Context) error {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			active.Add(-1)
			switch index {
			case 1:
				return errors.New("task 1 failed")
			case 2:
				panic("task 2 panicked")
			default:
				return nil
			}
		}
	}
	results := s.RunConcurrent(ctx, tasks)
	if len(results) != len(tasks) {
		t.Fatalf("results len = %d, want %d", len(results), len(tasks))
	}
	if maxActive.Load() > 2 {
		t.Fatalf("max active = %d, want <= 2", maxActive.Load())
	}
	if results[1] == nil || results[1].Error() != "task 1 failed" {
		t.Fatalf("result[1] = %v", results[1])
	}
	if results[2] == nil || results[2].Error() == "" {
		t.Fatalf("result[2] = %v, want panic error", results[2])
	}
	if results[0] != nil || results[5] != nil {
		t.Fatalf("unexpected errors: %v %v", results[0], results[5])
	}
}
