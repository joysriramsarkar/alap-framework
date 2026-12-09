// Package server implements a small, self-hostable, NilPM-compatible registry
// slice. It serves the documented NilPM discovery document, registry index, and
// artifact layout over HTTP using the wire formats from pkg/manager.
//
// Routes:
//
//	GET /.well-known/nilpm.json       discovery
//	GET /index.json                   canonical index
//	GET /index.json.sig               detached signature (404 if unsigned)
//	GET /artifacts/<name>/<ver>.tar.gz artifact bytes
//	POST /api/v1/publish              publish JSON (optional bearer token)
//
// A publish body is JSON of the form:
//
//	{"name":"example","version":"1.2.3","artifact_base64":"<base64 bytes>"}
//
// The server stores artifact bytes opaquely and never extracts or executes
// them. When Config.Token is set, publish requires
// "Authorization: Bearer <token>". When Config.SigningKey is nil the index is
// unsigned, /index.json.sig returns 404, and responses carry
// "X-NilPM-Signed: false".
//
// This is deliberately not a public registry, a new package format, or an
// artifact executor.
package server

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

const (
	// ArtifactPrefix is the URL prefix for published artifacts. For a package
	// named example at version 1.2.3 the artifact path is
	// /artifacts/example/1.2.3.tar.gz.
	ArtifactPrefix = "/artifacts/"

	// DefaultIndexFile is the index filename relative to Config.Root.
	DefaultIndexFile = "index.json"

	// DefaultSignatureFile is the detached signature filename relative to
	// Config.Root.
	DefaultSignatureFile = "index.json.sig"

	// DefaultMaxArtifactBytes bounds one stored artifact when
	// Config.MaxArtifactBytes is unset.
	DefaultMaxArtifactBytes int64 = 32 << 20 // 32 MiB
)

var (
	// ErrInvalidConfig is returned for unsafe or contradictory server
	// configuration.
	ErrInvalidConfig = errors.New("nilpm server: invalid configuration")

	// ErrArtifactNotFound is returned when an artifact is absent from the
	// repository or index.
	ErrArtifactNotFound = errors.New("nilpm server: artifact not found")

	// ErrArtifactTooLarge is returned when an artifact exceeds the configured
	// byte limit.
	ErrArtifactTooLarge = errors.New("nilpm server: artifact exceeds maximum size")

	// ErrBaseURLRequired is returned when an operation needs absolute artifact
	// URLs but no base URL is configured.
	ErrBaseURLRequired = errors.New("nilpm server: base URL is required")
)

// Config configures a Repository and Server.
type Config struct {
	// Root is the directory holding artifacts/ and, by default, index.json.
	// It is required.
	Root string

	// BaseURL is the absolute HTTP(S) origin used in index artifact URLs and
	// discovery. It must not contain a query or fragment. A signed registry
	// requires it. When it is empty, the server derives the origin from each
	// request for unsigned local development only; those request-derived URLs
	// are not stable and cannot be signed.
	BaseURL string

	// Token, when non-empty, is required as "Authorization: Bearer <token>"
	// for POST /api/v1/publish. It is never logged.
	Token string

	// SignKeyID names the Ed25519 key used to sign the index.
	SignKeyID string

	// SigningKey signs the canonical index bytes. When nil, the index is
	// served without a detached signature and the registry explicitly reports
	// itself as unsigned.
	SigningKey ed25519.PrivateKey

	// IndexFile is the index path relative to Root (absolute paths are also
	// accepted). Empty selects DefaultIndexFile. WriteIndex persists here and
	// VerifyArtifact prefers a persisted index; the HTTP index route always
	// renders canonical bytes from the current artifact tree.
	IndexFile string

	// SignatureFile is the detached-signature path relative to Root (absolute
	// paths are also accepted). Empty selects DefaultSignatureFile.
	SignatureFile string

	// MaxArtifactBytes bounds one artifact. Zero selects
	// DefaultMaxArtifactBytes.
	MaxArtifactBytes int64
}

// Repository owns the on-disk artifact tree and builds NilPM indexes from it.
// The on-disk layout is:
//
//	<Root>/artifacts/<name>/<version>.tar.gz
//	<Root>/index.json
//	<Root>/index.json.sig
//
// Scoped names such as @scope/name become one extra directory level.
type Repository struct {
	root string

	baseMu  sync.RWMutex
	baseURL string

	signKeyID     string
	signingKey    ed25519.PrivateKey
	indexFile     string
	signatureFile string
	maxArtifact   int64

	// writeMu serializes index writes and artifact publishes inside this
	// process. File renames keep concurrent readers from observing partial
	// content.
	writeMu sync.Mutex
}

// NewRepository validates cfg and returns a repository rooted at cfg.Root.
// Missing root directories are created. Signing configuration is validated
// eagerly so a server never advertises a signature it cannot produce.
func NewRepository(cfg Config) (*Repository, error) {
	root := strings.TrimSpace(cfg.Root)
	if root == "" {
		return nil, fmt.Errorf("%w: Root is required", ErrInvalidConfig)
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("%w: root: %v", ErrInvalidConfig, err)
	}
	if err := os.MkdirAll(absoluteRoot, 0o755); err != nil {
		return nil, fmt.Errorf("%w: root %s: %v", ErrInvalidConfig, absoluteRoot, err)
	}

	baseURL, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	indexFile := strings.TrimSpace(cfg.IndexFile)
	if indexFile == "" {
		indexFile = DefaultIndexFile
	}
	signatureFile := strings.TrimSpace(cfg.SignatureFile)
	if signatureFile == "" {
		signatureFile = DefaultSignatureFile
	}
	if _, err := resolveConfigPath(absoluteRoot, indexFile); err != nil {
		return nil, fmt.Errorf("%w: IndexFile: %v", ErrInvalidConfig, err)
	}
	if _, err := resolveConfigPath(absoluteRoot, signatureFile); err != nil {
		return nil, fmt.Errorf("%w: SignatureFile: %v", ErrInvalidConfig, err)
	}

	maxArtifact := cfg.MaxArtifactBytes
	if maxArtifact <= 0 {
		maxArtifact = DefaultMaxArtifactBytes
	}

	var signingKey ed25519.PrivateKey
	if cfg.SigningKey != nil {
		if len(cfg.SigningKey) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%w: signing key has %d bytes, want %d",
				ErrInvalidConfig, len(cfg.SigningKey), ed25519.PrivateKeySize)
		}
		if err := manager.ValidateKeyID(strings.TrimSpace(cfg.SignKeyID)); err != nil {
			return nil, fmt.Errorf("%w: SignKeyID: %v", ErrInvalidConfig, err)
		}
		if baseURL == "" {
			return nil, fmt.Errorf("%w: a signed registry requires Config.BaseURL", ErrInvalidConfig)
		}
		signingKey = make(ed25519.PrivateKey, len(cfg.SigningKey))
		copy(signingKey, cfg.SigningKey)
	} else if strings.TrimSpace(cfg.SignKeyID) != "" {
		return nil, fmt.Errorf("%w: SignKeyID is set but SigningKey is nil", ErrInvalidConfig)
	}

	return &Repository{
		root:          absoluteRoot,
		baseURL:       baseURL,
		signKeyID:     strings.TrimSpace(cfg.SignKeyID),
		signingKey:    signingKey,
		indexFile:     indexFile,
		signatureFile: signatureFile,
		maxArtifact:   maxArtifact,
	}, nil
}

// Root returns the absolute repository root.
func (r *Repository) Root() string {
	if r == nil {
		return ""
	}
	return r.root
}

// BaseURL returns the configured base URL, or "" when the server derives one
// per request.
func (r *Repository) BaseURL() string {
	if r == nil {
		return ""
	}
	r.baseMu.RLock()
	defer r.baseMu.RUnlock()
	return r.baseURL
}

// SetBaseURL replaces the configured base URL. It is useful when a test server
// binds an ephemeral port after the repository was created. An empty value is
// only permitted for unsigned repositories.
func (r *Repository) SetBaseURL(raw string) error {
	if r == nil {
		return fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	baseURL, err := normalizeBaseURL(raw)
	if err != nil {
		return err
	}
	if baseURL == "" && r.signingKey != nil {
		return fmt.Errorf("%w: a signed registry requires a base URL", ErrInvalidConfig)
	}
	r.baseMu.Lock()
	r.baseURL = baseURL
	r.baseMu.Unlock()
	return nil
}

// Signed reports whether this repository produces a detached index signature.
func (r *Repository) Signed() bool {
	return r != nil && r.signingKey != nil
}

// MaxArtifactBytes returns the configured per-artifact byte limit.
func (r *Repository) MaxArtifactBytes() int64 {
	if r == nil || r.maxArtifact <= 0 {
		return DefaultMaxArtifactBytes
	}
	return r.maxArtifact
}

// Scan walks <Root>/artifacts and builds an index using the configured base
// URL. Files with unsafe names or versions fail closed instead of being
// silently omitted.
func (r *Repository) Scan() (*manager.Index, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	return r.ScanWithBase(r.BaseURL())
}

// ScanWithBase is Scan with an explicit base URL. It is used by unsigned local
// development servers that derive URLs from each request. baseURL must be an
// absolute HTTP(S) origin.
func (r *Repository) ScanWithBase(baseURL string) (*manager.Index, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	normalized, err := normalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	if normalized == "" {
		return nil, fmt.Errorf("%w: call SetBaseURL or provide ScanWithBase", ErrBaseURLRequired)
	}

	artifactsRoot := filepath.Join(r.root, "artifacts")
	info, err := os.Stat(artifactsRoot)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &manager.Index{FormatVersion: 1, Packages: map[string]map[string]manager.IndexEntry{}}, nil
	case err != nil:
		return nil, fmt.Errorf("nilpm server: stat artifacts root: %w", err)
	case !info.IsDir():
		return nil, fmt.Errorf("nilpm server: %s is not a directory", artifactsRoot)
	}

	index := &manager.Index{
		FormatVersion: 1,
		Packages:      make(map[string]map[string]manager.IndexEntry),
	}

	walkErr := filepath.WalkDir(artifactsRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		// Never follow symlinks: an artifact is a regular file created by
		// PutArtifact, and symlinks could escape the repository root.
		if !entry.Type().IsRegular() {
			return nil
		}

		rel, err := filepath.Rel(artifactsRoot, path)
		if err != nil {
			return fmt.Errorf("artifact %s: %w", path, err)
		}
		relSlash := filepath.ToSlash(rel)
		const suffix = ".tar.gz"
		if !strings.HasSuffix(relSlash, suffix) {
			return nil
		}
		stem := strings.TrimSuffix(relSlash, suffix)
		sep := strings.LastIndexByte(stem, '/')
		if sep <= 0 || sep == len(stem)-1 {
			return fmt.Errorf("nilpm server: artifact %q does not match <name>/<version>.tar.gz", relSlash)
		}
		name, version := stem[:sep], stem[sep+1:]
		if err := manager.ValidatePackageName(name); err != nil {
			return fmt.Errorf("nilpm server: artifact %q: %w", relSlash, err)
		}
		if err := manager.ValidatePackageVersion(version); err != nil {
			return fmt.Errorf("nilpm server: artifact %q: %w", relSlash, err)
		}

		integrity, _, err := hashArtifactFile(path, r.MaxArtifactBytes())
		if err != nil {
			return err
		}
		if index.Packages[name] == nil {
			index.Packages[name] = make(map[string]manager.IndexEntry)
		}
		index.Packages[name][version] = manager.IndexEntry{
			URL:       artifactURL(normalized, name, version),
			Integrity: integrity.String(),
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if err := index.Validate(); err != nil {
		return nil, fmt.Errorf("nilpm server: invalid generated index: %w", err)
	}
	return index, nil
}

// BuildIndex returns the index and its canonical bytes for the configured base
// URL. Canonical bytes are exactly what SignIndex signs and what the HTTP
// server publishes.
func (r *Repository) BuildIndex() (*manager.Index, []byte, error) {
	if r == nil {
		return nil, nil, fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	return r.BuildIndexForBase(r.BaseURL())
}

// BuildIndexForBase is BuildIndex with an explicit base URL.
func (r *Repository) BuildIndexForBase(baseURL string) (*manager.Index, []byte, error) {
	index, err := r.ScanWithBase(baseURL)
	if err != nil {
		return nil, nil, err
	}
	data, err := index.CanonicalBytes()
	if err != nil {
		return nil, nil, err
	}
	return index, data, nil
}

// WriteResult describes a persisted index.
type WriteResult struct {
	IndexPath     string
	SignaturePath string
	Signed        bool
	IndexBytes    int
}

// WriteIndex atomically writes the canonical index and, when a signing key is
// configured, a detached signature in "keyID:base64(signature)" form. An
// unsigned write removes any stale signature file so it cannot be mistaken for
// a signature over the new index.
func (r *Repository) WriteIndex() (WriteResult, error) {
	if r == nil {
		return WriteResult{}, fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	index, data, err := r.BuildIndex()
	if err != nil {
		return WriteResult{}, err
	}
	indexPath, err := resolveConfigPath(r.root, r.indexFile)
	if err != nil {
		return WriteResult{}, fmt.Errorf("%w: IndexFile: %v", ErrInvalidConfig, err)
	}
	signaturePath, err := resolveConfigPath(r.root, r.signatureFile)
	if err != nil {
		return WriteResult{}, fmt.Errorf("%w: SignatureFile: %v", ErrInvalidConfig, err)
	}

	var signature string
	if r.signingKey != nil {
		signature, err = manager.SignIndex(r.signKeyID, r.signingKey, index)
		if err != nil {
			return WriteResult{}, fmt.Errorf("sign index: %w", err)
		}
	}

	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	if err := atomicWriteFile(indexPath, data, 0o644); err != nil {
		return WriteResult{}, fmt.Errorf("write index: %w", err)
	}
	result := WriteResult{
		IndexPath:     indexPath,
		SignaturePath: signaturePath,
		Signed:        r.signingKey != nil,
		IndexBytes:    len(data),
	}
	if r.signingKey != nil {
		if err := atomicWriteFile(signaturePath, []byte(signature+"\n"), 0o644); err != nil {
			return WriteResult{}, fmt.Errorf("write signature: %w", err)
		}
	} else if err := os.Remove(signaturePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return WriteResult{}, fmt.Errorf("remove stale signature: %w", err)
	}
	return result, nil
}

// SignatureForBase returns the detached signature for the canonical index at
// baseURL. The second result is false when the repository is unsigned.
func (r *Repository) SignatureForBase(baseURL string) (string, bool, error) {
	if r == nil {
		return "", false, fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	if r.signingKey == nil {
		return "", false, nil
	}
	index, _, err := r.BuildIndexForBase(baseURL)
	if err != nil {
		return "", true, err
	}
	signature, err := manager.SignIndex(r.signKeyID, r.signingKey, index)
	if err != nil {
		return "", true, fmt.Errorf("sign index: %w", err)
	}
	return signature, true, nil
}

// ArtifactPath returns the safe on-disk path for name@version. Names and
// versions are validated before any path is constructed, and the result is
// re-checked to be inside <Root>/artifacts.
func (r *Repository) ArtifactPath(name, version string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	if err := manager.ValidatePackageName(name); err != nil {
		return "", err
	}
	if err := manager.ValidatePackageVersion(version); err != nil {
		return "", err
	}

	artifactsRoot := filepath.Join(r.root, "artifacts")
	target := filepath.Join(artifactsRoot, filepath.FromSlash(name), version+".tar.gz")
	rel, err := filepath.Rel(artifactsRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("nilpm server: unsafe artifact path for %s@%s", name, version)
	}
	return target, nil
}

// PutArtifact atomically stores opaque artifact bytes at
// <Root>/artifacts/<name>/<version>.tar.gz. The bytes are not extracted,
// inspected, or executed. Names, versions, and the configured size limit are
// enforced before writing.
func (r *Repository) PutArtifact(name, version string, data []byte) error {
	if r == nil {
		return fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	path, err := r.ArtifactPath(name, version)
	if err != nil {
		return err
	}
	if int64(len(data)) > r.MaxArtifactBytes() {
		return fmt.Errorf("%w: %s@%s has %d bytes (limit %d)",
			ErrArtifactTooLarge, name, version, len(data), r.MaxArtifactBytes())
	}

	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("nilpm server: create artifact directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".nilpm-artifact-*.tmp")
	if err != nil {
		return fmt.Errorf("nilpm server: create artifact temp file: %w", err)
	}
	tmpPath := tmp.Name()
	moved := false
	defer func() {
		if !moved {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("nilpm server: write artifact: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("nilpm server: sync artifact: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return fmt.Errorf("nilpm server: chmod artifact: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("nilpm server: close artifact: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows cannot replace an existing file with Rename. This is a
		// best-effort fallback under the in-process write lock.
		if removeErr := os.Remove(path); removeErr == nil {
			err = os.Rename(tmpPath, path)
		}
		if err != nil {
			return fmt.Errorf("nilpm server: publish artifact: %w", err)
		}
	}
	moved = true
	return nil
}

// VerifyArtifact checks the on-disk artifact against the package index. When a
// persisted index exists it is authoritative; otherwise the index is built from
// the current artifact tree (which makes the check a well-formedness check
// rather than a historical integrity check).
func (r *Repository) VerifyArtifact(name, version string) error {
	if r == nil {
		return fmt.Errorf("%w: nil repository", ErrInvalidConfig)
	}
	path, err := r.ArtifactPath(name, version)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(path); statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s@%s", ErrArtifactNotFound, name, version)
		}
		return fmt.Errorf("nilpm server: stat artifact: %w", statErr)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s@%s is not a regular file", ErrArtifactNotFound, name, version)
	}

	index, err := r.indexForVerification()
	if err != nil {
		return err
	}
	versions, ok := index.Packages[name]
	if !ok {
		return fmt.Errorf("%w: %s@%s", ErrArtifactNotFound, name, version)
	}
	entry, ok := versions[version]
	if !ok {
		return fmt.Errorf("%w: %s@%s", ErrArtifactNotFound, name, version)
	}
	if err := manager.VerifyArtifact(path, entry.Integrity); err != nil {
		return fmt.Errorf("nilpm server: %s@%s: %w", name, version, err)
	}
	return nil
}

func (r *Repository) indexForVerification() (*manager.Index, error) {
	indexPath, err := resolveConfigPath(r.root, r.indexFile)
	if err != nil {
		return nil, fmt.Errorf("%w: IndexFile: %v", ErrInvalidConfig, err)
	}
	file, err := os.Open(indexPath)
	if errors.Is(err, fs.ErrNotExist) {
		index, _, buildErr := r.BuildIndex()
		if buildErr != nil {
			return nil, buildErr
		}
		return index, nil
	}
	if err != nil {
		return nil, fmt.Errorf("nilpm server: open index: %w", err)
	}
	defer file.Close()
	index, err := manager.LoadIndex(io.LimitReader(file, manager.DefaultMaxIndexSize))
	if err != nil {
		return nil, fmt.Errorf("nilpm server: load index: %w", err)
	}
	return index, nil
}

// normalizeBaseURL validates an origin URL and removes trailing slashes. An
// empty value is allowed and returned as "". Paths are rejected because the
// server routes live at the origin root.
func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if err := manager.ValidateArtifactURL(raw); err != nil {
		return "", fmt.Errorf("%w: BaseURL: %v", ErrInvalidConfig, err)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: BaseURL: %v", ErrInvalidConfig, err)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: BaseURL must not contain a query or fragment", ErrInvalidConfig)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("%w: BaseURL must be an origin without a path", ErrInvalidConfig)
	}
	return strings.TrimRight(raw, "/"), nil
}

func artifactURL(baseURL, name, version string) string {
	return strings.TrimRight(baseURL, "/") + ArtifactPrefix + name + "/" + version + ".tar.gz"
}

// resolveConfigPath resolves a configured index/signature path against root.
// Relative paths must not escape root; absolute paths are an explicit operator
// choice and are used as given.
func resolveConfigPath(root, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("empty path")
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value), nil
	}
	target := filepath.Join(root, filepath.FromSlash(value))
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the repository root", value)
	}
	return target, nil
}

func hashArtifactFile(path string, maxBytes int64) (manager.Integrity, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return manager.Integrity{}, 0, fmt.Errorf("nilpm server: open artifact %s: %w", path, err)
	}
	defer file.Close()

	if maxBytes > 0 {
		info, err := file.Stat()
		if err != nil {
			return manager.Integrity{}, 0, fmt.Errorf("nilpm server: stat artifact %s: %w", path, err)
		}
		if info.Size() > maxBytes {
			return manager.Integrity{}, 0, fmt.Errorf("%w: %s has %d bytes (limit %d)",
				ErrArtifactTooLarge, path, info.Size(), maxBytes)
		}
	}

	var reader io.Reader = file
	if maxBytes > 0 {
		reader = io.LimitReader(file, maxBytes+1)
	}
	integrity, size, err := manager.SumSHA256(reader)
	if err != nil {
		return manager.Integrity{}, size, fmt.Errorf("nilpm server: hash artifact %s: %w", path, err)
	}
	if maxBytes > 0 && size > maxBytes {
		return manager.Integrity{}, size, fmt.Errorf("%w: %s exceeds %d bytes", ErrArtifactTooLarge, path, maxBytes)
	}
	return integrity, size, nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".nilpm-write-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	moved := false
	defer func() {
		if !moved {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if removeErr := os.Remove(path); removeErr == nil {
			err = os.Rename(tmpPath, path)
		}
		if err != nil {
			return err
		}
	}
	moved = true
	return nil
}
