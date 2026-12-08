package soak

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/server"
	"github.com/joysriramsarkar/alap-framework/web/sse"
)

const soakSSEEvents = 64

// BenchmarkSSEStream64Events times a complete SSE response: connect, parse the
// event-stream headers, read all events, and close the body. The producer emits
// a fixed number of small JSON events; there is no ticker and no sleep.
func BenchmarkSSEStream64Events(b *testing.B) {
	srv := server.New("soak-sse")
	srv.SSE("/events", func(ctx context.Context, emit func(sse.Event) error) error {
		for i := 0; i < soakSSEEvents; i++ {
			if err := emit(sse.Event{
				ID:   strconv.Itoa(i),
				Name: "tick",
				Data: map[string]int{"seq": i},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	ts := httptest.NewServer(srv)
	b.Cleanup(ts.Close)

	client := &http.Client{Transport: soakTransport(), Timeout: 30 * time.Second}
	b.Cleanup(func() { client.CloseIdleConnections() })
	url := ts.URL + "/events"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.Get(url)
		if err != nil {
			b.Fatalf("GET %s: %v", url, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			b.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
			_ = resp.Body.Close()
			b.Fatalf("Content-Type = %q", got)
		}

		count := 0
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 4<<10), 1<<20)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data: ") {
				count++
			}
		}
		scanErr := scanner.Err()
		closeErr := resp.Body.Close()
		if scanErr != nil {
			b.Fatalf("scan stream: %v", scanErr)
		}
		if closeErr != nil {
			b.Fatalf("close body: %v", closeErr)
		}
		if count != soakSSEEvents {
			b.Fatalf("received %d data lines, want %d", count, soakSSEEvents)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N*soakSSEEvents)/b.Elapsed().Seconds(), "events/s")
}
