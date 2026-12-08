package soak

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/middleware"
)

// TestSoakRateLimiterExactlyNAllowed drives 10k simultaneous admissions
// through one limiter key and asserts that the limit is enforced exactly, with
// no over-admission and no lost capacity. It mirrors the contention pattern in
// web/middleware/rate_limit_extended_test.go with a different name and size.
func TestSoakRateLimiterExactlyNAllowed(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 10k-goroutine admission test under -short")
	}

	const limit = 100
	const attempts = 10_000

	limiter := middleware.NewRateLimiter(limit, time.Minute)
	var allowed atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})

	wg.Add(attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			defer wg.Done()
			<-start
			if limiter.Allow("shared") {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if got := allowed.Load(); got != limit {
		t.Fatalf("allowed = %d, want exactly %d", got, limit)
	}
	// A saturated key must not leak capacity to an independent key.
	if !limiter.Allow("independent") {
		t.Fatal("independent key was blocked by a saturated key")
	}
}

// BenchmarkRateLimiterAllowAccept measures the successful admission path. The
// one-nanosecond window expires the previous timestamp on every iteration, so
// the per-key hit slice stays small instead of growing with b.N. This isolates
// the lock + map + timestamp-scan cost of an accepted request.
func BenchmarkRateLimiterAllowAccept(b *testing.B) {
	limiter := middleware.NewRateLimiter(1000, time.Nanosecond)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !limiter.Allow("client") {
			b.Fatal("fresh limiter rejected an admission")
		}
	}
}

// BenchmarkRateLimiterAllowParallel measures the same admission path when many
// goroutines contend on the limiter mutex. Each parallel worker owns a distinct
// key, matching the common per-client keying strategy.
func BenchmarkRateLimiterAllowParallel(b *testing.B) {
	limiter := middleware.NewRateLimiter(1000, time.Nanosecond)
	var workers atomic.Uint64
	var rejected atomic.Bool
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		key := fmt.Sprintf("client-%d", workers.Add(1))
		for pb.Next() {
			if !limiter.Allow(key) {
				rejected.Store(true)
				return
			}
		}
	})
	b.StopTimer()
	if rejected.Load() {
		b.Fatal("fresh limiter rejected an admission")
	}
}
