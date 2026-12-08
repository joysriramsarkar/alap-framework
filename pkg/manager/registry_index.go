package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultMaxIndexSize bounds a registry index document. Indices are small
	// metadata documents; artifacts have their own, larger limit.
	DefaultMaxIndexSize int64 = 16 << 20 // 16 MiB

	// DefaultIndexHTTPTimeout bounds one index fetch when the caller's context
	// has no shorter deadline.
	DefaultIndexHTTPTimeout = 30 * time.Second

	// DefaultIndexMaxRedirects is the maximum redirect chain for an index fetch.
	DefaultIndexMaxRedirects = 10
)

var (
	// ErrInvalidIndex is returned for malformed registry index documents.
	ErrInvalidIndex = errors.New("nilpm: invalid registry index")

	// ErrIndexTooLarge is returned when an index exceeds the configured limit.
	ErrIndexTooLarge = errors.New("nilpm: registry index exceeds maximum size")

	// ErrInvalidIndexURL is returned for missing, relative, non-HTTP(S), or
	// otherwise unsafe index URLs.
	ErrInvalidIndexURL = errors.New("nilpm: invalid registry index URL")

	// ErrPackageNotFound is returned when a package is absent from an index.
	ErrPackageNotFound = errors.New("nilpm: package not found in index")

	// ErrDependencyConflict is returned when the same package is required under
	// constraints that no single version can satisfy.
	ErrDependencyConflict = errors.New("nilpm: dependency conflict")

	// ErrDependencyCycle is returned when the resolved dependency graph
	// contains a cycle.
	ErrDependencyCycle = errors.New("nilpm: dependency cycle")
)

// Index is NilPM's documented registry index format. It maps package names to
// available versions and their resolved artifact metadata:
//
//	{
//	  "formatVersion": 1,
//	  "packages": {
//	    "example": {
//	      "1.2.3": {
//	        "url": "https://registry.example.com/example-1.2.3.tar.gz",
//	        "integrity": "sha256-<base64>",
//	        "dependencies": {"helper": "^1.0.0"}
//	      }
//	    }
//	  }
//	}
//
// "resolved" is accepted as an alias for "url" so the index can reuse lockfile
// terminology. "yanked" marks a release that resolution must not select. The
// index deliberately contains no authentication or private-registry
// discovery fields: callers supply an explicit index URL and HTTP client.
type Index struct {
	FormatVersion int                              `json:"formatVersion,omitempty"`
	Packages      map[string]map[string]IndexEntry `json:"packages"`
}

// IndexEntry describes one published package version.
type IndexEntry struct {
	// URL is the explicit HTTP(S) artifact address.
	URL string `json:"url,omitempty"`

	// Resolved is an alias for URL, matching the lockfile field name.
	Resolved string `json:"resolved,omitempty"`

	// Integrity is an optional SRI-style SHA-256 digest. When empty, the
	// artifact still downloads but has no integrity guarantee.
	Integrity string `json:"integrity,omitempty"`

	// Dependencies maps dependency package names to version constraints.
	Dependencies map[string]string `json:"dependencies,omitempty"`

	// Yanked marks a release that resolution must skip.
	Yanked bool `json:"yanked,omitempty"`
}

// DownloadURL returns the explicit artifact URL for this entry.
func (e IndexEntry) DownloadURL() string {
	if strings.TrimSpace(e.URL) != "" {
		return strings.TrimSpace(e.URL)
	}
	return strings.TrimSpace(e.Resolved)
}

// Artifact builds the Artifact descriptor for name@version.
func (e IndexEntry) Artifact(name, version string) Artifact {
	return Artifact{
		Name:      name,
		Version:   version,
		URL:       e.DownloadURL(),
		Integrity: e.Integrity,
	}
}

// LoadIndex parses and validates an index from r. The reader is bounded by
// DefaultMaxIndexSize.
func LoadIndex(r io.Reader) (*Index, error) {
	return LoadIndexLimited(r, DefaultMaxIndexSize)
}

// LoadIndexLimited parses and validates an index with an explicit byte limit.
func LoadIndexLimited(r io.Reader, maxBytes int64) (*Index, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidIndex)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxIndexSize
	}

	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read: %v", ErrInvalidIndex, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: limit %d bytes", ErrIndexTooLarge, maxBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	var index Index
	if err := decoder.Decode(&index); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIndex, err)
	}
	// Reject trailing non-whitespace data so signed bytes cannot be extended
	// with a second document.
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%w: trailing JSON value", ErrInvalidIndex)
		}
		return nil, fmt.Errorf("%w: trailing data: %v", ErrInvalidIndex, err)
	}

	if err := index.Validate(); err != nil {
		return nil, err
	}
	return &index, nil
}

// Validate checks the index structure, package names, versions, URLs,
// integrity digests, and dependency constraints. It fails closed: no malformed
// entry is ignored.
func (idx *Index) Validate() error {
	if idx == nil {
		return fmt.Errorf("%w: nil index", ErrInvalidIndex)
	}
	if idx.FormatVersion == 0 {
		idx.FormatVersion = 1
	}
	if idx.FormatVersion != 1 {
		return fmt.Errorf("%w: unsupported formatVersion %d", ErrInvalidIndex, idx.FormatVersion)
	}
	if idx.Packages == nil {
		return fmt.Errorf("%w: missing packages object", ErrInvalidIndex)
	}

	names := make([]string, 0, len(idx.Packages))
	for name := range idx.Packages {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []error
	for _, name := range names {
		if err := ValidatePackageName(name); err != nil {
			errs = append(errs, fmt.Errorf("package %q: %w", name, err))
			continue
		}
		versions := idx.Packages[name]
		if len(versions) == 0 {
			errs = append(errs, fmt.Errorf("package %q: no versions", name))
			continue
		}
		for rawVersion, entry := range versions {
			prefix := fmt.Sprintf("package %q version %q", name, rawVersion)
			if _, err := ParseVersion(rawVersion); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", prefix, err))
				continue
			}
			if strings.TrimSpace(entry.DownloadURL()) == "" {
				errs = append(errs, fmt.Errorf("%s: missing url/resolved", prefix))
			} else if err := ValidateArtifactURL(entry.DownloadURL()); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", prefix, err))
			}
			if strings.TrimSpace(entry.Integrity) != "" {
				if _, err := ParseIntegrity(entry.Integrity); err != nil {
					errs = append(errs, fmt.Errorf("%s: integrity: %w", prefix, err))
				}
			}
			for depName, constraint := range entry.Dependencies {
				if err := ValidatePackageName(depName); err != nil {
					errs = append(errs, fmt.Errorf("%s dependency %q: %w", prefix, depName, err))
					continue
				}
				if _, err := ParseConstraint(constraint); err != nil {
					errs = append(errs, fmt.Errorf("%s dependency %q: %w", prefix, depName, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// CanonicalBytes renders the index as compact JSON with deterministically
// sorted object keys. These are the bytes a publisher should sign and a client
// should verify. Note that a client which fetches raw index bytes can also
// verify those bytes directly; canonicalization is for locally constructed
// indices and for signers.
func (idx *Index) CanonicalBytes() ([]byte, error) {
	if err := idx.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(idx)
}

// ResolvedPackage is one selected package version.
type ResolvedPackage struct {
	Name    string
	Version string
	Entry   IndexEntry
}

// Resolution is the deterministic result of ResolveGraph.
type Resolution struct {
	// Packages is keyed by package name. Names() returns a sorted view.
	Packages map[string]ResolvedPackage
}

// Names returns all resolved package names in sorted order.
func (r *Resolution) Names() []string {
	if r == nil {
		return nil
	}
	names := make([]string, 0, len(r.Packages))
	for name := range r.Packages {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SortedPackages returns resolved packages ordered by name.
func (r *Resolution) SortedPackages() []ResolvedPackage {
	if r == nil {
		return nil
	}
	names := r.Names()
	out := make([]ResolvedPackage, 0, len(names))
	for _, name := range names {
		out = append(out, r.Packages[name])
	}
	return out
}

type indexedVersion struct {
	raw     string
	version Version
	entry   IndexEntry
}

func (idx *Index) sortedVersions(name string) ([]indexedVersion, error) {
	if idx == nil {
		return nil, fmt.Errorf("%w: nil index", ErrInvalidIndex)
	}
	versions, ok := idx.Packages[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrPackageNotFound, name)
	}
	out := make([]indexedVersion, 0, len(versions))
	for raw, entry := range versions {
		version, err := ParseVersion(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: package %q version %q: %v", ErrInvalidIndex, name, raw, err)
		}
		out = append(out, indexedVersion{raw: raw, version: version, entry: entry})
	}
	sort.SliceStable(out, func(i, j int) bool {
		cmp := out[i].version.Compare(out[j].version)
		if cmp != 0 {
			return cmp < 0
		}
		return out[i].raw < out[j].raw
	})
	return out, nil
}

// Resolve selects the highest non-yanked version of name that satisfies
// constraint. The constraint is parsed strictly.
func (idx *Index) Resolve(name, constraint string) (ResolvedPackage, error) {
	if err := ValidatePackageName(name); err != nil {
		return ResolvedPackage{}, err
	}
	parsed, err := ParseConstraint(constraint)
	if err != nil {
		return ResolvedPackage{}, err
	}
	versions, err := idx.sortedVersions(name)
	if err != nil {
		return ResolvedPackage{}, err
	}
	var best *indexedVersion
	for i := range versions {
		candidate := &versions[i]
		if candidate.entry.Yanked {
			continue
		}
		if !parsed.Matches(candidate.version) {
			continue
		}
		if best == nil {
			best = candidate
			continue
		}
		cmp := compareVersionForSelection(candidate.version, best.version)
		if cmp > 0 || (cmp == 0 && candidate.raw < best.raw) {
			best = candidate
		}
	}
	if best != nil {
		return ResolvedPackage{
			Name:    name,
			Version: best.raw,
			Entry:   best.entry,
		}, nil
	}
	return ResolvedPackage{}, fmt.Errorf("%w: %s@%s", ErrNoMatchingVersion, name, constraint)
}

type rootRequirement struct {
	name       string
	constraint Constraint
}

const (
	maxResolveRounds     = 256
	rootConstraintSource = "\x00root"
)

// ResolveGraph resolves a root requirement set (package name -> constraint),
// including transitive dependencies. It selects the highest version satisfying
// all constraints accumulated for a package, returns ErrDependencyConflict when
// constraints cannot be jointly satisfied, and returns ErrDependencyCycle when
// the resulting graph contains a cycle. Output is deterministic: worklists are
// processed in sorted order and Resolution.Names/SortedPackages are sorted.
func (idx *Index) ResolveGraph(requirements map[string]string) (*Resolution, error) {
	if idx == nil {
		return nil, fmt.Errorf("%w: nil index", ErrInvalidIndex)
	}

	roots := make([]rootRequirement, 0, len(requirements))
	for name, raw := range requirements {
		if err := ValidatePackageName(name); err != nil {
			return nil, err
		}
		constraint, err := ParseConstraint(raw)
		if err != nil {
			return nil, fmt.Errorf("root %s: %w", name, err)
		}
		roots = append(roots, rootRequirement{name: name, constraint: constraint})
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].name < roots[j].name })

	selected := map[string]ResolvedPackage{}
	for round := 0; round < maxResolveRounds; round++ {
		next, err := idx.resolveRound(roots)
		if err != nil {
			return nil, err
		}
		if selectionsEqual(selected, next) {
			if err := detectDependencyCycle(next); err != nil {
				return nil, err
			}
			return &Resolution{Packages: next}, nil
		}
		selected = next
	}
	return nil, fmt.Errorf("%w: resolver did not converge", ErrDependencyConflict)
}

// resolveRound performs one deterministic fixed-point pass. Dependency edges
// are removed when the source package changes version, so an old version's
// constraints never leak into the new selection.
func (idx *Index) resolveRound(roots []rootRequirement) (map[string]ResolvedPackage, error) {
	incoming := make(map[string]map[string]Constraint)
	outgoing := make(map[string]map[string]Constraint)
	selected := make(map[string]ResolvedPackage)

	queue := newStringSet()
	for _, root := range roots {
		addIncoming(incoming, root.name, rootConstraintSource, root.constraint)
		queue.add(root.name)
	}

	for {
		name, ok := queue.pop()
		if !ok {
			break
		}

		constraints := sortedConstraints(incoming[name])
		if len(constraints) == 0 {
			// The package became unreachable. Drop its selection and edges.
			if _, exists := selected[name]; exists {
				removeOutgoing(incoming, outgoing, queue, name)
				delete(selected, name)
			}
			continue
		}

		resolved, err := idx.selectAll(name, constraints)
		if err != nil {
			return nil, err
		}

		previous, hadPrevious := selected[name]
		if hadPrevious && previous.Version == resolved.Version {
			continue
		}

		removeOutgoing(incoming, outgoing, queue, name)
		selected[name] = resolved

		deps := make(map[string]Constraint, len(resolved.Entry.Dependencies))
		depNames := make([]string, 0, len(resolved.Entry.Dependencies))
		for depName := range resolved.Entry.Dependencies {
			depNames = append(depNames, depName)
		}
		sort.Strings(depNames)
		for _, depName := range depNames {
			rawConstraint := resolved.Entry.Dependencies[depName]
			if err := ValidatePackageName(depName); err != nil {
				return nil, fmt.Errorf("%s@%s dependency: %w", name, resolved.Version, err)
			}
			constraint, err := ParseConstraint(rawConstraint)
			if err != nil {
				return nil, fmt.Errorf("%s@%s dependency %s: %w", name, resolved.Version, depName, err)
			}
			deps[depName] = constraint
			addIncoming(incoming, depName, name, constraint)
			queue.add(depName)
		}
		outgoing[name] = deps
	}

	return selected, nil
}

func (idx *Index) selectAll(name string, constraints []Constraint) (ResolvedPackage, error) {
	versions, err := idx.sortedVersions(name)
	if err != nil {
		return ResolvedPackage{}, err
	}
	var best *indexedVersion
	for i := range versions {
		candidate := &versions[i]
		if candidate.entry.Yanked {
			continue
		}
		matchesAll := true
		for _, constraint := range constraints {
			if !constraint.Matches(candidate.version) {
				matchesAll = false
				break
			}
		}
		if !matchesAll {
			continue
		}
		if best == nil {
			best = candidate
			continue
		}
		cmp := compareVersionForSelection(candidate.version, best.version)
		if cmp > 0 || (cmp == 0 && candidate.raw < best.raw) {
			best = candidate
		}
	}
	if best != nil {
		return ResolvedPackage{Name: name, Version: best.raw, Entry: best.entry}, nil
	}

	if len(constraints) == 1 {
		return ResolvedPackage{}, fmt.Errorf("%w: %s@%s", ErrNoMatchingVersion, name, constraints[0].String())
	}
	parts := make([]string, 0, len(constraints))
	for _, constraint := range constraints {
		parts = append(parts, constraint.String())
	}
	sort.Strings(parts)
	return ResolvedPackage{}, fmt.Errorf("%w: %s cannot satisfy %s",
		ErrDependencyConflict, name, strings.Join(parts, " and "))
}

func addIncoming(incoming map[string]map[string]Constraint, target, source string, constraint Constraint) {
	if incoming[target] == nil {
		incoming[target] = make(map[string]Constraint)
	}
	incoming[target][source] = constraint
}

func removeOutgoing(
	incoming map[string]map[string]Constraint,
	outgoing map[string]map[string]Constraint,
	queue *stringSet,
	name string,
) {
	deps := outgoing[name]
	for depName := range deps {
		if sources := incoming[depName]; sources != nil {
			delete(sources, name)
			if len(sources) == 0 {
				delete(incoming, depName)
			}
		}
		queue.add(depName)
	}
	delete(outgoing, name)
}

func sortedConstraints(sources map[string]Constraint) []Constraint {
	if len(sources) == 0 {
		return nil
	}
	keys := make([]string, 0, len(sources))
	for source := range sources {
		keys = append(keys, source)
	}
	sort.Strings(keys)
	out := make([]Constraint, 0, len(keys))
	for _, key := range keys {
		out = append(out, sources[key])
	}
	return out
}

func selectionsEqual(a, b map[string]ResolvedPackage) bool {
	if len(a) != len(b) {
		return false
	}
	for name, pkg := range a {
		other, ok := b[name]
		if !ok || other.Version != pkg.Version {
			return false
		}
	}
	return true
}

func detectDependencyCycle(selected map[string]ResolvedPackage) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(selected))
	stack := make([]string, 0, len(selected))

	var visit func(string) error
	visit = func(name string) error {
		state[name] = visiting
		stack = append(stack, name)

		deps := selected[name].Entry.Dependencies
		depNames := make([]string, 0, len(deps))
		for depName := range deps {
			depNames = append(depNames, depName)
		}
		sort.Strings(depNames)

		for _, depName := range depNames {
			if _, resolved := selected[depName]; !resolved {
				continue
			}
			switch state[depName] {
			case visiting:
				start := 0
				for i, item := range stack {
					if item == depName {
						start = i
						break
					}
				}
				cycle := append([]string(nil), stack[start:]...)
				cycle = append(cycle, depName)
				return fmt.Errorf("%w: %s", ErrDependencyCycle, strings.Join(cycle, " -> "))
			case unvisited:
				if err := visit(depName); err != nil {
					return err
				}
			}
		}

		stack = stack[:len(stack)-1]
		state[name] = visited
		return nil
	}

	names := make([]string, 0, len(selected))
	for name := range selected {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if state[name] == unvisited {
			if err := visit(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// stringSet is a deterministic FIFO-with-sorted-order worklist. Pop always
// returns the lexicographically smallest pending item.
type stringSet struct {
	items map[string]struct{}
}

func newStringSet() *stringSet {
	return &stringSet{items: make(map[string]struct{})}
}

func (s *stringSet) add(item string) {
	s.items[item] = struct{}{}
}

func (s *stringSet) pop() (string, bool) {
	if len(s.items) == 0 {
		return "", false
	}
	best := ""
	first := true
	for item := range s.items {
		if first || item < best {
			best = item
			first = false
		}
	}
	delete(s.items, best)
	return best, true
}

// IndexRegistry fetches a registry index from an explicit URL.
type IndexRegistry interface {
	FetchIndex(ctx context.Context, url string) (*Index, error)
}

// HTTPIndexOptions configures an HTTPIndexRegistry. Zero values select
// defaults.
type HTTPIndexOptions struct {
	Client       *http.Client
	MaxBytes     int64
	Timeout      time.Duration
	MaxRedirects int

	// Authorize adds credentials to discovery and index requests. Redirects to
	// another origin never carry those credentials.
	Authorize Authorizer

	// RejectCrossHostRedirects refuses cross-origin redirects instead of
	// stripping credentials and following them.
	RejectCrossHostRedirects bool

	// MaxDiscoveryBytes bounds a /.well-known/nilpm.json document.
	MaxDiscoveryBytes int64

	// AllowCrossOrigin permits a discovery document to point at an index on a
	// different origin. Credentials are still never forwarded to that origin.
	AllowCrossOrigin bool
}

// HTTPIndexRegistry fetches registry index documents over HTTP(S). Discovery is
// explicitly opt-in through FetchDiscovery/DiscoverIndex; it never invents or
// assumes a public registry URL.
type HTTPIndexRegistry struct {
	Client       *http.Client
	MaxBytes     int64
	Timeout      time.Duration
	MaxRedirects int
	Authorize    Authorizer

	// RejectCrossHostRedirects refuses cross-origin redirects instead of
	// stripping credentials and following them.
	RejectCrossHostRedirects bool

	// MaxDiscoveryBytes bounds a discovery document.
	MaxDiscoveryBytes int64

	// AllowCrossOrigin permits a discovered index URL on another origin.
	AllowCrossOrigin bool
}

// NewHTTPIndexRegistry returns an index registry with safe defaults.
func NewHTTPIndexRegistry(clients ...*http.Client) *HTTPIndexRegistry {
	r := &HTTPIndexRegistry{
		MaxBytes:     DefaultMaxIndexSize,
		Timeout:      DefaultIndexHTTPTimeout,
		MaxRedirects: DefaultIndexMaxRedirects,
	}
	if len(clients) > 0 {
		r.Client = clients[0]
	}
	return r
}

// NewHTTPIndexRegistryWithOptions builds a registry from explicit options.
func NewHTTPIndexRegistryWithOptions(opts HTTPIndexOptions) *HTTPIndexRegistry {
	r := NewHTTPIndexRegistry(opts.Client)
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
	if opts.MaxDiscoveryBytes > 0 {
		r.MaxDiscoveryBytes = opts.MaxDiscoveryBytes
	}
	r.AllowCrossOrigin = opts.AllowCrossOrigin
	return r
}

func (r *HTTPIndexRegistry) maxBytes() int64 {
	if r == nil || r.MaxBytes <= 0 {
		return DefaultMaxIndexSize
	}
	return r.MaxBytes
}

func (r *HTTPIndexRegistry) timeout() time.Duration {
	if r == nil || r.Timeout <= 0 {
		return DefaultIndexHTTPTimeout
	}
	return r.Timeout
}

func (r *HTTPIndexRegistry) maxRedirects() int {
	if r == nil || r.MaxRedirects <= 0 {
		return DefaultIndexMaxRedirects
	}
	return r.MaxRedirects
}

func (r *HTTPIndexRegistry) authorizer() Authorizer {
	if r == nil {
		return nil
	}
	return r.Authorize
}

func (r *HTTPIndexRegistry) rejectCrossHostRedirects() bool {
	return r != nil && r.RejectCrossHostRedirects
}

func (r *HTTPIndexRegistry) httpClient() *http.Client {
	var base *http.Client
	if r != nil && r.Client != nil {
		base = r.Client
	} else {
		base = http.DefaultClient
	}

	client := *base
	maxRedirects := r.maxRedirects()
	previousCheck := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("%w: stopped after %d redirects", ErrTooManyRedirects, maxRedirects)
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("%w: redirect to unsupported scheme %q", ErrInvalidIndexURL, scheme)
		}
		if len(via) > 0 {
			previous := via[len(via)-1]
			if strings.EqualFold(previous.URL.Scheme, "https") && scheme == "http" {
				return fmt.Errorf("%w: refusing HTTPS-to-HTTP downgrade", ErrInvalidIndexURL)
			}
			if !sameOriginURL(previous.URL, req.URL) {
				if r.rejectCrossHostRedirects() && r.authorizer() != nil {
					return fmt.Errorf("%w: %s -> %s",
						ErrCrossOriginRedirect, previous.URL.Redacted(), req.URL.Redacted())
				}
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

// FetchIndexBytes fetches the raw index document. Callers that verify detached
// signatures should use this and verify the exact returned bytes before calling
// LoadIndex.
func (r *HTTPIndexRegistry) FetchIndexBytes(ctx context.Context, rawURL string) ([]byte, error) {
	return r.fetchIndexBytesWithAuthorizer(ctx, rawURL, r.authorizer())
}

// fetchIndexBytesWithAuthorizer fetches index bytes using an explicit
// authorizer. Discovery uses it to avoid forwarding credentials to a
// cross-origin index host.
func (r *HTTPIndexRegistry) fetchIndexBytesWithAuthorizer(ctx context.Context, rawURL string, auth Authorizer) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target, err := validateArtifactURL(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIndexURL, err)
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIndexURL, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nilpm-index-fetcher/1")
	if err := applyAuthorizer(auth, req); err != nil {
		return nil, fmt.Errorf("fetch index %s: %w", target.Redacted(), err)
	}

	resp, err := r.httpClient().Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("fetch index %s: %w", target.Redacted(), ctxErr)
		}
		return nil, fmt.Errorf("fetch index %s: %w", target.Redacted(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: %s returned HTTP %d %s",
			ErrHTTPStatus, target.Redacted(), resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	maxBytes := r.maxBytes()
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: %s declares %d bytes (limit %d)",
			ErrIndexTooLarge, target.Redacted(), resp.ContentLength, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("fetch index %s: %w", target.Redacted(), ctxErr)
		}
		return nil, fmt.Errorf("fetch index %s: %w", target.Redacted(), err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrIndexTooLarge, target.Redacted(), maxBytes)
	}
	return data, nil
}

// FetchIndex downloads and parses an index from an explicit URL. Size, status,
// redirect, and timeout limits are enforced before parsing.
func (r *HTTPIndexRegistry) FetchIndex(ctx context.Context, url string) (*Index, error) {
	data, err := r.FetchIndexBytes(ctx, url)
	if err != nil {
		return nil, err
	}
	return LoadIndex(bytes.NewReader(data))
}
