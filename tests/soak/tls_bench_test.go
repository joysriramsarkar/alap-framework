package soak

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joysriramsarkar/alap-framework/web/router"
	"github.com/joysriramsarkar/alap-framework/web/server"
)

// newSoakTLSServer starts an httptest TLS server with a throwaway certificate.
// The returned client trusts that certificate; no CA, hostname or external
// network dependency is involved. These numbers are loopback smoke benchmarks,
// not a claim about production TLS capacity or cipher selection.
func newSoakTLSServer(tb testing.TB, configure func(*server.Server)) (*httptest.Server, *http.Client) {
	tb.Helper()
	srv := server.New("soak-tls")
	if configure != nil {
		configure(srv)
	}
	ts := httptest.NewTLSServer(srv)
	tb.Cleanup(ts.Close)

	base, ok := ts.Client().Transport.(*http.Transport)
	if !ok {
		tb.Fatal("httptest TLS client transport is not *http.Transport")
	}
	transport := base.Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 32
	transport.MaxConnsPerHost = 32
	client := &http.Client{Transport: transport}
	tb.Cleanup(func() { client.CloseIdleConnections() })
	return ts, client
}

func soakTLSServer(b *testing.B) (*httptest.Server, *http.Client) {
	b.Helper()
	return newSoakTLSServer(b, func(s *server.Server) {
		s.Router.GET("/secure", func(*router.Context) (interface{}, error) {
			return soakSmallPayload{Status: "secure", Count: 1}, nil
		})
	})
}

// BenchmarkTLSKeepAliveGET measures request/response work after the TLS
// handshake has completed. A warmup request opens the keep-alive connection
// before the timer starts.
func BenchmarkTLSKeepAliveGET(b *testing.B) {
	ts, client := soakTLSServer(b)
	url := ts.URL + "/secure"
	soakDoGET(b, client, url, nil, http.StatusOK)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}

// BenchmarkTLSNewConnectionGET disables keep-alive so every iteration pays for
// a full TCP connect, TLS handshake and HTTP request on loopback.
func BenchmarkTLSNewConnectionGET(b *testing.B) {
	ts, _ := soakTLSServer(b)
	base, ok := ts.Client().Transport.(*http.Transport)
	if !ok {
		b.Fatal("httptest TLS client transport is not *http.Transport")
	}
	transport := base.Clone()
	transport.DisableKeepAlives = true
	transport.MaxConnsPerHost = 1
	client := &http.Client{Transport: transport}
	b.Cleanup(func() { client.CloseIdleConnections() })
	url := ts.URL + "/secure"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		soakDoGET(b, client, url, nil, http.StatusOK)
	}
	b.StopTimer()
}
