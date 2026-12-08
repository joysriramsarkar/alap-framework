package middleware

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/router"
)

func Recovery() router.Middleware {
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (res interface{}, err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					log.Printf("alap: recovered panic request_id=%s: %v\n%s", ctx.TraceID, recovered, debug.Stack())
					err = router.InternalServerError("internal server panic")
					ctx.IsAborted = true
					ctx.StatusCode = http.StatusInternalServerError
					res = nil
				}
			}()
			return next(ctx)
		}
	}
}

func RequestID() router.Middleware {
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			requestID := ctx.Header("X-Request-ID")
			if requestID == "" {
				requestID = randomID(16)
				if ctx.Headers == nil {
					ctx.Headers = make(map[string]string)
				}
				ctx.Headers["X-Request-ID"] = requestID
			}
			ctx.TraceID = requestID
			ctx.SetHeader("X-Request-ID", requestID)
			return next(ctx)
		}
	}
}

func randomID(size int) string {
	bytes := make([]byte, size)
	_, _ = rand.Read(bytes)
	return hex.EncodeToString(bytes)
}

func SecurityHeaders() router.Middleware {
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			headers := map[string]string{
				"X-Content-Type-Options":            "nosniff",
				"X-Frame-Options":                   "SAMEORIGIN",
				"Referrer-Policy":                   "strict-origin-when-cross-origin",
				"Content-Security-Policy":           "default-src 'self'",
				"Strict-Transport-Security":         "max-age=31536000; includeSubDomains",
				"Permissions-Policy":                "camera=(), microphone=(), geolocation=(), payment=()",
				"Cross-Origin-Opener-Policy":        "same-origin",
				"Cross-Origin-Resource-Policy":      "same-origin",
				"X-Permitted-Cross-Domain-Policies": "none",
			}
			for key, value := range headers {
				ctx.SetHeader(key, value)
				if ctx.Headers == nil {
					ctx.Headers = make(map[string]string)
				}
				ctx.Headers[key] = value
			}
			return next(ctx)
		}
	}
}

// Logging logs method, path, status, duration and request ID. Status is inferred
// from returned errors and ctx.StatusCode; response rendering details remain in
// web/server.
func Logging(logger *log.Logger) router.Middleware {
	if logger == nil {
		logger = log.Default()
	}
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			started := time.Now()
			result, err := next(ctx)
			status := ctx.StatusCode
			if status == 0 {
				status = http.StatusOK
			}
			if err != nil {
				status = router.StatusFromError(err, http.StatusInternalServerError)
			}
			logger.Printf("%s %s %d %s request_id=%s", ctx.Method, ctx.Path, status, time.Since(started), ctx.TraceID)
			return result, err
		}
	}
}

func BasicAuth(username, password string, realm ...string) router.Middleware {
	authRealm := "Restricted"
	if len(realm) > 0 {
		authRealm = realm[0]
	}
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			providedUser, providedPassword, ok := parseBasicAuth(ctx.Header("Authorization"))
			if !ok || subtle.ConstantTimeCompare([]byte(providedUser), []byte(username)) != 1 || subtle.ConstantTimeCompare([]byte(providedPassword), []byte(password)) != 1 {
				ctx.SetHeader("WWW-Authenticate", `Basic realm="`+strings.ReplaceAll(authRealm, `"`, "")+`", charset="UTF-8"`)
				return nil, router.Unauthorized("authentication required")
			}
			return next(ctx)
		}
	}
}

func parseBasicAuth(header string) (username, password string, ok bool) {
	if !strings.HasPrefix(header, "Basic ") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(header, "Basic ")))
	if err != nil {
		return "", "", false
	}
	credentials := string(decoded)
	colon := strings.IndexByte(credentials, ':')
	if colon < 0 {
		return "", "", false
	}
	return credentials[:colon], credentials[colon+1:], true
}

func BearerAuth(validate func(token string) bool, realm ...string) router.Middleware {
	authRealm := "Restricted"
	if len(realm) > 0 {
		authRealm = realm[0]
	}
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			authorization := ctx.Header("Authorization")
			token := ""
			if strings.HasPrefix(authorization, "Bearer ") {
				token = strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
			}
			if token == "" || validate == nil || !validate(token) {
				ctx.SetHeader("WWW-Authenticate", `Bearer realm="`+strings.ReplaceAll(authRealm, `"`, "")+`"`)
				return nil, router.Unauthorized("authentication required")
			}
			return next(ctx)
		}
	}
}

func CacheControl(value string) router.Middleware {
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			ctx.SetHeader("Cache-Control", value)
			return next(ctx)
		}
	}
}
func NoCache() router.Middleware {
	return CacheControl("no-cache, no-store, must-revalidate, max-age=0")
}

type CORSConfig struct {
	AllowOrigins         []string
	AllowMethods         []string
	AllowHeaders         []string
	ExposeHeaders        []string
	AllowCredentials     bool
	MaxAge               int // seconds; zero omits Access-Control-Max-Age
	AllowOriginFunc      func(origin string) bool
	OptionsSuccessStatus int
}

func CORS(cfg CORSConfig) router.Middleware {
	origins := cfg.AllowOrigins
	if len(origins) == 0 {
		origins = []string{"*"}
	}
	methods := cfg.AllowMethods
	if len(methods) == 0 {
		methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodHead}
	}
	headers := cfg.AllowHeaders
	if len(headers) == 0 {
		headers = []string{"Content-Type", "Authorization", "X-Request-ID", "X-CSRF-Token"}
	}
	optionsSuccessStatus := cfg.OptionsSuccessStatus
	if optionsSuccessStatus == 0 {
		optionsSuccessStatus = http.StatusNoContent
	}

	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			origin := ctx.Header("Origin")
			allowed := originAllowed(origin, origins, cfg.AllowOriginFunc)
			preflight := ctx.Method == http.MethodOptions && ctx.Header("Access-Control-Request-Method") != ""
			ctx.AddVary("Origin")
			if preflight {
				ctx.AddVary("Access-Control-Request-Method", "Access-Control-Request-Headers")
			}

			if allowed {
				allowOriginValue := origin
				if allowOriginValue == "" {
					allowOriginValue = "*"
				}
				if containsValue(origins, "*") {
					if cfg.AllowCredentials {
						if origin != "" {
							allowOriginValue = origin
						}
					} else {
						allowOriginValue = "*"
					}
				}
				ctx.SetHeader("Access-Control-Allow-Origin", allowOriginValue)
				if cfg.AllowCredentials {
					ctx.SetHeader("Access-Control-Allow-Credentials", "true")
				}
				ctx.SetHeader("Access-Control-Allow-Methods", strings.Join(methods, ", "))
				allowHeadersValue := strings.Join(headers, ", ")
				if requested := ctx.Header("Access-Control-Request-Headers"); requested != "" && containsValue(headers, "*") {
					allowHeadersValue = requested
				}
				ctx.SetHeader("Access-Control-Allow-Headers", allowHeadersValue)
				if len(cfg.ExposeHeaders) > 0 {
					ctx.SetHeader("Access-Control-Expose-Headers", strings.Join(cfg.ExposeHeaders, ", "))
				}
				if cfg.MaxAge > 0 {
					ctx.SetHeader("Access-Control-Max-Age", fmt.Sprintf("%d", cfg.MaxAge))
				}
			}

			if preflight {
				if !allowed {
					return nil, router.Forbidden("origin is not allowed")
				}
				// Browsers expect preflight checks against the actual method and
				// headers, not only a permissive response header.
				requestedMethod := ctx.Header("Access-Control-Request-Method")
				if !containsValue(methods, requestedMethod) {
					return nil, router.Forbidden("method is not allowed")
				}
				if requestedHeaders := ctx.Header("Access-Control-Request-Headers"); requestedHeaders != "" && !headersAllowed(requestedHeaders, headers) {
					return nil, router.Forbidden("headers are not allowed")
				}
				return router.NoContent().SetStatus(optionsSuccessStatus), nil
			}
			return next(ctx)
		}
	}
}

func containsValue(values []string, value string) bool {
	for _, item := range values {
		if item == "*" || strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}
func headersAllowed(requested string, allowed []string) bool {
	if containsValue(allowed, "*") {
		return true
	}
	for _, header := range strings.Split(requested, ",") {
		if !containsValue(allowed, strings.TrimSpace(header)) {
			return false
		}
	}
	return true
}

func originAllowed(origin string, allowed []string, allowFunc func(string) bool) bool {
	if origin == "" {
		return true
	}
	if allowFunc != nil && allowFunc(origin) {
		return true
	}
	if containsValue(allowed, "*") {
		return true
	}
	for _, pattern := range allowed {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(pattern), "/"), strings.TrimRight(origin, "/")) {
			return true
		}
		if originMatchesWildcard(origin, pattern) {
			return true
		}
	}
	return false
}

func originMatchesWildcard(origin, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if !strings.Contains(pattern, "*") {
		return false
	}
	quoted := regexp.QuoteMeta(pattern)
	quoted = strings.ReplaceAll(quoted, `\*`, `[^.]+`)
	matcher, err := regexp.Compile(`^(?i)` + quoted + `$`)
	if err != nil {
		return false
	}
	return matcher.MatchString(origin)
}

type RateLimiter struct {
	max  int
	win  time.Duration
	hits map[string][]time.Time
	mu   sync.Mutex
}

func NewRateLimiter(max int, win time.Duration) *RateLimiter {
	return &RateLimiter{max: max, win: win, hits: make(map[string][]time.Time)}
}

func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.max <= 0 {
		return false
	}
	if rl.win <= 0 {
		rl.win = time.Minute
	}
	now := time.Now()
	cutoff := now.Add(-rl.win)
	valid := make([]time.Time, 0, len(rl.hits[key])+1)
	for _, hit := range rl.hits[key] {
		if hit.After(cutoff) {
			valid = append(valid, hit)
		}
	}
	if len(valid) >= rl.max {
		rl.hits[key] = valid
		return false
	}
	rl.hits[key] = append(valid, now)
	return true
}

func (rl *RateLimiter) Cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	cutoff := time.Now().Add(-rl.win)
	for key, hits := range rl.hits {
		valid := hits[:0]
		for _, hit := range hits {
			if hit.After(cutoff) {
				valid = append(valid, hit)
			}
		}
		if len(valid) == 0 {
			delete(rl.hits, key)
		} else {
			rl.hits[key] = valid
		}
	}
}
func (rl *RateLimiter) Reset(key ...string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(key) == 0 {
		rl.hits = make(map[string][]time.Time)
		return
	}
	for _, item := range key {
		delete(rl.hits, item)
	}
}
func (rl *RateLimiter) RetryAfter(key string) time.Duration {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.hits[key]) == 0 {
		return 0
	}
	retry := rl.hits[key][0].Add(rl.win).Sub(time.Now())
	if retry < 0 {
		return 0
	}
	return retry
}

// RateLimit limits requests per minute by client IP. Forwarding headers are
// ignored because no proxies are trusted by default; use
// RateLimitWithTrustedProxies when running behind a reverse proxy.
func RateLimit(requestsPerMin int) router.Middleware {
	return RateLimitWithWindow(requestsPerMin, time.Minute, nil)
}

// RateLimitWithWindow limits requests over a custom window. When keyFunc is nil
// the direct peer address is used and forwarding headers are ignored. Use
// RateLimitWithTrustedProxies to honor X-Forwarded-For/X-Real-IP.
func RateLimitWithWindow(requests int, window time.Duration, keyFunc func(ctx *router.Context) string) router.Middleware {
	limiter := NewRateLimiter(requests, window)
	return RateLimitWithLimiter(limiter, keyFunc)
}

// RateLimitWithLimiter applies an existing limiter. When keyFunc is nil the
// direct peer address is used. The limiter is shared by all requests handled by
// the returned middleware and is safe for concurrent use.
func RateLimitWithLimiter(limiter *RateLimiter, keyFunc func(ctx *router.Context) string) router.Middleware {
	if limiter == nil {
		limiter = NewRateLimiter(0, time.Minute)
	}
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			key := ""
			if keyFunc != nil {
				key = keyFunc(ctx)
			} else {
				key = clientIP(ctx)
			}
			if key == "" {
				key = "unknown"
			}
			if !limiter.Allow(key) {
				if retryAfter := limiter.RetryAfter(key); retryAfter > 0 {
					ctx.SetHeader("Retry-After", fmt.Sprintf("%d", int(retryAfter.Seconds())+1))
				}
				return nil, router.TooManyRequests("rate limit exceeded")
			}
			return next(ctx)
		}
	}
}

// clientIP returns the direct peer address without trusting any forwarding
// headers. Use ClientIP/ClientIPFromTrustedProxies when proxies are trusted.
func clientIP(ctx *router.Context) string {
	return ClientIPFromTrustedProxies(ctx, nil)
}

// CSRF implements double-submit-cookie protection. Safe requests receive a
// random token cookie; unsafe methods require the matching token in
// X-CSRF-Token (or X-XSRF-Token). Combine with Secure, SameSite cookies in
// production and enforce trusted origins at the server boundary.
func CSRF(cookieName, headerName string) router.Middleware {
	if cookieName == "" {
		cookieName = "csrf_token"
	}
	if headerName == "" {
		headerName = "X-CSRF-Token"
	}
	return func(next router.HandlerFunc) router.HandlerFunc {
		return func(ctx *router.Context) (interface{}, error) {
			method := strings.ToUpper(ctx.Method)
			safe := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions || method == http.MethodTrace
			cookieToken, hasCookie := ctx.Cookie(cookieName)
			if safe {
				if !hasCookie || cookieToken == "" {
					cookieToken = randomID(32)
					ctx.SetCookie(&http.Cookie{Name: cookieName, Value: cookieToken, Path: "/", SameSite: http.SameSiteStrictMode, Secure: ctx.Scheme == "https"})
				}
				return next(ctx)
			}
			providedToken := ctx.Header(headerName)
			if providedToken == "" {
				providedToken = ctx.Header("X-XSRF-Token")
			}
			if !hasCookie || cookieToken == "" || providedToken == "" || subtle.ConstantTimeCompare([]byte(cookieToken), []byte(providedToken)) != 1 {
				return nil, router.Forbidden("invalid CSRF token")
			}
			return next(ctx)
		}
	}
}
