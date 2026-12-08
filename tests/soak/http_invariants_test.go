package soak

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/middleware"
	"github.com/joysriramsarkar/alap-framework/web/router"
	"github.com/joysriramsarkar/alap-framework/web/server"
)

// waitForGoroutines waits, with a bounded timeout, for the process goroutine
// count to fall back within base+slack. It asserts only that transient server
// and transport goroutines eventually exit; the exact count and timing are not
// part of the assertion.
func waitForGoroutines(t *testing.T, base, slack int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		current := runtime.NumGoroutine()
		if current <= base+slack {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d after close, baseline %d, allowed slack %d", current, base, slack)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestSoakHTTP10kMiddlewareRequests drives 10k end-to-end HTTP requests through
// the real middleware stack with a bounded worker pool. The disabled case has
// no limiter; the enabled case routes rotating per-client keys through a real
// RateLimiter. Both must reach the handler exactly 10k times with no transport
// or status errors and without leaving handlers/connections behind.
func TestSoakHTTP10kMiddlewareRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 10k HTTP request soak under -short")
	}

	const (
		requests = 10_000
		workers  = 32
	)

	modes := []struct {
		name        string
		rateLimited bool
	}{
		{name: "rate_limiter_disabled"},
		{name: "rate_limiter_enabled", rateLimited: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			var handled atomic.Int64

			srv := server.New("soak-http-invariants")
			soakUseMiddlewares(srv.Router,
				middleware.NoCache(),
				middleware.CacheControl("no-store"),
				soakChainMiddleware(1),
				soakChainMiddleware(2),
			)
			if mode.rateLimited {
				limiter := middleware.NewRateLimiter(500, time.Minute)
				var sequence atomic.Uint64
				srv.Router.Use(middleware.RateLimitWithLimiter(limiter, func(*router.Context) string {
					return "client-" + strconv.FormatUint(sequence.Add(1)%100, 10)
				}))
			}
			srv.Router.GET("/api/soak", func(*router.Context) (interface{}, error) {
				handled.Add(1)
				return soakSmallPayload{Status: "ok", Count: 1}, nil
			})

			ts := httptest.NewServer(srv)
			client := &http.Client{Transport: soakTransport(), Timeout: 10 * time.Second}
			closed := false
			closeAll := func() {
				if closed {
					return
				}
				closed = true
				client.CloseIdleConnections()
				ts.Close()
			}
			t.Cleanup(closeAll)

			url := ts.URL + "/api/soak"
			soakDoGET(t, client, url, nil, http.StatusOK)
			handled.Store(0)

			baseline := runtime.NumGoroutine()
			var next atomic.Int64
			var wg sync.WaitGroup
			errCh := make(chan error, workers)
			for worker := 0; worker < workers; worker++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						requestID := next.Add(1)
						if requestID > requests {
							return
						}
						if err := soakRequest(client, url, nil, http.StatusOK); err != nil {
							errCh <- fmt.Errorf("request %d: %w", requestID, err)
							return
						}
					}
				}()
			}
			wg.Wait()
			close(errCh)
			for err := range errCh {
				if err != nil {
					t.Error(err)
				}
			}

			if got := handled.Load(); got != requests {
				t.Fatalf("handler invocations = %d, want %d", got, requests)
			}
			body := soakGETBody(t, client, url, http.StatusOK)
			if !strings.Contains(string(body), `"status":"ok"`) {
				t.Fatalf("unexpected response body %q", body)
			}

			closeAll()
			waitForGoroutines(t, baseline, 16, 3*time.Second)
		})
	}
}
