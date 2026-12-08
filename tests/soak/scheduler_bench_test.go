package soak

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/runtime/scheduler"
)

// blockSchedulerWorker occupies the scheduler's only worker until the returned
// release function is called. It returns only after the work function has begun
// executing, so callers can fill the queue deterministically.
func blockSchedulerWorker(tb testing.TB, s *scheduler.Scheduler) (release func()) {
	tb.Helper()
	started := make(chan struct{})
	gate := make(chan struct{})
	blocker := s.Spawn("block-worker", func() error {
		close(started)
		<-gate
		return nil
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		tb.Fatal("scheduler worker never started")
	}
	return func() {
		close(gate)
		_ = blocker.Await()
	}
}

// fillSchedulerQueue inserts no-op tasks with TrySpawn until the scheduler
// reports a full queue. It returns the accepted tasks, avoiding a hard-coded
// queue capacity that could drift from scheduler.go.
func fillSchedulerQueue(tb testing.TB, s *scheduler.Scheduler) []*scheduler.Task {
	tb.Helper()
	tasks := make([]*scheduler.Task, 0, 256)
	for i := 0; i < 1_000_000; i++ {
		task, err := s.TrySpawn("queued", func() error { return nil })
		if err != nil {
			if errors.Is(err, scheduler.ErrQueueFull) {
				return tasks
			}
			tb.Fatalf("fill TrySpawn error = %v", err)
		}
		tasks = append(tasks, task)
	}
	tb.Fatal("scheduler queue never reported full")
	return nil
}

func shutdownScheduler(tb testing.TB, s *scheduler.Scheduler) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		tb.Fatalf("Shutdown error = %v", err)
	}
}

func TestSoakSchedulerTrySpawnQueueFull(t *testing.T) {
	s := scheduler.New(1)
	release := blockSchedulerWorker(t, s)
	tasks := fillSchedulerQueue(t, s)

	if _, err := s.TrySpawn("overflow", func() error { return nil }); !errors.Is(err, scheduler.ErrQueueFull) {
		t.Fatalf("TrySpawn error = %v, want ErrQueueFull", err)
	}

	release()
	shutdownScheduler(t, s)

	for i, task := range tasks {
		select {
		case <-task.Done():
		case <-time.After(2 * time.Second):
			t.Fatalf("queued task %d did not complete after shutdown", i)
		}
	}
	if _, err := s.TrySpawn("after-shutdown", func() error { return nil }); !errors.Is(err, scheduler.ErrSchedulerStopped) {
		t.Fatalf("TrySpawn after shutdown error = %v, want ErrSchedulerStopped", err)
	}
}

func TestSoakSchedulerShutdownWithQueuedTasks(t *testing.T) {
	s := scheduler.New(1)
	release := blockSchedulerWorker(t, s)
	tasks := fillSchedulerQueue(t, s)
	if len(tasks) == 0 {
		t.Fatal("expected at least one queued task")
	}

	// Release the worker and shut down concurrently: queued tasks may be
	// drained as cancelled or executed normally, but every Done must close and
	// Shutdown must return.
	go release()
	shutdownScheduler(t, s)

	for i, task := range tasks {
		select {
		case <-task.Done():
		case <-time.After(2 * time.Second):
			t.Fatalf("queued task %d left incomplete after shutdown", i)
		}
	}

	stats := s.Stats()
	if stats.Accepted < uint64(len(tasks)) {
		t.Fatalf("accepted = %d, want at least %d", stats.Accepted, len(tasks))
	}
}

func BenchmarkSchedulerSpawnAwait(b *testing.B) {
	s := scheduler.New(4)
	b.Cleanup(func() { shutdownScheduler(b, s) })

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		task := s.Spawn("bench", func() error { return nil })
		if err := task.Await(); err != nil {
			b.Fatalf("Await error = %v", err)
		}
	}
	b.StopTimer()
}

// BenchmarkSchedulerTrySpawnQueueFull measures admission rejection while the
// queue stays pinned full by a blocked worker.
func BenchmarkSchedulerTrySpawnQueueFull(b *testing.B) {
	s := scheduler.New(1)
	release := blockSchedulerWorker(b, s)
	if len(fillSchedulerQueue(b, s)) == 0 {
		b.Fatal("expected queued tasks before benchmarking the full path")
	}
	b.Cleanup(func() {
		release()
		shutdownScheduler(b, s)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.TrySpawn("overflow", func() error { return nil }); !errors.Is(err, scheduler.ErrQueueFull) {
			b.Fatalf("TrySpawn error = %v, want ErrQueueFull", err)
		}
	}
	b.StopTimer()
}

// BenchmarkSchedulerShutdownWithQueuedTasks measures a full scheduler cycle:
// start a worker, pin it, queue tasks, then shut down while work remains.
func BenchmarkSchedulerShutdownWithQueuedTasks(b *testing.B) {
	const queued = 64

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := scheduler.New(1)
		started := make(chan struct{})
		gate := make(chan struct{})
		s.Spawn("block-worker", func() error {
			close(started)
			<-gate
			return nil
		})
		<-started
		for j := 0; j < queued; j++ {
			s.Spawn("queued", func() error { return nil })
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		shutdownDone := make(chan error, 1)
		go func() { shutdownDone <- s.Shutdown(ctx) }()
		close(gate)
		if err := <-shutdownDone; err != nil {
			cancel()
			b.Fatalf("Shutdown error = %v", err)
		}
		cancel()
	}
	b.StopTimer()
}
