package middleware

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/router"
)

// TrustedProxies is an immutable set of proxy IP addresses and CIDR ranges.
//
// A reverse proxy may append to X-Forwarded-For or set X-Real-IP. Those
// headers can only be believed when the TCP peer that connected to this
// process is itself a trusted proxy; otherwise any client could spoof them.
// Build a TrustedProxies value once at startup with NewTrustedProxies and
// reuse it for every request.
type TrustedProxies struct {
	networks []*net.IPNet
}

// NewTrustedProxies parses a list of IP addresses ("203.0.113.7",
// "2001:db8::1") and CIDR ranges ("10.0.0.0/8", "2001:db8::/32"). Entries may
// also be supplied as comma-separated strings and surrounding whitespace is
// ignored. A malformed entry returns an error so configuration problems are
// caught at startup rather than silently disabling proxy support.
func NewTrustedProxies(entries []string) (*TrustedProxies, error) {
	return parseTrustedProxies(entries, true)
}

// parseTrustedProxies builds a proxy set. In strict mode the first malformed
// entry is reported as an error; in lenient mode malformed entries are skipped
// so a single typo cannot silently trust something it should not.
func parseTrustedProxies(entries []string, strict bool) (*TrustedProxies, error) {
	trusted := &TrustedProxies{}
	var firstErr error
	for _, raw := range entries {
		for _, entry := range strings.Split(raw, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			if strings.Contains(entry, "/") {
				_, network, err := net.ParseCIDR(entry)
				if err != nil {
					if strict {
						return nil, fmt.Errorf("middleware: invalid trusted proxy CIDR %q: %w", entry, err)
					}
					if firstErr == nil {
						firstErr = fmt.Errorf("middleware: invalid trusted proxy CIDR %q: %w", entry, err)
					}
					continue
				}
				trusted.networks = append(trusted.networks, network)
				continue
			}
			ip := net.ParseIP(entry)
			if ip == nil {
				if strict {
					return nil, fmt.Errorf("middleware: invalid trusted proxy address %q", entry)
				}
				if firstErr == nil {
					firstErr = fmt.Errorf("middleware: invalid trusted proxy address %q", entry)
				}
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				ip = v4
				trusted.networks = append(trusted.networks, &net.IPNet{IP: ip, Mask: net.CIDRMask(32, 32)})
			} else {
				trusted.networks = append(trusted.networks, &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)})
			}
		}
	}
	return trusted, firstErr
}

// ParseTrustedProxies is an alias for NewTrustedProxies.
func ParseTrustedProxies(entries []string) (*TrustedProxies, error) {
	return NewTrustedProxies(entries)
}

// Contains reports whether ip is within one of the configured proxy ranges.
// A nil set contains nothing, which is the safe default.
func (t *TrustedProxies) Contains(ip net.IP) bool {
	if t == nil || ip == nil {
		return false
	}
	for _, network := range t.networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// Len returns the number of configured IP addresses and CIDR ranges.
func (t *TrustedProxies) Len() int {
	if t == nil {
		return 0
	}
	return len(t.networks)
}

// ClientIP resolves the originating client address for a request.
//
// It only uses X-Forwarded-For or X-Real-IP when the direct peer
// (ctx.RemoteAddr) belongs to trusted. X-Forwarded-For is walked from right to
// left, skipping trusted proxies, and the first untrusted address is returned.
// Malformed header entries are never trusted: the direct peer address is used
// instead. trusted is parsed on each call, so callers with a hot path should
// prefer NewTrustedProxies together with ClientIPFromTrustedProxies.
//
// An empty or malformed ctx.RemoteAddr yields "".
func ClientIP(ctx *router.Context, trusted []string) string {
	set, err := NewTrustedProxies(trusted)
	if err != nil {
		// Keep any valid entries; malformed ones are never trusted.
		set, _ = parseTrustedProxies(trusted, false)
	}
	return ClientIPFromTrustedProxies(ctx, set)
}

// ClientIPFromTrustedProxies is ClientIP with an already parsed proxy set.
// Passing nil trusts no proxies and therefore ignores forwarded headers.
func ClientIPFromTrustedProxies(ctx *router.Context, trusted *TrustedProxies) string {
	if ctx == nil {
		return ""
	}
	peer := parsePeerIP(ctx.RemoteAddr)
	if peer == nil {
		return ""
	}
	peerValue := peer.String()

	// Forwarded headers are only meaningful when the direct connection comes
	// from a proxy we control.
	if !trusted.Contains(peer) {
		return peerValue
	}

	if forwarded := ctx.Header("X-Forwarded-For"); forwarded != "" {
		hops := strings.Split(forwarded, ",")
		parsed := make([]net.IP, len(hops))
		// Validate the whole chain first: a malformed hop anywhere makes the
		// chain untrustworthy, so fall back to the direct peer.
		for i, hop := range hops {
			entry := strings.TrimSpace(hop)
			if entry == "" {
				return peerValue
			}
			ip := parseAddress(entry)
			if ip == nil {
				return peerValue
			}
			parsed[i] = ip
		}
		for i := len(parsed) - 1; i >= 0; i-- {
			if trusted.Contains(parsed[i]) {
				continue
			}
			return parsed[i].String()
		}
		// Every hop was a trusted proxy; there is no untrusted client address
		// to report, so fall back to the peer.
		return peerValue
	}

	if realIP := strings.TrimSpace(ctx.Header("X-Real-IP")); realIP != "" {
		ip := parseAddress(realIP)
		if ip == nil {
			return peerValue
		}
		return ip.String()
	}

	return peerValue
}

// ClientIP resolves the client address using this trusted proxy set.
func (t *TrustedProxies) ClientIP(ctx *router.Context) string {
	return ClientIPFromTrustedProxies(ctx, t)
}

// parsePeerIP extracts an IP from a net/http RemoteAddr value. It accepts
// "host:port", bare IPv4, bare or bracketed IPv6, and IPv6 with a zone. A value
// that has a host:port shape with a non-numeric port is treated as malformed.
func parsePeerIP(remoteAddr string) net.IP {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return nil
	}
	host := remoteAddr
	if parsedHost, port, err := net.SplitHostPort(remoteAddr); err == nil {
		if !validPort(port) {
			return nil
		}
		host = parsedHost
	}
	host = strings.TrimSpace(host)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if zone := strings.LastIndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	return normalizeIP(net.ParseIP(host))
}

// parseAddress parses an address from a forwarding header. X-Forwarded-For is
// specified to contain bare addresses, but some proxies append an optional
// port; both forms are accepted. Anything else is rejected.
func parseAddress(value string) net.IP {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	host := value
	if strings.HasPrefix(value, "[") {
		if parsedHost, port, err := net.SplitHostPort(value); err == nil {
			if !validPort(port) {
				return nil
			}
			host = parsedHost
		} else {
			host = strings.Trim(value, "[]")
		}
	} else if parsedHost, port, err := net.SplitHostPort(value); err == nil {
		if !validPort(port) {
			return nil
		}
		host = parsedHost
	}
	if zone := strings.LastIndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	return normalizeIP(net.ParseIP(host))
}

func validPort(port string) bool {
	value, err := strconv.Atoi(port)
	return err == nil && value >= 0 && value <= 65535
}

func normalizeIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip.To16()
}

// RateLimitConfig configures RateLimitWithConfig.
type RateLimitConfig struct {
	// Requests is the maximum number of requests allowed per window.
	Requests int
	// Window is the length of the rate-limit window. Zero means one minute.
	Window time.Duration
	// KeyFunc overrides the default client-IP key. When supplied,
	// TrustedProxies is not consulted because the caller owns key selection.
	KeyFunc func(ctx *router.Context) string
	// TrustedProxies lists proxy IPs/CIDRs whose forwarding headers may be
	// honored. Invalid entries are ignored (they are simply never trusted).
	TrustedProxies []string
}

// RateLimitWithConfig builds a rate-limiting middleware with explicit trusted
// proxy configuration and an optional key function.
func RateLimitWithConfig(cfg RateLimitConfig) router.Middleware {
	limiter := NewRateLimiter(cfg.Requests, cfg.Window)
	keyFunc := cfg.KeyFunc
	if keyFunc == nil {
		trusted, err := NewTrustedProxies(cfg.TrustedProxies)
		if err != nil {
			trusted, _ = parseTrustedProxies(cfg.TrustedProxies, false)
		}
		keyFunc = func(ctx *router.Context) string {
			return ClientIPFromTrustedProxies(ctx, trusted)
		}
	}
	return RateLimitWithLimiter(limiter, keyFunc)
}

// RateLimitWithTrustedProxies is RateLimit plus a trusted proxy allowlist. Only
// requests whose direct peer is in trusted may influence the client IP through
// X-Forwarded-For or X-Real-IP. Spoofed headers from untrusted peers are
// ignored and all such clients share their real peer address as the key.
func RateLimitWithTrustedProxies(requestsPerMin int, trusted []string) router.Middleware {
	return RateLimitWithConfig(RateLimitConfig{
		Requests:       requestsPerMin,
		Window:         time.Minute,
		TrustedProxies: trusted,
	})
}

// RateLimitWithWindowAndTrustedProxies combines a custom window with a trusted
// proxy allowlist.
func RateLimitWithWindowAndTrustedProxies(requests int, window time.Duration, trusted []string) router.Middleware {
	return RateLimitWithConfig(RateLimitConfig{
		Requests:       requests,
		Window:         window,
		TrustedProxies: trusted,
	})
}
