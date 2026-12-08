package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// ErrUnsafePackageName is returned when a package name could escape or
	// confuse the artifact cache layout.
	ErrUnsafePackageName = errors.New("nilpm: unsafe package name")

	// ErrUnsafeVersion is returned when a version could escape the cache
	// layout.
	ErrUnsafeVersion = errors.New("nilpm: unsafe package version")

	// ErrUnsafeCachePath is returned when a computed cache path would fall
	// outside the cache root.
	ErrUnsafeCachePath = errors.New("nilpm: unsafe cache path")

	// ErrNilRegistry is returned when a cache operation has no registry.
	ErrNilRegistry = errors.New("nilpm: nil artifact registry")
)

var (
	// Package names are either "name" or "@scope/name" and may only contain
	// ASCII letters, digits, dots, underscores, and hyphens. This deliberately
	// rejects traversal, absolute paths, backslashes, and extra slashes.
	packageNamePattern = regexp.MustCompile(`^(?:@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._-]*$`)

	// Versions become a single file component, so path separators are not
	// allowed.
	packageVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// ValidatePackageName checks that name is a safe package identifier and can be
// used as a cache path component without traversal.
func ValidatePackageName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty name", ErrUnsafePackageName)
	}
	if len(name) > 214 {
		return fmt.Errorf("%w: %q is too long", ErrUnsafePackageName, name)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: %q", ErrUnsafePackageName, name)
	}
	if strings.ContainsAny(name, "\\\x00") || strings.Contains(name, "..") {
		return fmt.Errorf("%w: %q", ErrUnsafePackageName, name)
	}
	if !packageNamePattern.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrUnsafePackageName, name)
	}
	return nil
}

// ValidatePackageVersion checks that version is a safe single path component.
func ValidatePackageVersion(version string) error {
	if version == "" {
		return fmt.Errorf("%w: empty version", ErrUnsafeVersion)
	}
	if version == "." || version == ".." {
		return fmt.Errorf("%w: %q", ErrUnsafeVersion, version)
	}
	if strings.ContainsAny(version, "\\/\x00") || strings.Contains(version, "..") {
		return fmt.Errorf("%w: %q", ErrUnsafeVersion, version)
	}
	if !packageVersionPattern.MatchString(version) {
		return fmt.Errorf("%w: %q", ErrUnsafeVersion, version)
	}
	return nil
}

// ArtifactCache stores verified artifacts on disk. Writes are atomic: bytes are
// streamed into a temporary file in the final directory, verified, and only
// then renamed into place.
type ArtifactCache struct {
	Dir string
}

// NewArtifactCache returns a cache rooted at dir. Directories are created
// lazily by Store.
func NewArtifactCache(dir string) *ArtifactCache {
	return &ArtifactCache{Dir: dir}
}

// ArtifactPath returns the final cache path for name@version. It rejects
// unsafe names, versions, and any path that would escape the cache root.
func (c *ArtifactCache) ArtifactPath(name, version string) (string, error) {
	if c == nil || strings.TrimSpace(c.Dir) == "" {
		return "", fmt.Errorf("%w: empty cache directory", ErrUnsafeCachePath)
	}
	if err := ValidatePackageName(name); err != nil {
		return "", err
	}
	if err := ValidatePackageVersion(version); err != nil {
		return "", err
	}

	root, err := filepath.Abs(c.Dir)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnsafeCachePath, err)
	}
	target := filepath.Join(root, filepath.FromSlash(name), version+".tar.gz")
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q@%s", ErrUnsafeCachePath, name, version)
	}
	return target, nil
}

// CacheResult describes a successful cache write or hit.
type CacheResult struct {
	Path      string
	Integrity Integrity
	Size      int64
	// Cached is true when an already-present file was verified and no download
	// was needed.
	Cached bool
}

// Store downloads artifact through reg, verifies its integrity, and atomically
// moves it into the cache. A failed download or hash mismatch leaves no final
// file and removes the temporary file.
func (c *ArtifactCache) Store(ctx context.Context, reg Registry, artifact Artifact) (CacheResult, error) {
	if reg == nil {
		return CacheResult{}, ErrNilRegistry
	}
	if ctx == nil {
		ctx = context.Background()
	}

	finalPath, err := c.ArtifactPath(artifact.Name, artifact.Version)
	if err != nil {
		return CacheResult{}, err
	}

	expected, err := ParseIntegrity(artifact.Integrity)
	if err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: %w", artifact.Name, artifact.Version, err)
	}

	if info, statErr := os.Stat(finalPath); statErr == nil {
		if !info.Mode().IsRegular() {
			return CacheResult{}, fmt.Errorf("cache %s@%s: %s is not a regular file", artifact.Name, artifact.Version, finalPath)
		}
		if verifyErr := expected.VerifyFile(finalPath); verifyErr == nil {
			return CacheResult{
				Path:      finalPath,
				Integrity: expected,
				Size:      info.Size(),
				Cached:    true,
			}, nil
		}
		// A stale or corrupted cache entry is not trusted. Fall through and
		// replace it with a freshly verified download.
	} else if !os.IsNotExist(statErr) {
		return CacheResult{}, fmt.Errorf("cache %s@%s: stat %s: %w", artifact.Name, artifact.Version, finalPath, statErr)
	}

	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: create directory: %w", artifact.Name, artifact.Version, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(finalPath), ".nilpm-*.tmp")
	if err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: create temp file: %w", artifact.Name, artifact.Version, err)
	}
	tmpPath := tmp.Name()
	moved := false
	defer func() {
		if !moved {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := reg.Download(ctx, artifact, tmp); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: %w", artifact.Name, artifact.Version, err)
	}

	if err := tmp.Sync(); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: sync temp file: %w", artifact.Name, artifact.Version, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: chmod temp file: %w", artifact.Name, artifact.Version, err)
	}
	if err := tmp.Close(); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: close temp file: %w", artifact.Name, artifact.Version, err)
	}

	// Verify the bytes on disk, not just the bytes observed in memory, before
	// publishing the file under its final name.
	if err := expected.VerifyFile(tmpPath); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: %w", artifact.Name, artifact.Version, err)
	}

	// os.Rename replaces an existing file on Unix but fails on Windows. A
	// corrupted cache entry reaches this point, so remove it before publishing
	// the freshly verified bytes. There is no cross-process cache lock yet.
	if info, statErr := os.Stat(finalPath); statErr == nil && info.Mode().IsRegular() {
		if err := os.Remove(finalPath); err != nil {
			return CacheResult{}, fmt.Errorf("cache %s@%s: remove stale entry: %w", artifact.Name, artifact.Version, err)
		}
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: publish: %w", artifact.Name, artifact.Version, err)
	}
	moved = true

	info, err := os.Stat(finalPath)
	if err != nil {
		return CacheResult{}, fmt.Errorf("cache %s@%s: stat published file: %w", artifact.Name, artifact.Version, err)
	}
	return CacheResult{
		Path:      finalPath,
		Integrity: expected,
		Size:      info.Size(),
		Cached:    false,
	}, nil
}

// Verify checks a cached artifact against an integrity value.
func (c *ArtifactCache) Verify(name, version string, integrity Integrity) error {
	path, err := c.ArtifactPath(name, version)
	if err != nil {
		return err
	}
	if err := integrity.VerifyFile(path); err != nil {
		return fmt.Errorf("cache %s@%s: %w", name, version, err)
	}
	return nil
}

// VerifyArtifact hashes the file at path and compares it with an integrity
// string (SRI base64 or SHA-256 hex).
func VerifyArtifact(path, integrity string) error {
	expected, err := ParseIntegrity(integrity)
	if err != nil {
		return fmt.Errorf("verify %s: %w", path, err)
	}
	if err := expected.VerifyFile(path); err != nil {
		return fmt.Errorf("verify %s: %w", path, err)
	}
	return nil
}

// VerifyArtifactIntegrity hashes the file at path and compares it with an
// already parsed integrity value.
func VerifyArtifactIntegrity(path string, expected Integrity) error {
	if err := expected.VerifyFile(path); err != nil {
		return fmt.Errorf("verify %s: %w", path, err)
	}
	return nil
}
