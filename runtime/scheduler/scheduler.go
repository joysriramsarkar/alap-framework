// Package scheduler implements the cooperative task scheduler for NilRT.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Errors returned by the scheduler and its tasks.
var (
	// ErrSchedulerStopped is returned when a task is submitted after the
	// scheduler has begun shutting down.
	ErrSchedulerStopped = errors.New("scheduler: stopped")
	// ErrQueueFull is returned by TrySpawn when the task queue has no room.
	ErrQueueFull = errors.New("scheduler: queue full")
	// ErrNilWork is returned when a nil work function is submitted.
	ErrNilWork = errors.New("scheduler: nil work function")
	// ErrTaskCancelled is returned (wrapped) for tasks that were cancelled
	// before or during execution.
	ErrTaskCancelled = errors.New("scheduler: task cancelled")
)

// PanicError is returned by a task whose work function panicked. The panic
// value and a stack trace captured at the point of recovery are retained.
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("scheduler: task panicked: %v", e.Value)
}

// Unwrap exposes the panic value when it is itself an error.
func (e *PanicError) Unwrap() error {
	if err, ok := e.Value.(error); ok {
		return err
	}
	return nil
}

// Stats is a snapshot of scheduler counters.
type Stats struct {
	// Accepted is the number of tasks that were successfully enqueued.
	Accepted uint64
	// Running is the current number of tasks being executed.
	Running int64
	// Completed is the number of tasks whose work returned nil.
	Completed uint64
	// Failed is the number of tasks whose work returned an error or panicked.
	Failed uint64
	// Dropped is the number of submissions rejected at admission (nil work,
	// cancelled caller context, stopped scheduler, or a full queue).
	Dropped uint64
	// Cancelled is the number of accepted tasks that never ran to a normal
	// completion because the scheduler or task context was cancelled.
	Cancelled uint64
}

// Task represents an asynchronous green thread managed by NilRT.
type Task struct {
	ID   uint64
	Name string
	Work func() error

	ctx       context.Context
	completed chan struct{}
	release   func()

	mu         sync.Mutex
	err        error
	finishOnce sync.Once
}

// Done returns a channel that is closed once the task has completed, whether
// it succeeded, failed, panicked, or was cancelled.
func (t *Task) Done() <-chan struct{} {
	return t.completed
}

// Err returns the task's result. It returns nil while the task is still
// running. Once Done is closed the value is stable.
func (t *Task) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// Context returns the task's execution context. It is cancelled when the task
// completes, when the scheduler stops, or when the context passed to
// SpawnContext is cancelled.
func (t *Task) Context() context.Context {
	return t.ctx
}

// Await blocks until the given task completes.
func (t *Task) Await() error {
	<-t.completed
	return t.Err()
}

// AwaitContext blocks until the task completes or ctx is done. If the task has
// already completed its result is returned even when ctx is also done.
func (t *Task) AwaitContext(ctx context.Context) error {
	select {
	case <-t.completed:
		return t.Err()
	default:
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-t.completed:
		return t.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AwaitTimeout blocks until the task completes or timeout expires.
func (t *Task) AwaitTimeout(d time.Duration) error {
	select {
	case <-t.completed:
		return t.Err()
	default:
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-t.completed:
		return t.Err()
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

// finish records the task result, releases its context, and closes Done
// exactly once.
func (t *Task) finish(err error) {
	t.finishOnce.Do(func() {
		t.mu.Lock()
		t.err = err
		t.mu.Unlock()
		if t.release != nil {
			t.release()
		}
		close(t.completed)
	})
}

// Scheduler multiplexes NilLang tasks across worker threads.
type Scheduler struct {
	mu        sync.Mutex
	closed    bool
	taskQueue chan *Task
	workerCnt int
	nextID    atomic.Uint64
	ctx       context.Context
	cancel    context.CancelFunc

	wg       sync.WaitGroup
	stopOnce sync.Once
	stopped  chan struct{}

	accepted  atomic.Uint64
	running   atomic.Int64
	completed atomic.Uint64
	failed    atomic.Uint64
	dropped   atomic.Uint64
	cancelled atomic.Uint64
}

// New creates a new task scheduler with worker pool.
func New(workers int) *Scheduler {
	if workers <= 0 {
		workers = 4
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Scheduler{
		taskQueue: make(chan *Task, 128),
		workerCnt: workers,
		ctx:       ctx,
		cancel:    cancel,
		stopped:   make(chan struct{}),
	}
	s.startWorkers()
	return s
}

func (s *Scheduler) startWorkers() {
	for i := 0; i < s.workerCnt; i++ {
		s.wg.Add(1)
		go s.worker()
	}
}

func (s *Scheduler) worker() {
	defer s.wg.Done()
	for t := range s.taskQueue {
		s.process(t)
	}
}

// process runs a single task. Tasks whose context was cancelled before they
// were dequeued are completed as cancelled without invoking their work.
func (s *Scheduler) process(t *Task) {
	if err := s.ctx.Err(); err != nil {
		s.cancelled.Add(1)
		t.finish(cancelledError(err))
		return
	}
	if err := t.ctx.Err(); err != nil {
		s.cancelled.Add(1)
		t.finish(cancelledError(err))
		return
	}

	s.running.Add(1)
	err := runWork(t)
	s.running.Add(-1)

	switch {
	case err == nil:
		s.completed.Add(1)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.cancelled.Add(1)
	default:
		s.failed.Add(1)
	}
	t.finish(err)
}

// runWork invokes the task's work function, converting panics into errors so a
// misbehaving task cannot take down a worker or leave Await blocked.
func runWork(t *Task) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return t.Work()
}

func cancelledError(cause error) error {
	if cause == nil {
		cause = context.Canceled
	}
	return fmt.Errorf("%w: %w", ErrTaskCancelled, cause)
}

func (s *Scheduler) newTask(parent context.Context, name string, work func() error) *Task {
	if parent == nil {
		parent = context.Background()
	}

	// Derive from the caller context when it can be cancelled so that
	// cancellation is observed synchronously (context.AfterFunc callbacks run
	// in a separate goroutine). Otherwise derive directly from the scheduler
	// context. The bridge in the other direction is best-effort; process
	// additionally checks s.ctx before running a task.
	base := s.ctx
	bridge := false
	if parent.Done() != nil {
		base = parent
		bridge = true
	}
	ctx, cancel := context.WithCancel(base)
	var stop func() bool
	if bridge {
		stop = context.AfterFunc(s.ctx, cancel)
	}

	t := &Task{
		ID:        s.nextID.Add(1),
		Name:      name,
		Work:      work,
		ctx:       ctx,
		completed: make(chan struct{}),
	}
	t.release = func() {
		if stop != nil {
			stop()
		}
		cancel()
	}
	return t
}

// enqueue inserts t into the work queue. The scheduler mutex is held for the
// whole send so that Shutdown can close the queue without racing a sender.
// When block is false a full queue returns ErrQueueFull immediately. When
// block is true enqueue waits for room, the scheduler stopping, or the
// caller's ctx being cancelled.
func (s *Scheduler) enqueue(t *Task, ctx context.Context, block bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return ErrSchedulerStopped
	}
	if err := s.ctx.Err(); err != nil {
		return ErrSchedulerStopped
	}

	if block {
		select {
		case s.taskQueue <- t:
			return nil
		case <-s.ctx.Done():
			return ErrSchedulerStopped
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	select {
	case s.taskQueue <- t:
		return nil
	default:
		return ErrQueueFull
	}
}

func (s *Scheduler) spawn(ctx context.Context, name string, work func() error, block bool) (*Task, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := s.newTask(ctx, name, work)

	if work == nil {
		s.dropped.Add(1)
		t.finish(ErrNilWork)
		return t, ErrNilWork
	}
	if err := ctx.Err(); err != nil {
		s.dropped.Add(1)
		t.finish(err)
		return t, err
	}
	if err := s.enqueue(t, ctx, block); err != nil {
		s.dropped.Add(1)
		t.finish(err)
		return t, err
	}

	s.accepted.Add(1)
	return t, nil
}

// Spawn schedules a new asynchronous task and blocks until the scheduler
// accepts it. If the scheduler has stopped (or is stopping) the returned task
// is already completed with ErrSchedulerStopped, so Await never blocks.
func (s *Scheduler) Spawn(name string, work func() error) *Task {
	t, _ := s.spawn(context.Background(), name, work, true)
	return t
}

// SpawnContext schedules a task linked to ctx and blocks until the scheduler
// accepts it or the scheduler stops. Cancelling ctx before the task starts
// causes it to complete with ErrTaskCancelled. If the task is not accepted,
// SpawnContext returns nil and a non-nil error (the ctx error or
// ErrSchedulerStopped).
func (s *Scheduler) SpawnContext(ctx context.Context, name string, work func() error) (*Task, error) {
	t, err := s.spawn(ctx, name, work, true)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// TrySpawn is a non-blocking variant of SpawnContext. It returns ErrQueueFull
// when the queue is full, ErrSchedulerStopped after shutdown, or ErrNilWork for
// a nil work function.
func (s *Scheduler) TrySpawn(name string, work func() error) (*Task, error) {
	t, err := s.spawn(context.Background(), name, work, false)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Stats returns a snapshot of the scheduler's counters.
func (s *Scheduler) Stats() Stats {
	return Stats{
		Accepted:  s.accepted.Load(),
		Running:   s.running.Load(),
		Completed: s.completed.Load(),
		Failed:    s.failed.Load(),
		Dropped:   s.dropped.Load(),
		Cancelled: s.cancelled.Load(),
	}
}

func (s *Scheduler) beginShutdown() {
	s.stopOnce.Do(func() {
		// Cancel first so blocked submitters (which may hold mu while waiting
		// for queue space) observe the cancellation and release the lock.
		s.cancel()

		s.mu.Lock()
		s.closed = true
		close(s.taskQueue)
		s.mu.Unlock()

		go func() {
			// Drain any tasks the workers have not picked up, completing them
			// as cancelled so their Done channels always close. Multiple
			// receivers on a closed channel are safe; each task is received
			// exactly once.
			for t := range s.taskQueue {
				s.cancelled.Add(1)
				t.finish(cancelledError(context.Canceled))
			}
			s.wg.Wait()
			close(s.stopped)
		}()
	})
}

// Stop initiates a best-effort, idempotent shutdown. It cancels the scheduler
// context, rejects further submissions, and starts draining queued tasks, but
// does not wait for running work to finish. Use Shutdown for a bounded wait.
func (s *Scheduler) Stop() {
	s.beginShutdown()
}

// Shutdown gracefully stops the scheduler and waits until all workers have
// exited or ctx is done. Queued tasks are completed as cancelled; running
// tasks observe the scheduler context being cancelled. Shutdown may be called
// more than once and returns nil once workers have fully stopped.
func (s *Scheduler) Shutdown(ctx context.Context) error {
	s.beginShutdown()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-s.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
