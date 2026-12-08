package middleware

import (
	"net"
	"testing"

	"github.com/joysriramsarkar/alap-framework/web/router"
)

func newIPContext(remoteAddr string, headers map[string]string) *router.Context {
	ctx := router.NewContext("GET", "/")
	ctx.RemoteAddr = remoteAddr
	for key, value := range headers {
		ctx.Headers[key] = value
	}
	return ctx
}

func TestNewTrustedProxiesParsing(t *testing.T) {
	trusted, err := NewTrustedProxies([]string{
		"10.0.0.0/8",
		" 192.168.1.10 ",
		"2001:db8::/32",
		"172.16.0.0/12, 127.0.0.1",
		"",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, want := trusted.Len(), 5; got != want {
		t.Fatalf("Len()=%d want=%d", got, want)
	}

	cases := []struct {
		ip   string
		want bool
	}{
		{"10.20.30.40", true},
		{"192.168.1.10", true},
		{"192.168.1.11", false},
		{"2001:db8::1", true},
		{"2001:db9::1", false},
		{"172.31.0.1", true},
		{"127.0.0.1", true},
		{"8.8.8.8", false},
	}
	for _, tc := range cases {
		if got := trusted.Contains(net.ParseIP(tc.ip)); got != tc.want {
			t.Errorf("Contains(%s)=%v want=%v", tc.ip, got, tc.want)
		}
	}

	var nilSet *TrustedProxies
	if nilSet.Contains(net.ParseIP("10.0.0.1")) {
		t.Fatal("nil set must not trust anything")
	}
	if nilSet.Len() != 0 {
		t.Fatal("nil set length must be zero")
	}
}

func TestNewTrustedProxiesRejectsMalformedEntries(t *testing.T) {
	for _, entries := range [][]string{
		{"10.0.0.0/33"},
		{"not-an-ip"},
		{"2001:db8::/129"},
		{"10.0.0.0/8", "bad"},
	} {
		if _, err := NewTrustedProxies(entries); err == nil {
			t.Fatalf("expected error for %v", entries)
		}
	}
	if _, err := NewTrustedProxies(nil); err != nil {
		t.Fatalf("nil entries should be valid: %v", err)
	}
}

func TestClientIPIgnoresSpoofedHeadersFromUntrustedPeer(t *testing.T) {
	ctx := newIPContext("198.51.100.10:443", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
		"X-Real-IP":       "203.0.113.6",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "198.51.100.10" {
		t.Fatalf("spoofed headers were trusted: got %q", got)
	}
}

func TestClientIPTrustedProxyHonored(t *testing.T) {
	ctx := newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "203.0.113.5" {
		t.Fatalf("trusted proxy header not honored: got %q", got)
	}

	realCtx := newIPContext("10.0.0.2:1234", map[string]string{
		"X-Real-IP": "203.0.113.6",
	})
	if got := ClientIP(realCtx, []string{"10.0.0.2"}); got != "203.0.113.6" {
		t.Fatalf("trusted X-Real-IP not honored: got %q", got)
	}
}

func TestClientIPMultiHopWalksRightToLeft(t *testing.T) {
	ctx := newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "198.51.100.7, 10.0.0.5, 10.0.0.3",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "198.51.100.7" {
		t.Fatalf("multi-hop result=%q want=198.51.100.7", got)
	}

	// The right-most untrusted hop wins even if earlier hops look public.
	ctx = newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "198.51.100.7, 203.0.113.9",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "203.0.113.9" {
		t.Fatalf("right-most untrusted hop result=%q want=203.0.113.9", got)
	}

	// A fully trusted chain has no untrusted client address; use the peer.
	ctx = newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "10.0.0.4, 10.0.0.3",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "10.0.0.2" {
		t.Fatalf("trusted-only chain result=%q want=10.0.0.2", got)
	}
}

func TestClientIPMalformedForwardedValuesFallBackToPeer(t *testing.T) {
	trusted := []string{"10.0.0.0/8"}
	for _, header := range []string{
		"not-an-ip",
		"203.0.113.5, ",
		"203.0.113.5,,203.0.113.6",
		"203.0.113.5:bad-port",
	} {
		ctx := newIPContext("10.0.0.2:1234", map[string]string{"X-Forwarded-For": header})
		if got := ClientIP(ctx, trusted); got != "10.0.0.2" {
			t.Errorf("header %q: got %q want peer 10.0.0.2", header, got)
		}
	}

	ctx := newIPContext("10.0.0.2:1234", map[string]string{"X-Real-IP": "garbage"})
	if got := ClientIP(ctx, trusted); got != "10.0.0.2" {
		t.Fatalf("malformed X-Real-IP trusted: got %q", got)
	}
}

func TestClientIPMalformedTrustedEntriesAreNeverTrusted(t *testing.T) {
	ctx := newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	// One valid entry remains usable even though another is malformed.
	if got := ClientIP(ctx, []string{"bad-cidr", "10.0.0.0/8"}); got != "203.0.113.5" {
		t.Fatalf("valid trusted entry ignored: got %q", got)
	}
	// Only malformed entries means no proxies are trusted.
	if got := ClientIP(ctx, []string{"bad-cidr"}); got != "10.0.0.2" {
		t.Fatalf("malformed entry trusted: got %q", got)
	}
}

func TestClientIPIPv6(t *testing.T) {
	ctx := newIPContext("[2001:db8::1]:8080", map[string]string{
		"X-Forwarded-For": "2001:db9::9, 2001:db8::2",
	})
	if got := ClientIP(ctx, []string{"2001:db8::/32"}); got != "2001:db9::9" {
		t.Fatalf("IPv6 chain result=%q want=2001:db9::9", got)
	}

	ctx = newIPContext("2001:db9::1:8080", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	// A bare IPv6 peer is valid but outside the trusted range, so headers are
	// ignored.
	if got := ClientIP(ctx, []string{"2001:db8::/32"}); got != "2001:db9::1:8080" {
		t.Fatalf("untrusted bare IPv6 peer: got %q", got)
	}

	ctx = newIPContext("2001:db8::1", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	if got := ClientIP(ctx, []string{"2001:db8::/32"}); got != "203.0.113.5" {
		t.Fatalf("bare IPv6 peer not trusted: got %q", got)
	}

	ctx = newIPContext("2001:db8::zz", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	if got := ClientIP(ctx, []string{"2001:db8::/32"}); got != "" {
		t.Fatalf("malformed IPv6 peer got %q want empty", got)
	}
}

func TestClientIPRemoteAddrWithoutPort(t *testing.T) {
	ctx := newIPContext("203.0.113.4", map[string]string{
		"X-Forwarded-For": "198.51.100.1",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "203.0.113.4" {
		t.Fatalf("got %q want=203.0.113.4", got)
	}

	ctx = newIPContext("10.0.0.9", map[string]string{
		"X-Forwarded-For": "198.51.100.1",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "198.51.100.1" {
		t.Fatalf("trusted bare peer not honored: got %q", got)
	}
}

func TestClientIPForwardedAddressWithPort(t *testing.T) {
	ctx := newIPContext("10.0.0.2:1234", map[string]string{
		"X-Forwarded-For": "203.0.113.9:5555",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "203.0.113.9" {
		t.Fatalf("got %q want=203.0.113.9", got)
	}
}

func TestClientIPEmptyAndMalformedPeer(t *testing.T) {
	if got := ClientIP(nil, []string{"10.0.0.0/8"}); got != "" {
		t.Fatalf("nil ctx got %q", got)
	}
	if got := ClientIP(&router.Context{}, []string{"10.0.0.0/8"}); got != "" {
		t.Fatalf("empty RemoteAddr got %q", got)
	}
	ctx := newIPContext("not-an-address:abc", map[string]string{
		"X-Forwarded-For": "203.0.113.5",
	})
	if got := ClientIP(ctx, []string{"10.0.0.0/8"}); got != "" {
		t.Fatalf("malformed RemoteAddr got %q", got)
	}
}

func TestRateLimitWithTrustedProxiesIgnoresSpoofing(t *testing.T) {
	mw := RateLimitWithTrustedProxies(1, []string{"10.0.0.0/8"})
	handler := mw(func(ctx *router.Context) (interface{}, error) {
		return "ok", nil
	})

	first := newIPContext("198.51.100.10:1111", map[string]string{"X-Forwarded-For": "203.0.113.1"})
	if _, err := handler(first); err != nil {
		t.Fatalf("first request rejected: %v", err)
	}
	// Different spoofed XFF from the same untrusted peer must share a bucket.
	second := newIPContext("198.51.100.10:2222", map[string]string{"X-Forwarded-For": "203.0.113.2"})
	if _, err := handler(second); err == nil {
		t.Fatal("spoofed X-Forwarded-For bypassed the rate limit")
	}
}

func TestRateLimitWithTrustedProxiesSeparatesClients(t *testing.T) {
	mw := RateLimitWithTrustedProxies(1, []string{"10.0.0.0/8"})
	handler := mw(func(ctx *router.Context) (interface{}, error) {
		return "ok", nil
	})

	first := newIPContext("10.0.0.2:1111", map[string]string{"X-Forwarded-For": "203.0.113.1"})
	if _, err := handler(first); err != nil {
		t.Fatalf("first client rejected: %v", err)
	}
	second := newIPContext("10.0.0.3:2222", map[string]string{"X-Forwarded-For": "203.0.113.2"})
	if _, err := handler(second); err != nil {
		t.Fatalf("second client rejected: %v", err)
	}
	repeat := newIPContext("10.0.0.2:3333", map[string]string{"X-Forwarded-For": "203.0.113.1"})
	if _, err := handler(repeat); err == nil {
		t.Fatal("same client was not rate limited")
	}
}
