package manager

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheLockAcquireRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.tar.gz.lock")

	lock, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second})
	if err != nil {
		t.Fatalf("AcquireCacheLock: %v", err)
	}
	if !lock.Held() {
		t.Fatal("new lock is not held")
	}
	if lock.Path() != path {
		t.Fatalf("Path() = %q, want %q", lock.Path(), path)
	}
	if strings.TrimSpace(lock.Owner()) == "" {
		t.Fatal("Owner() is empty")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("lock file missing: %v", statErr)
	}
	if err := lock.Refresh(); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if lock.Held() {
		t.Fatal("lock still reports held after Release")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("lock file still exists after Release: %v", statErr)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}
}

func TestCacheLockOwnerMismatchDoesNotRemoveFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.lock")
	lock, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second})
	if err != nil {
		t.Fatalf("AcquireCacheLock: %v", err)
	}

	// Simulate a stale takeover replacing our lock with somebody else's.
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove original lock: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"owner":"other-owner","pid":1}`), 0o600); err != nil {
		t.Fatalf("write foreign lock: %v", err)
	}

	err = lock.Release()
	if !errors.Is(err, ErrCacheLockLost) {
		t.Fatalf("Release error = %v, want ErrCacheLockLost", err)
	}
	if lock.Held() {
		t.Fatal("lock reports held after owner mismatch")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("foreign lock was removed: %v", err)
	}
	if !strings.Contains(string(data), "other-owner") {
		t.Fatalf("foreign lock contents changed: %q", data)
	}
}

func TestCacheLockContentionTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.lock")
	held, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second, Owner: "first"})
	if err != nil {
		t.Fatalf("AcquireCacheLock first: %v", err)
	}
	defer func() { _ = held.Release() }()

	start := time.Now()
	_, err = AcquireCacheLock(path, CacheLockOptions{
		Timeout:      120 * time.Millisecond,
		PollInterval: 10 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrCacheLocked) {
		t.Fatalf("AcquireCacheLock error = %v, want ErrCacheLocked", err)
	}
	if elapsed < 80*time.Millisecond {
		t.Fatalf("contention timeout returned too early: %v", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("contention timeout took too long: %v", elapsed)
	}

	if err := held.Release(); err != nil {
		t.Fatalf("Release first: %v", err)
	}
	second, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second})
	if err != nil {
		t.Fatalf("AcquireCacheLock after release: %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatalf("Release second: %v", err)
	}
}

func TestCacheLockContextCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.lock")
	held, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second, Owner: "first"})
	if err != nil {
		t.Fatalf("AcquireCacheLock first: %v", err)
	}
	defer func() { _ = held.Release() }()

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = AcquireCacheLockContext(ctx, path, CacheLockOptions{
		Timeout:      5 * time.Second,
		PollInterval: 10 * time.Millisecond,
	})
	if !errors.Is(err, ErrCacheLocked) {
		t.Fatalf("AcquireCacheLockContext error = %v, want ErrCacheLocked", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AcquireCacheLockContext error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("context cancellation took too long: %v", elapsed)
	}
}

func TestCacheLockStaleTakeover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.lock")
	first, err := AcquireCacheLock(path, CacheLockOptions{
		Timeout:    time.Second,
		StaleAfter: time.Minute,
		Owner:      "stale-owner",
	})
	if err != nil {
		t.Fatalf("AcquireCacheLock first: %v", err)
	}

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("age lock file: %v", err)
	}

	second, err := AcquireCacheLock(path, CacheLockOptions{
		Timeout:      2 * time.Second,
		PollInterval: 10 * time.Millisecond,
		StaleAfter:   50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("AcquireCacheLock stale takeover: %v", err)
	}
	if second.Owner() == first.Owner() {
		t.Fatal("takeover reused the stale owner token")
	}
	if !second.Held() {
		t.Fatal("second lock is not held after takeover")
	}

	if err := first.Refresh(); !errors.Is(err, ErrCacheLockLost) {
		t.Fatalf("Refresh on stale lock = %v, want ErrCacheLockLost", err)
	}
	// Release must not remove the new owner's lock; after Refresh marked the
	// handle lost, Release is idempotent and leaves the file alone.
	if err := first.Release(); err != nil {
		t.Fatalf("Release stale handle: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("new owner's lock was removed: %v", err)
	}
	if !second.Held() {
		t.Fatal("second lock lost held state")
	}
	if err := second.Release(); err != nil {
		t.Fatalf("Release second: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("lock file remains after final release: %v", err)
	}
}

func TestCacheLockRefreshDetectsReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.lock")
	lock, err := AcquireCacheLock(path, CacheLockOptions{Timeout: time.Second, Owner: "mine"})
	if err != nil {
		t.Fatalf("AcquireCacheLock: %v", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"owner":"theirs"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lock.Refresh(); !errors.Is(err, ErrCacheLockLost) {
		t.Fatalf("Refresh = %v, want ErrCacheLockLost", err)
	}
	if lock.Held() {
		t.Fatal("lock still held after lost refresh")
	}
}

// blockingRegistry counts downloads and holds the first download until the
// test releases it. used by the Store concurrency test.
type blockingRegistry struct {
	payload []byte
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func newBlockingRegistry(payload []byte) *blockingRegistry {
	return &blockingRegistry{
		payload: payload,
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
}

func (r *blockingRegistry) Download(ctx context.Context, _ Artifact, dst io.Writer) (Integrity, error) {
	r.calls.Add(1)
	select {
	case r.started <- struct{}{}:
	default:
	}
	select {
	case <-r.release:
	case <-ctx.Done():
		return Integrity{}, ctx.Err()
	}
	if _, err := dst.Write(r.payload); err != nil {
		return Integrity{}, err
	}
	return SHA256Integrity(r.payload), nil
}

func TestArtifactCacheStoreConcurrentSingleDownload(t *testing.T) {
	payload := []byte("single download across concurrent caches")
	reg := newBlockingRegistry(payload)
	root := t.TempDir()
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.2.3",
		URL:       "https://example.invalid/demo-1.2.3.tar.gz",
		Integrity: SHA256Integrity(payload).String(),
	}

	const goroutines = 8
	results := make([]CacheResult, goroutines)
	errs := make([]error, goroutines)

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		i := i
		go func() {
			defer wg.Done()
			cache := NewArtifactCache(root)
			results[i], errs[i] = cache.Store(context.Background(), reg, artifact)
		}()
	}

	select {
	case <-reg.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no download started")
	}
	close(reg.release)
	wg.Wait()

	for i := 0; i < goroutines; i++ {
		if errs[i] != nil {
			t.Fatalf("Store[%d]: %v", i, errs[i])
		}
		data, err := os.ReadFile(results[i].Path)
		if err != nil {
			t.Fatalf("Store[%d] path: %v", i, err)
		}
		if string(data) != string(payload) {
			t.Fatalf("Store[%d] contents = %q, want %q", i, data, payload)
		}
		if i > 0 && results[i].Path != results[0].Path {
			t.Fatalf("Store[%d] path = %q, want %q", i, results[i].Path, results[0].Path)
		}
	}
	if got := reg.calls.Load(); got != 1 {
		t.Fatalf("downloads = %d, want exactly 1", got)
	}
	if files := cacheLockFiles(t, root); len(files) != 0 {
		t.Fatalf("cache lock files left behind: %v", files)
	}
}

func TestArtifactCacheStoreRemovesLockFileOnSuccessAndFailure(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		payload := []byte("lock cleanup success")
		root := t.TempDir()
		cache := NewArtifactCache(root)
		artifact := Artifact{
			Name:      "demo",
			Version:   "1.0.0",
			URL:       "https://example.invalid/demo.tar.gz",
			Integrity: SHA256Integrity(payload).String(),
		}
		if _, err := cache.Store(context.Background(), &fakeRegistry{data: payload}, artifact); err != nil {
			t.Fatalf("Store: %v", err)
		}
		if files := cacheLockFiles(t, root); len(files) != 0 {
			t.Fatalf("lock files left after success: %v", files)
		}
	})

	t.Run("failure", func(t *testing.T) {
		root := t.TempDir()
		cache := NewArtifactCache(root)
		artifact := Artifact{
			Name:      "demo",
			Version:   "1.0.0",
			URL:       "https://example.invalid/demo.tar.gz",
			Integrity: SHA256Integrity([]byte("anything")).String(),
		}
		if _, err := cache.Store(context.Background(), &fakeRegistry{err: errFakeRegistry}, artifact); !errors.Is(err, errFakeRegistry) {
			t.Fatalf("Store error = %v, want errFakeRegistry", err)
		}
		if files := cacheLockFiles(t, root); len(files) != 0 {
			t.Fatalf("lock files left after failure: %v", files)
		}
	})
}

func TestArtifactCacheStoreHonorsCancelledContextWhileLocked(t *testing.T) {
	root := t.TempDir()
	cache := NewArtifactCache(root)
	final, err := cache.ArtifactPath("demo", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		t.Fatal(err)
	}

	held, err := AcquireCacheLock(final+".lock", CacheLockOptions{Timeout: time.Second, Owner: "held"})
	if err != nil {
		t.Fatalf("AcquireCacheLock: %v", err)
	}
	defer func() { _ = held.Release() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.0.0",
		URL:       "https://example.invalid/demo.tar.gz",
		Integrity: SHA256Integrity([]byte("payload")).String(),
	}
	_, err = cache.Store(ctx, &fakeRegistry{data: []byte("payload")}, artifact)
	if !errors.Is(err, ErrCacheLocked) {
		t.Fatalf("Store error = %v, want ErrCacheLocked", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Store error = %v, want context.Canceled", err)
	}
	if files := tempCacheFiles(t, root); len(files) != 0 {
		t.Fatalf("temporary files left behind: %v", files)
	}
}

func cacheLockFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if strings.Contains(entry.Name(), ".lock") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk cache: %v", err)
	}
	return files
}
