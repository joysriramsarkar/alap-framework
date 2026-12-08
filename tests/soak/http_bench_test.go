package soak

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/middleware"
	"github.com/joysriramsarkar/alap-framework/web/router"
	"github.com/joysriramsarkar/alap-framework/web/server"
)

type soakSmallPayload struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

type soakItem struct {
	ID     int      `json:"id"`
	Name   string   `json:"name"`
	Active bool     `json:"active"`
	Tags   []string `json:"tags"`
}

type soakLargePayload struct {
	Generated string     `json:"generated"`
	Items     []soakItem `json:"items"`
}

func soakLargeJSON(items int) soakLargePayload {
	payload := soakLargePayload{Generated: "soak", Items: make([]soakItem, items)}
	for i := range payload.Items {
		payload.Items[i] = soakItem{
			ID:     i,
			Name:   "item-" + strconv.Itoa(i),
			Active: i%2 == 0,
			Tags:   []string{"bench", "http", "soak"},
		}
	}
	return payload
}

// soakRenderHTML mimics a small server-side-rendered page: the string is built
// for every request so the benchmark includes template/assembly cost.
func soakRenderHTML(rows int) string {
	var builder strings.Builder
	builder.Grow(rows*72 + 256)
	builder.WriteString("<!doctype html><html><head><title>soak</title></head><body><table>")
	for i := 0; i < rows; i++ {
		builder.WriteString("<tr><td>")
		builder.WriteString(strconv.Itoa(i))
		builder.WriteString("</td><td>row data</td></tr>")
	}
	builder.WriteString("</table></body></html>")
	return builder.String()
}

func soakStaticContent(size int) []byte {
	const line = "console.log('soak static asset');\n"
	var builder strings.Builder
	builder.Grow(size + len(line))
	for builder.Len() < size {
		builder.WriteString(line)
	}
	return []byte(builder.String())
}

func soakTransport() *http.Transport {
	return &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 128,
		MaxConnsPerHost:     128,
		IdleConnTimeout:     30 * time.Second,
	}
}

// newSoakHTTPServer starts a real loopback HTTP server backed by web/server.
// The server picks an ephemeral port; nothing outside the process is contacted.
func newSoakHTTPServer(tb testing.TB, configure func(*server.Server)) (*httptest.Server, *http.Client) {
	tb.Helper()
	srv := server.New("soak-http")
	if configure != nil {
		configure(srv)
	}
	ts := httptest.NewServer(srv)
	tb.Cleanup(ts.Close)

	client := &http.Client{Transport: soakTransport()}
	tb.Cleanup(func() { client.CloseIdleConnections() })
	return ts, client
}

// soakRequest performs one end-to-end request and fully drains/closes the body.
// It returns an error instead of failing so it can be used from parallel
// goroutines where b.Fatal is not allowed.
func soakRequest(client *http.Client, url string, headers http.Header, want int) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, readErr := io.Copy(io.Discard, resp.Body)
	closeErr := resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("read body: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close body: %w", closeErr)
	}
	if resp.StatusCode != want {
		return fmt.Errorf("status = %d, want %d", resp.StatusCode, want)
	}
	return nil
}

func soakDoGET(tb testing.TB, client *http.Client, url string, headers http.Header, want int) {
	tb.Helper()
	if err := soakRequest(client, url, headers, want); err != nil {
		tb.Fatalf("GET %s: %v", url, err)
	}
}

func soakGETBody(tb testing.TB, client *http.Client, url string, want int) []byte {
	tb.Helper()
	resp, err := client.Get(url)
	if err != nil {
		tb.Fatalf("GET %s: %v", url, err)
	}
	body, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if readErr != nil {
		tb.Fatalf("read %s: %v", url, readErr)
	}
	if closeErr != nil {
		tb.Fatalf("close %s: %v", url, closeErr)
	}
	if resp.StatusCode != want {
		tb.Fatalf("GET %s status = %d, want %d", url, resp.StatusCode, want)
	}
	return body
}

func BenchmarkHTTPJSONSmall(b *testing.B) {
	payload := soakSmallPayload{Status: "ok", Count: 1}
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		s.Router.GET("/api/small", func(*router.Context) (interface{}, error) {
			return payload, nil
		})
	})
	url := ts.URL + "/api/small"
	if body := soakGETBody(b, client, url, http.StatusOK); !strings.Contains(string(body), `"ok"`) {
		b.Fatalf("unexpected body %q", body)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}

func BenchmarkHTTPJSONLarge(b *testing.B) {
	payload := soakLargeJSON(256)
	encoded, err := json.Marshal(payload)
	if err != nil {
		b.Fatal(err)
	}
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		s.Router.GET("/api/large", func(*router.Context) (interface{}, error) {
			return payload, nil
		})
	})
	url := ts.URL + "/api/large"
	soakDoGET(b, client, url, nil, http.StatusOK)

	b.SetBytes(int64(len(encoded)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}

func BenchmarkHTTPHTML(b *testing.B) {
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		s.Router.GET("/", func(*router.Context) (interface{}, error) {
			return router.HTML(soakRenderHTML(40)), nil
		})
	})
	url := ts.URL + "/"
	if body := soakGETBody(b, client, url, http.StatusOK); len(body) < 512 {
		b.Fatalf("HTML body too small: %d bytes", len(body))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}

func BenchmarkHTTPStaticFile(b *testing.B) {
	dir := b.TempDir()
	asset := soakStaticContent(16 << 10)
	if err := os.WriteFile(filepath.Join(dir, "app.js"), asset, 0o644); err != nil {
		b.Fatal(err)
	}
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		s.Static("/assets", dir)
	})
	url := ts.URL + "/assets/app.js"
	if body := soakGETBody(b, client, url, http.StatusOK); len(body) != len(asset) {
		b.Fatalf("static body = %d bytes, want %d", len(body), len(asset))
	}

	b.SetBytes(int64(len(asset)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}

// BenchmarkHTTPGzipLargeJSON measures the server compression path. The client
// transport has automatic decompression disabled and advertises gzip itself, so
// the measured body is the compressed payload and response rendering includes
// gzip.NewWriter work.
func BenchmarkHTTPGzipLargeJSON(b *testing.B) {
	ts, _ := newSoakHTTPServer(b, func(s *server.Server) {
		s.Compression = true
		s.Router.GET("/api/gzip", func(*router.Context) (interface{}, error) {
			return router.HTML(soakRenderHTML(40)), nil
		})
	})
	url := ts.URL + "/api/gzip"

	transport := soakTransport()
	transport.DisableCompression = true
	client := &http.Client{Transport: transport}
	b.Cleanup(func() { client.CloseIdleConnections() })

	headers := http.Header{"Accept-Encoding": []string{"gzip"}}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		b.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(req)
	if err != nil {
		b.Fatal(err)
	}
	if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		b.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if err := resp.Body.Close(); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, headers, http.StatusOK)
	}
	b.StopTimer()
}

func soakChainMiddleware(step int) router.Middleware {
	storeKey := "chain-" + strconv.Itoa(step)
	headerValue := strconv.Itoa(step)
	headerKey := "X-Chain-" + strconv.Itoa(step)
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			ctx.Store[storeKey] = headerValue
			ctx.SetHeader(headerKey, headerValue)
			return next(ctx)
		}
	}
}

func soakUseMiddlewares(r *router.Router, middlewares ...router.Middleware) {
	for _, mw := range middlewares {
		r.Use(mw)
	}
}

// BenchmarkHTTPMiddlewareChain exercises the built-in recovery/request-id/
// security middleware plus logging, CORS, cache control and four custom layers.
func BenchmarkHTTPMiddlewareChain(b *testing.B) {
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		soakUseMiddlewares(s.Router,
			middleware.Logging(log.New(io.Discard, "", 0)),
			middleware.CORS(middleware.CORSConfig{AllowOrigins: []string{"https://example.test"}}),
			middleware.NoCache(),
			middleware.CacheControl("no-store"),
			soakChainMiddleware(1),
			soakChainMiddleware(2),
			soakChainMiddleware(3),
			soakChainMiddleware(4),
		)
		s.Router.GET("/api/chain", func(*router.Context) (interface{}, error) {
			return soakSmallPayload{Status: "ok", Count: 1}, nil
		})
	})
	url := ts.URL + "/api/chain"
	headers := http.Header{"Origin": []string{"https://example.test"}}
	soakDoGET(b, client, url, headers, http.StatusOK)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, headers, http.StatusOK)
	}
	b.StopTimer()
}

// BenchmarkHTTPParallelSmallJSON runs concurrent loopback requests through one
// shared client. The transport caps connections (MaxConnsPerHost) and
// RunParallel bounds goroutines to the Go scheduler's parallelism, so neither
// side is allowed to spin up an unbounded number of workers.
func BenchmarkHTTPParallelSmallJSON(b *testing.B) {
	payload := soakSmallPayload{Status: "ok", Count: 1}
	ts, client := newSoakHTTPServer(b, func(s *server.Server) {
		s.Router.GET("/api/parallel", func(*router.Context) (interface{}, error) {
			return payload, nil
		})
	})
	url := ts.URL + "/api/parallel"
	soakDoGET(b, client, url, nil, http.StatusOK)

	b.SetParallelism(1)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := soakRequest(client, url, nil, http.StatusOK); err != nil {
				b.Error(err)
				return
			}
		}
	})
	b.StopTimer()
}
