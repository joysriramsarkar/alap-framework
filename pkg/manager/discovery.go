package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	// DiscoveryPath is appended to an explicitly supplied registry base URL.
	// NilPM has no default public registry and never guesses one.
	DiscoveryPath = "/.well-known/nilpm.json"

	// DefaultMaxDiscoverySize bounds a discovery document. It is intentionally
	// small: the document only points at an index.
	DefaultMaxDiscoverySize int64 = 64 << 10 // 64 KiB
)

var (
	// ErrInvalidDiscovery is returned for malformed discovery documents,
	// missing or unsafe index URLs, and discovery policy violations.
	ErrInvalidDiscovery = errors.New("nilpm: invalid registry discovery document")

	// ErrDiscoveryTooLarge is returned when a discovery document exceeds the
	// configured size limit.
	ErrDiscoveryTooLarge = errors.New("nilpm: registry discovery document exceeds maximum size")

	// ErrCrossOriginDiscovery is returned when a discovery document points at
	// an index on a different origin and AllowCrossOrigin is false.
	ErrCrossOriginDiscovery = errors.New("nilpm: registry discovery index is cross-origin")
)

// Discovery is the NilPM discovery document served at
// /.well-known/nilpm.json:
//
//	{
//	  "formatVersion": 1,
//	  "index": "https://registry.example.com/index.json"
//	}
//
// Discovery is explicit opt-in. Callers supply a base URL; NilPM does not ship
// or assume a hosted public registry.
type Discovery struct {
	FormatVersion int    `json:"formatVersion,omitempty"`
	Index         string `json:"index"`
}

// Validate checks the discovery format version and requires an absolute HTTP(S)
// index URL without embedded credentials.
func (d *Discovery) Validate() error {
	if d == nil {
		return fmt.Errorf("%w: nil document", ErrInvalidDiscovery)
	}
	if d.FormatVersion == 0 {
		d.FormatVersion = 1
	}
	if d.FormatVersion != 1 {
		return fmt.Errorf("%w: unsupported formatVersion %d", ErrInvalidDiscovery, d.FormatVersion)
	}

	raw := strings.TrimSpace(d.Index)
	if raw == "" {
		return fmt.Errorf("%w: missing index URL", ErrInvalidDiscovery)
	}
	if _, err := validateArtifactURL(raw); err != nil {
		return fmt.Errorf("%w: index URL: %v", ErrInvalidDiscovery, err)
	}
	d.Index = raw
	return nil
}

// DiscoveryResult is a validated discovery document together with the concrete
// URLs that were used.
type DiscoveryResult struct {
	Discovery Discovery

	// DiscoveryURL is the effective URL that served the document, after any
	// redirects.
	DiscoveryURL string

	// IndexURL is the validated absolute index URL from the document.
	IndexURL string

	// CrossOriginRedirect is true when fetching the discovery document itself
	// crossed an origin boundary. Credentials are stripped on that redirect
	// and are deliberately not re-applied to the discovered index.
	CrossOriginRedirect bool
}

// FetchDiscovery fetches and validates <baseURL>/.well-known/nilpm.json with
// default HTTP settings (no authentication). Discovery must be explicitly
// requested; there is no implicit public registry.
func FetchDiscovery(ctx context.Context, baseURL string) (*DiscoveryResult, error) {
	return NewHTTPIndexRegistry().FetchDiscovery(ctx, baseURL)
}

// FetchDiscovery fetches and validates <baseURL>/.well-known/nilpm.json using
// this registry's client, timeout, size limit, and Authorizer. The discovered
// index must be same-origin as the discovery document unless AllowCrossOrigin
// is set.
func (r *HTTPIndexRegistry) FetchDiscovery(ctx context.Context, baseURL string) (*DiscoveryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	discoveryURL, err := buildDiscoveryURL(baseURL)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDiscovery, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nilpm-discovery/1")
	if err := applyAuthorizer(r.authorizer(), req); err != nil {
		return nil, fmt.Errorf("discover registry %s: %w", discoveryURL.Redacted(), err)
	}

	resp, err := r.httpClient().Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("discover registry %s: %w", discoveryURL.Redacted(), ctxErr)
		}
		return nil, fmt.Errorf("discover registry %s: %w", discoveryURL.Redacted(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: %s returned HTTP %d %s",
			ErrHTTPStatus, discoveryURL.Redacted(), resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	maxBytes := r.maxDiscoveryBytes()
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: %s declares %d bytes (limit %d)",
			ErrDiscoveryTooLarge, discoveryURL.Redacted(), resp.ContentLength, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("discover registry %s: %w", discoveryURL.Redacted(), ctxErr)
		}
		return nil, fmt.Errorf("discover registry %s: %w", discoveryURL.Redacted(), err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes",
			ErrDiscoveryTooLarge, discoveryURL.Redacted(), maxBytes)
	}

	document, err := parseDiscoveryDocument(data)
	if err != nil {
		return nil, err
	}

	indexURL, err := url.Parse(document.Index)
	if err != nil {
		return nil, fmt.Errorf("%w: index URL: %v", ErrInvalidDiscovery, err)
	}

	// Validate same-origin against the URL that actually served the document,
	// which may differ after a redirect. This also records whether credentials
	// must remain suppressed for the index fetch.
	effectiveURL := discoveryURL
	crossOriginRedirect := false
	if resp.Request != nil && resp.Request.URL != nil {
		effectiveURL = resp.Request.URL
		crossOriginRedirect = !sameOriginURL(discoveryURL, effectiveURL)
	}
	if !r.AllowCrossOrigin && !sameOriginURL(effectiveURL, indexURL) {
		return nil, fmt.Errorf("%w: %w: %s is not same-origin with %s",
			ErrInvalidDiscovery, ErrCrossOriginDiscovery, indexURL.Redacted(), effectiveURL.Redacted())
	}

	return &DiscoveryResult{
		Discovery:           *document,
		DiscoveryURL:        effectiveURL.String(),
		IndexURL:            indexURL.String(),
		CrossOriginRedirect: crossOriginRedirect,
	}, nil
}

// DiscoverIndex performs explicit discovery and then fetches and parses the
// discovered index. It returns the parsed index and the resolved index URL.
//
// Credentials are applied to the discovery request and to a same-origin index
// request. They are never forwarded to a cross-origin index host, even when
// AllowCrossOrigin permits following the document there.
func (r *HTTPIndexRegistry) DiscoverIndex(ctx context.Context, baseURL string) (*Index, string, error) {
	result, err := r.FetchDiscovery(ctx, baseURL)
	if err != nil {
		return nil, "", err
	}

	discoveryURL, err := url.Parse(result.DiscoveryURL)
	if err != nil {
		return nil, "", fmt.Errorf("%w: discovery URL: %v", ErrInvalidDiscovery, err)
	}
	indexURL, err := url.Parse(result.IndexURL)
	if err != nil {
		return nil, "", fmt.Errorf("%w: index URL: %v", ErrInvalidDiscovery, err)
	}

	auth := r.authorizer()
	if auth != nil && (result.CrossOriginRedirect || !sameOriginURL(discoveryURL, indexURL)) {
		auth = nil
	}
	data, err := r.fetchIndexBytesWithAuthorizer(ctx, result.IndexURL, auth)
	if err != nil {
		return nil, "", err
	}
	index, err := LoadIndex(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	return index, result.IndexURL, nil
}

func (r *HTTPIndexRegistry) maxDiscoveryBytes() int64 {
	if r == nil || r.MaxDiscoveryBytes <= 0 {
		return DefaultMaxDiscoverySize
	}
	return r.MaxDiscoveryBytes
}

func buildDiscoveryURL(baseURL string) (*url.URL, error) {
	base, err := validateArtifactURL(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, fmt.Errorf("%w: base URL: %v", ErrInvalidDiscovery, err)
	}
	if base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("%w: base URL must not contain a query or fragment", ErrInvalidDiscovery)
	}
	discovery := *base
	discovery.Path = strings.TrimRight(discovery.Path, "/") + DiscoveryPath
	discovery.RawPath = ""
	return &discovery, nil
}

func parseDiscoveryDocument(data []byte) (*Discovery, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var document Discovery
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDiscovery, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%w: trailing JSON value", ErrInvalidDiscovery)
		}
		return nil, fmt.Errorf("%w: trailing data: %v", ErrInvalidDiscovery, err)
	}
	if err := document.Validate(); err != nil {
		return nil, err
	}
	return &document, nil
}
