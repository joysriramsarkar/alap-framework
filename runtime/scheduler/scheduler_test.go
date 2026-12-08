package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSpawnAndAwaitRunsWork(t *testing.T) {
	s := New(2)
	defer s.Stop()

	ran := false
	task := s.Spawn("work", func() error {
		ran = true
		return nil
	})
	if task.ID == 0 {
		t.Fatalf("expected a non-zero task ID")
	}
	if err := task.Await(); err != nil {
		t.Fatalf("Await() error = %v, want nil", err)
	}
	if !ran {
		t.Fatalf("task work function was not executed")
	}
}

func TestSpawnPropagatesError(t *testing.T) {
	s := New(1)
	defer s.Stop()

	want := errors.New("boom")
	task := s.Spawn("fail", func() error { return want })
	if err := task.Await(); !errors.Is(err, want) {
		t.Fatalf("Await() error = %v, want %v", err, want)
	}
}

func TestAwaitTimeoutWhileWorkerBusy(t *testing.T) {
	s := New(1)
	defer s.Stop()

	release := make(chan struct{})
	blocker := s.Spawn("blocker", func() error {
		<-release
		return nil
	})
	queued := s.Spawn("queued", func() error { return nil })

	if err := queued.AwaitTimeout(50 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AwaitTimeout() = %v, want context.DeadlineExceeded", err)
	}

	close(release)
	if err := blocker.Await(); err != nil {
		t.Fatalf("blocker Await() error = %v", err)
	}
}

func TestNewDefaultsWorkerCount(t *testing.T) {
	// A non-positive worker count must still start a usable scheduler.
	s := New(0)
	defer s.Stop()
	if err := s.Spawn("noop", func() error { return nil }).Await(); err != nil {
		t.Fatalf("Await() error = %v", err)
	}
}

func TestSpawnRecoversPanic(t *testing.T) {
	s := New(1)
	defer s.Stop()

	task := s.Spawn("panics", func() error {
		panic("kaboom")
	})

	err := task.AwaitTimeout(2 * time.Second)
	var panicErr *PanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("Await() error = %v, want *PanicError", err)
	}
	if panicErr.Value != "kaboom" {
		t.Fatalf("PanicError.Value = %v, want %q", panicErr.Value, "kaboom")
	}
	if len(panicErr.Stack) == 0 {
		t.Fatalf("PanicError.Stack is empty")
	}
	if got := s.Stats().Failed; got != 1 {
		t.Fatalf("Stats().Failed = %d, want 1", got)
	}

	// The worker must survive the panic and keep processing tasks.
	if err := s.Spawn("after", func() error { return nil }).AwaitTimeout(2 * time.Second); err != nil {
		t.Fatalf("scheduler did not survive panic: %v", err)
	}
}

func TestShutdownCompletesQueuedTasks(t *testing.T) {
	s := New(1)

	release := make(chan struct{})
	started := make(chan struct{})
	blocker := s.Spawn("blocker", func() error {
		close(started)
		<-release
		return nil
	})
	<-started

	const queuedCount = 5
	queued := make([]*Task, 0, queuedCount)
	for i := 0; i < queuedCount; i++ {
		name := fmt.Sprintf("queued-%d", i)
		queued = append(queued, s.Spawn(name, func() error { return nil }))
	}

	s.Stop()

	// Queued tasks must be completed as cancelled even though the single
	// worker is still blocked in the running task.
	for _, task := range queued {
		err := task.AwaitTimeout(2 * time.Second)
		if err == nil {
			t.Fatalf("queued task %q completed without cancellation error", task.Name)
		}
		if !errors.Is(err, ErrTaskCancelled) && !errors.Is(err, context.Canceled) {
			t.Fatalf("queued task %q error = %v, want ErrTaskCancelled/context.Canceled", task.Name, err)
		}
	}

	close(release)
	if err := blocker.AwaitTimeout(2 * time.Second); err != nil {
		t.Fatalf("blocker Await() error = %v", err)
	}
}

func TestSpawnAfterShutdown(t *testing.T) {
	s := New(2)
	s.Stop()

	ran := false
	task := s.Spawn("late", func() error {
		ran = true
		return nil
	})
	select {
	case <-task.Done():
	default:
		t.Fatalf("Spawn after shutdown returned a task that never completed")
	}
	if ran {
		t.Fatalf("work ran after scheduler shutdown")
	}
	if err := task.Err(); !errors.Is(err, ErrSchedulerStopped) {
		t.Fatalf("task error = %v, want ErrSchedulerStopped", err)
	}
	if err := task.Await(); !errors.Is(err, ErrSchedulerStopped) {
		t.Fatalf("Await() error = %v, want ErrSchedulerStopped", err)
	}

	if got, err := s.SpawnContext(context.Background(), "late", func() error { return nil }); got != nil || !errors.Is(err, ErrSchedulerStopped) {
		t.Fatalf("SpawnContext() = (%v, %v), want (nil, ErrSchedulerStopped)", got, err)
	}
	if got, err := s.TrySpawn("late", func() error { return nil }); got != nil || !errors.Is(err, ErrSchedulerStopped) {
		t.Fatalf("TrySpawn() = (%v, %v), want (nil, ErrSchedulerStopped)", got, err)
	}

	// Shutdown must remain idempotent after Stop.
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() after Stop() = %v, want nil", err)
	}
	if got := s.Stats().Dropped; got != 3 {
		t.Fatalf("Stats().Dropped = %d, want 3", got)
	}
}

func TestConcurrentSpawnAndShutdown(t *testing.T) {
	s := New(4)

	const (
		producers   = 8
		perProducer = 100
	)

	var wg sync.WaitGroup
	tasks := make(chan *Task, producers*perProducer)
	for i := 0; i < producers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perProducer; j++ {
				tasks <- s.Spawn("concurrent", func() error { return nil })
			}
		}()
	}

	shutdownErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownErr <- s.Shutdown(ctx)
	}()

	wg.Wait()
	close(tasks)

	for task := range tasks {
		err := task.AwaitTimeout(5 * time.Second)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrSchedulerStopped) &&
			!errors.Is(err, ErrTaskCancelled) &&
			!errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected task error: %v", err)
		}
	}

	if err := <-shutdownErr; err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if got := s.Stats().Running; got != 0 {
		t.Fatalf("Stats().Running = %d after shutdown, want 0", got)
	}
}

func TestSpawnContextUnblocksOnFullQueue(t *testing.T) {
	s := New(1)

	release := make(chan struct{})
	started := make(chan struct{})
	blocker := s.Spawn("blocker", func() error {
		close(started)
		<-release
		return nil
	})
	<-started

	// Fill the queue. The single worker is busy in the blocker, so nothing
	// can drain these tasks while we probe admission.
	for i := 0; ; i++ {
		if i > 1024 {
			t.Fatalf("queue never reported full")
		}
		if _, err := s.TrySpawn("fill", func() error { return nil }); errors.Is(err, ErrQueueFull) {
			break
		} else if err != nil {
			t.Fatalf("TrySpawn() error = %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	task, err := s.SpawnContext(ctx, "blocked", func() error { return nil })
	if task != nil {
		t.Fatalf("SpawnContext() returned a task despite a cancelled caller context")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SpawnContext() error = %v, want context.DeadlineExceeded", err)
	}

	s.Stop()
	close(release)
	if err := blocker.AwaitTimeout(2 * time.Second); err != nil {
		t.Fatalf("blocker Await() error = %v", err)
	}
}

func TestAwaitContextCancellation(t *testing.T) {
	s := New(1)
	defer s.Stop()

	release := make(chan struct{})
	task := s.Spawn("blocked", func() error {
		<-release
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := task.AwaitContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AwaitContext() = %v, want context.DeadlineExceeded", err)
	}

	close(release)
	if err := task.AwaitTimeout(2 * time.Second); err != nil {
		t.Fatalf("Await() error = %v", err)
	}
}

func TestSpawnContextCancellationStopsQueuedTask(t *testing.T) {
	s := New(1)
	defer s.Stop()

	release := make(chan struct{})
	blocker := s.Spawn("blocker", func() error {
		<-release
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	ran := false
	queued, err := s.SpawnContext(ctx, "cancelled", func() error {
		ran = true
		return nil
	})
	if err != nil {
		t.Fatalf("SpawnContext() error = %v", err)
	}

	// Cancelling the caller context must prevent a still-queued task from
	// running once the worker becomes free.
	cancel()
	close(release)
	if err := blocker.AwaitTimeout(2 * time.Second); err != nil {
		t.Fatalf("blocker Await() error = %v", err)
	}

	err = queued.AwaitTimeout(2 * time.Second)
	if !errors.Is(err, ErrTaskCancelled) {
		t.Fatalf("queued task error = %v, want ErrTaskCancelled", err)
	}
	if ran {
		t.Fatalf("work ran even though its context was cancelled before dequeue")
	}
}

func TestStats(t *testing.T) {
	s := New(2)

	if err := s.Spawn("ok", func() error { return nil }).Await(); err != nil {
		t.Fatalf("ok task error = %v", err)
	}
	wantErr := errors.New("fail")
	if err := s.Spawn("fail", func() error { return wantErr }).Await(); !errors.Is(err, wantErr) {
		t.Fatalf("fail task error = %v, want %v", err, wantErr)
	}
	if err := s.Spawn("panic", func() error { panic("boom") }).Await(); err == nil {
		t.Fatalf("panic task returned nil error")
	}

	s.Stop()
	late := s.Spawn("late", func() error { return nil })
	if !errors.Is(late.Err(), ErrSchedulerStopped) {
		t.Fatalf("late task error = %v, want ErrSchedulerStopped", late.Err())
	}

	stats := s.Stats()
	if stats.Accepted != 3 {
		t.Fatalf("Stats().Accepted = %d, want 3", stats.Accepted)
	}
	if stats.Completed != 1 {
		t.Fatalf("Stats().Completed = %d, want 1", stats.Completed)
	}
	if stats.Failed != 2 {
		t.Fatalf("Stats().Failed = %d, want 2", stats.Failed)
	}
	if stats.Cancelled != 0 {
		t.Fatalf("Stats().Cancelled = %d, want 0", stats.Cancelled)
	}
	if stats.Dropped != 1 {
		t.Fatalf("Stats().Dropped = %d, want 1", stats.Dropped)
	}
	if stats.Running != 0 {
		t.Fatalf("Stats().Running = %d, want 0", stats.Running)
	}
}

func TestShutdownDeadline(t *testing.T) {
	s := New(1)

	release := make(chan struct{})
	started := make(chan struct{})
	defer close(release)
	s.Spawn("stuck", func() error {
		close(started)
		<-release
		return nil
	})
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown() = %v, want context.DeadlineExceeded", err)
	}
}
