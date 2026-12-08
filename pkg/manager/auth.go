package manager

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

var (
	// ErrInvalidAuthorizer is returned when a credential cannot be applied
	// safely, for example an empty bearer token or a token containing CR/LF.
	ErrInvalidAuthorizer = errors.New("nilpm: invalid registry authorizer")

	// ErrCrossOriginRedirect is returned by strict redirect policies when a
	// request authenticated with an Authorizer is redirected to a different
	// origin.
	ErrCrossOriginRedirect = errors.New("nilpm: refusing cross-origin redirect")
)

// Authorizer adds credentials to an outgoing registry or index request.
// Implementations must not log or otherwise disclose the credential material.
type Authorizer interface {
	Authorize(*http.Request) error
}

// AuthorizerFunc adapts an ordinary function to Authorizer.
type AuthorizerFunc func(*http.Request) error

// Authorize calls f. A nil AuthorizerFunc is a no-op.
func (f AuthorizerFunc) Authorize(req *http.Request) error {
	if f == nil {
		return nil
	}
	return f(req)
}

// BearerToken returns an Authorizer that sets "Authorization: Bearer <token>".
//
// An empty token is invalid rather than a silent no-op: a registry configured
// with missing credentials fails closed with ErrInvalidAuthorizer instead of
// making an unauthenticated request. CR/LF is rejected to prevent header
// injection. The token is captured in the closure and never logged.
func BearerToken(token string) Authorizer {
	trimmed := strings.TrimSpace(token)
	return AuthorizerFunc(func(req *http.Request) error {
		if req == nil {
			return fmt.Errorf("%w: nil request", ErrInvalidAuthorizer)
		}
		if trimmed == "" {
			return fmt.Errorf("%w: empty bearer token", ErrInvalidAuthorizer)
		}
		if strings.ContainsAny(trimmed, "\r\n\x00") {
			return fmt.Errorf("%w: bearer token contains control characters", ErrInvalidAuthorizer)
		}
		req.Header.Set("Authorization", "Bearer "+trimmed)
		return nil
	})
}

// BasicAuth returns an Authorizer that applies HTTP Basic authentication.
// An empty user name is rejected with ErrInvalidAuthorizer. SetBasicAuth
// base64-encodes the credentials, so CR/LF cannot inject headers.
func BasicAuth(user, pass string) Authorizer {
	return AuthorizerFunc(func(req *http.Request) error {
		if req == nil {
			return fmt.Errorf("%w: nil request", ErrInvalidAuthorizer)
		}
		if strings.TrimSpace(user) == "" {
			return fmt.Errorf("%w: empty basic-auth user", ErrInvalidAuthorizer)
		}
		if strings.ContainsAny(user, "\r\n\x00") || strings.ContainsAny(pass, "\r\n\x00") {
			return fmt.Errorf("%w: basic-auth credentials contain control characters", ErrInvalidAuthorizer)
		}
		req.SetBasicAuth(user, pass)
		return nil
	})
}

// applyAuthorizer runs a nil-safe authorization step.
func applyAuthorizer(authorizer Authorizer, req *http.Request) error {
	if authorizer == nil {
		return nil
	}
	if err := authorizer.Authorize(req); err != nil {
		return fmt.Errorf("authorize request: %w", err)
	}
	return nil
}

// sameOriginURL reports whether two URLs share scheme and authority (host and
// port). Credentials are never forwarded across an origin boundary.
func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// stripSensitiveRedirectHeaders removes credential-bearing headers from a
// redirect request that crosses an origin boundary.
func stripSensitiveRedirectHeaders(req *http.Request) {
	if req == nil {
		return
	}
	for _, name := range []string{"Authorization", "Proxy-Authorization", "Cookie", "Cookie2"} {
		req.Header.Del(name)
	}
}
