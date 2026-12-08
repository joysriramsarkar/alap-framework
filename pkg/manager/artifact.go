package manager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultMaxArtifactSize bounds a single artifact download. A response
	// larger than this is rejected instead of being buffered or written.
	DefaultMaxArtifactSize int64 = 128 << 20 // 128 MiB

	// DefaultHTTPTimeout bounds one artifact download when the caller's
	// context has no shorter deadline.
	DefaultHTTPTimeout = 60 * time.Second

	// DefaultMaxRedirects is the maximum redirect chain length.
	DefaultMaxRedirects = 10
)

var (
	// ErrHTTPStatus is returned when an artifact server responds with a
	// non-2xx status.
	ErrHTTPStatus = errors.New("nilpm: artifact server returned an HTTP error")

	// ErrArtifactTooLarge is returned when a response exceeds the configured
	// size limit.
	ErrArtifactTooLarge = errors.New("nilpm: artifact exceeds maximum size")

	// ErrTooManyRedirects is returned when a redirect chain exceeds the
	// configured limit.
	ErrTooManyRedirects = errors.New("nilpm: too many redirects")

	// ErrInvalidArtifactURL is returned for missing, relative, non-HTTP(S), or
	// otherwise unsafe artifact URLs.
	ErrInvalidArtifactURL = errors.New("nilpm: invalid artifact URL")

	// ErrNilWriter is returned when Download is called without a destination.
	ErrNilWriter = errors.New("nilpm: nil artifact destination")
)

// Artifact describes one already-resolved package artifact. NilPM does not
// invent a discovery API: the URL must come from a lockfile or from an
// explicit registry response supplied by the caller.
type Artifact struct {
	Name    string
	Version string

	// URL is the explicit HTTP(S) URL of the artifact.
	URL string

	// Resolved is an alias for URL, matching the lockfile field name. URL
	// takes precedence when both are set.
	Resolved string

	// Integrity is an optional expected SRI-style digest (for example
	// "sha256-<base64>") or a hex SHA-256 digest. When it is set, Download
	// verifies the streamed bytes before returning. Cache.Store always
	// requires a real digest.
	Integrity string
}

// ResolvedURL returns the explicit download URL for the artifact.
func (a Artifact) ResolvedURL() string {
	if strings.TrimSpace(a.URL) != "" {
		return strings.TrimSpace(a.URL)
	}
	return strings.TrimSpace(a.Resolved)
}

func (a Artifact) expectedIntegrity() (Integrity, bool, error) {
	value := strings.TrimSpace(a.Integrity)
	if value == "" || strings.EqualFold(value, UnresolvedIntegrity) {
		return Integrity{}, false, nil
	}
	integ, err := ParseIntegrity(value)
	if err != nil {
		return Integrity{}, false, err
	}
	return integ, true, nil
}

// Registry fetches explicitly resolved artifacts. Implementations must stream
// the response to dst, enforce their own safety limits, and return the SHA-256
// of the bytes written to dst.
type Registry interface {
	Download(ctx context.Context, artifact Artifact, dst io.Writer) (Integrity, error)
}

// HTTPRegistryOptions configures an HTTPRegistry. Zero values select defaults.
type HTTPRegistryOptions struct {
	Client       *http.Client
	MaxBytes     int64
	Timeout      time.Duration
	MaxRedirects int

	// Authorize adds credentials to artifact requests. It is optional; when
	// set, redirects to another origin never carry the credentials.
	Authorize Authorizer

	// RejectCrossHostRedirects turns the default credential-stripping redirect
	// policy into a hard failure for cross-origin redirects. It only has an
	// effect when an Authorizer is configured.
	RejectCrossHostRedirects bool
}

// HTTPRegistry fetches artifacts from explicit HTTP(S) URLs. It is deliberately
// not a registry-discovery client.
type HTTPRegistry struct {
	Client       *http.Client
	MaxBytes     int64
	Timeout      time.Duration
	MaxRedirects int
	Authorize    Authorizer

	// RejectCrossHostRedirects refuses cross-origin redirects instead of
	// stripping credentials and following them.
	RejectCrossHostRedirects bool
}

// NewHTTPRegistry returns an HTTP registry with safe defaults. An optional
// client is used for requests; it is copied before use so the caller's
// redirect policy is never mutated.
func NewHTTPRegistry(clients ...*http.Client) *HTTPRegistry {
	r := &HTTPRegistry{
		MaxBytes:     DefaultMaxArtifactSize,
		Timeout:      DefaultHTTPTimeout,
		MaxRedirects: DefaultMaxRedirects,
	}
	if len(clients) > 0 {
		r.Client = clients[0]
	}
	return r
}

// NewHTTPRegistryWithOptions builds a registry from explicit options.
func NewHTTPRegistryWithOptions(opts HTTPRegistryOptions) *HTTPRegistry {
	r := NewHTTPRegistry(opts.Client)
	if opts.MaxBytes > 0 {
		r.MaxBytes = opts.MaxBytes
	}
	if opts.Timeout > 0 {
		r.Timeout = opts.Timeout
	}
	if opts.MaxRedirects > 0 {
		r.MaxRedirects = opts.MaxRedirects
	}
	r.Authorize = opts.Authorize
	r.RejectCrossHostRedirects = opts.RejectCrossHostRedirects
	return r
}

func (r *HTTPRegistry) maxBytes() int64 {
	if r == nil || r.MaxBytes <= 0 {
		return DefaultMaxArtifactSize
	}
	return r.MaxBytes
}

func (r *HTTPRegistry) timeout() time.Duration {
	if r == nil || r.Timeout <= 0 {
		return DefaultHTTPTimeout
	}
	return r.Timeout
}

func (r *HTTPRegistry) maxRedirects() int {
	if r == nil || r.MaxRedirects <= 0 {
		return DefaultMaxRedirects
	}
	return r.MaxRedirects
}

func (r *HTTPRegistry) authorizer() Authorizer {
	if r == nil {
		return nil
	}
	return r.Authorize
}

func (r *HTTPRegistry) rejectCrossHostRedirects() bool {
	return r != nil && r.RejectCrossHostRedirects
}

func (r *HTTPRegistry) httpClient() *http.Client {
	var base *http.Client
	if r != nil && r.Client != nil {
		base = r.Client
	} else {
		base = http.DefaultClient
	}

	client := *base // shallow copy: transport and cookie jar are shared
	maxRedirects := r.maxRedirects()
	previousCheck := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("%w: stopped after %d redirects", ErrTooManyRedirects, maxRedirects)
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("%w: redirect to unsupported scheme %q", ErrInvalidArtifactURL, scheme)
		}
		if len(via) > 0 {
			previous := via[len(via)-1]
			previousScheme := strings.ToLower(previous.URL.Scheme)
			if previousScheme == "https" && scheme == "http" {
				return fmt.Errorf("%w: refusing HTTPS-to-HTTP downgrade", ErrInvalidArtifactURL)
			}
			if !sameOriginURL(previous.URL, req.URL) {
				if r.rejectCrossHostRedirects() && r.authorizer() != nil {
					return fmt.Errorf("%w: %s -> %s",
						ErrCrossOriginRedirect, previous.URL.Redacted(), req.URL.Redacted())
				}
				// Credentials are scoped to the origin that issued them.
				stripSensitiveRedirectHeaders(req)
			}
		}
		if previousCheck != nil {
			return previousCheck(req, via)
		}
		return nil
	}
	if client.Timeout == 0 {
		client.Timeout = r.timeout()
	}
	return &client
}

// Download fetches artifact from its explicit URL, writes the streamed body to
// dst, and returns the SHA-256 digest of the bytes written. If artifact carries
// a real integrity value, the bytes are also verified before Download returns.
func (r *HTTPRegistry) Download(ctx context.Context, artifact Artifact, dst io.Writer) (Integrity, error) {
	if dst == nil {
		return Integrity{}, ErrNilWriter
	}
	if ctx == nil {
		ctx = context.Background()
	}

	target, err := validateArtifactURL(artifact.ResolvedURL())
	if err != nil {
		return Integrity{}, err
	}

	expected, hasExpected, err := artifact.expectedIntegrity()
	if err != nil {
		return Integrity{}, fmt.Errorf("download %s: %w", target.Redacted(), err)
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Integrity{}, fmt.Errorf("%w: %v", ErrInvalidArtifactURL, err)
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "nilpm-artifact-fetcher/1")
	if err := applyAuthorizer(r.authorizer(), req); err != nil {
		return Integrity{}, fmt.Errorf("download %s: %w", target.Redacted(), err)
	}

	resp, err := r.httpClient().Do(req)
	if err != nil {
		return Integrity{}, downloadError(ctx, target, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return Integrity{}, fmt.Errorf("%w: %s returned HTTP %d %s",
			ErrHTTPStatus, target.Redacted(), resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	maxBytes := r.maxBytes()
	if resp.ContentLength > maxBytes {
		return Integrity{}, fmt.Errorf("%w: %s declares %d bytes (limit %d)",
			ErrArtifactTooLarge, target.Redacted(), resp.ContentLength, maxBytes)
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return Integrity{}, downloadError(ctx, target, err)
	}
	if n > maxBytes {
		return Integrity{}, fmt.Errorf("%w: %s exceeds %d bytes",
			ErrArtifactTooLarge, target.Redacted(), maxBytes)
	}

	sum := h.Sum(nil)
	computed := IntegrityFromHash(sum)
	if hasExpected {
		if err := expected.VerifyHash(sum); err != nil {
			return computed, fmt.Errorf("download %s: %w", target.Redacted(), err)
		}
	}
	return computed, nil
}

// Fetch downloads an artifact into memory. The response is still bounded by
// the registry's MaxBytes limit.
func (r *HTTPRegistry) Fetch(ctx context.Context, artifact Artifact) ([]byte, Integrity, error) {
	var buf bytes.Buffer
	integ, err := r.Download(ctx, artifact, &buf)
	if err != nil {
		return nil, integ, err
	}
	return buf.Bytes(), integ, nil
}

func downloadError(ctx context.Context, target *url.URL, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("download %s: %w", target.Redacted(), ctxErr)
	}
	return fmt.Errorf("download %s: %w", target.Redacted(), err)
}

func validateArtifactURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrInvalidArtifactURL)
	}
	if len(raw) > 8192 {
		return nil, fmt.Errorf("%w: URL is too long", ErrInvalidArtifactURL)
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArtifactURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidArtifactURL, u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidArtifactURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidArtifactURL)
	}
	return u, nil
}

// ValidateArtifactURL reports whether raw is an acceptable explicit artifact
// URL (absolute HTTP or HTTPS, with a host and no embedded credentials).
func ValidateArtifactURL(raw string) error {
	_, err := validateArtifactURL(raw)
	return err
}
