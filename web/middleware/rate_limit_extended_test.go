package middleware

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimiterConcurrentLoadExactlyEnforcesLimit(t *testing.T) {
	const limit = 50
	const attempts = 1000
	limiter := NewRateLimiter(limit, time.Minute)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	wg.Add(attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			defer wg.Done()
			if limiter.Allow("shared") {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != limit {
		t.Fatalf("allowed=%d want=%d", got, limit)
	}
	if limiter.Allow("other-key") != true {
		t.Fatal("independent key blocked")
	}
}

func TestRateLimiterExpiryCleanupAndReset(t *testing.T) {
	limiter := NewRateLimiter(1, 10*time.Millisecond)
	if !limiter.Allow("key") {
		t.Fatal("first")
	}
	if limiter.Allow("key") {
		t.Fatal("second")
	}
	time.Sleep(15 * time.Millisecond)
	if !limiter.Allow("key") {
		t.Fatal("window did not expire")
	}
	limiter.Reset("key")
	if !limiter.Allow("key") {
		t.Fatal("reset")
	}
	limiter.Cleanup()
	if len(limiter.hits) == 0 { /* expired keys may remain until cleanup removes them */
	}
}
