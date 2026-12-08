package manager

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// DefaultMaxExtractTotalBytes bounds the total decompressed payload of one
	// package extraction.
	DefaultMaxExtractTotalBytes int64 = 512 << 20 // 512 MiB

	// DefaultMaxExtractEntryBytes bounds a single regular file in a package.
	DefaultMaxExtractEntryBytes int64 = 128 << 20 // 128 MiB
)

var (
	// ErrInvalidArchive is returned when a package is not a readable tar.gz.
	ErrInvalidArchive = errors.New("nilpm: invalid tar.gz package archive")

	// ErrUnsafeArchiveEntry is returned for absolute paths, "..", backslashes,
	// NUL bytes, or paths that would escape the staging directory.
	ErrUnsafeArchiveEntry = errors.New("nilpm: unsafe archive entry")

	// ErrUnsupportedArchiveEntry is returned for symlinks, hardlinks, devices,
	// FIFOs, and other non-regular, non-directory entries.
	ErrUnsupportedArchiveEntry = errors.New("nilpm: unsupported archive entry type")

	// ErrDuplicateArchiveEntry is returned when two entries normalize to the
	// same path.
	ErrDuplicateArchiveEntry = errors.New("nilpm: duplicate archive entry")

	// ErrArchiveEntryTooLarge is returned when one entry exceeds its limit.
	ErrArchiveEntryTooLarge = errors.New("nilpm: archive entry exceeds maximum size")

	// ErrArchiveTooLarge is returned when the total payload exceeds its limit.
	ErrArchiveTooLarge = errors.New("nilpm: archive exceeds maximum total size")

	// ErrArchiveTargetExists is returned when the extraction target already
	// exists. Extraction never merges into an existing directory.
	ErrArchiveTargetExists = errors.New("nilpm: extraction target already exists")

	// ErrArchiveEntryNotAllowed is returned when an entry is outside the
	// optional allowlist.
	ErrArchiveEntryNotAllowed = errors.New("nilpm: archive entry is not allowlisted")

	// ErrNilArtifactCache is returned when a package installer has no cache.
	ErrNilArtifactCache = errors.New("nilpm: nil artifact cache")
)

// ExtractOptions configures safe package extraction. Zero size limits select
// defaults. A non-empty Allowlist restricts extraction to those relative paths
// (and their descendants); any other entry fails the whole extraction.
type ExtractOptions struct {
	MaxTotalBytes int64
	MaxEntryBytes int64
	Allowlist     []string
}

type normalizedExtractOptions struct {
	maxTotalBytes int64
	maxEntryBytes int64
	allowlist     []string
}

func normalizeExtractOptions(opts ExtractOptions) (normalizedExtractOptions, error) {
	normalized := normalizedExtractOptions{
		maxTotalBytes: opts.MaxTotalBytes,
		maxEntryBytes: opts.MaxEntryBytes,
	}
	if normalized.maxTotalBytes <= 0 {
		normalized.maxTotalBytes = DefaultMaxExtractTotalBytes
	}
	if normalized.maxEntryBytes <= 0 {
		normalized.maxEntryBytes = DefaultMaxExtractEntryBytes
	}

	for _, allowed := range opts.Allowlist {
		rel, err := sanitizeArchivePath(allowed)
		if err != nil {
			return normalizedExtractOptions{}, fmt.Errorf("allowlist %q: %w", allowed, err)
		}
		if rel == "." {
			return normalizedExtractOptions{}, fmt.Errorf("allowlist %q: root is not allowed", allowed)
		}
		normalized.allowlist = append(normalized.allowlist, rel)
	}
	sort.Strings(normalized.allowlist)
	return normalized, nil
}

func (o normalizedExtractOptions) allows(rel string, isDir bool) bool {
	if len(o.allowlist) == 0 {
		return true
	}
	for _, allowed := range o.allowlist {
		if rel == allowed || strings.HasPrefix(rel, allowed+"/") {
			return true
		}
		// Directory entries needed to reach an allowed path are permitted.
		if isDir && strings.HasPrefix(allowed, rel+"/") {
			return true
		}
	}
	return false
}

// ExtractResult describes a successful extraction.
type ExtractResult struct {
	Target      string
	Files       int
	Directories int
	Bytes       int64
}

// ExtractTarGz safely extracts src into dst. The archive is first expanded into
// a sibling staging directory and only renamed into place after every entry has
// been validated and written. On any failure the staging directory is removed
// and dst is left untouched. Symlinks, hardlinks, devices, FIFOs, absolute
// paths, ".." traversal, duplicate entries, and oversized entries/payloads are
// rejected. Regular file permission bits are preserved; setuid/setgid/sticky
// bits are stripped.
func ExtractTarGz(src io.Reader, dst string, opts ExtractOptions) (ExtractResult, error) {
	if src == nil {
		return ExtractResult{}, fmt.Errorf("%w: nil reader", ErrInvalidArchive)
	}
	if strings.TrimSpace(dst) == "" {
		return ExtractResult{}, fmt.Errorf("%w: empty target", ErrArchiveTargetExists)
	}
	normalized, err := normalizeExtractOptions(opts)
	if err != nil {
		return ExtractResult{}, err
	}

	absolute, err := filepath.Abs(dst)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("resolve extraction target %q: %w", dst, err)
	}
	if _, err := os.Lstat(absolute); err == nil {
		return ExtractResult{}, fmt.Errorf("%w: %s", ErrArchiveTargetExists, absolute)
	} else if !os.IsNotExist(err) {
		return ExtractResult{}, fmt.Errorf("stat extraction target %q: %w", absolute, err)
	}

	parent := filepath.Dir(absolute)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return ExtractResult{}, fmt.Errorf("create extraction parent %q: %w", parent, err)
	}

	staging, err := os.MkdirTemp(parent, ".nilpm-extract-*")
	if err != nil {
		return ExtractResult{}, fmt.Errorf("create extraction staging directory: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(staging)
		}
	}()

	result, err := extractTarGzInto(src, staging, normalized)
	if err != nil {
		return ExtractResult{}, err
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return ExtractResult{}, fmt.Errorf("set staging directory mode: %w", err)
	}
	if err := os.Rename(staging, absolute); err != nil {
		return ExtractResult{}, fmt.Errorf("publish extracted package: %w", err)
	}
	published = true
	result.Target = absolute
	return result, nil
}

// ExtractTarGzFile extracts the tar.gz file at srcPath into dst.
func ExtractTarGzFile(srcPath, dst string, opts ExtractOptions) (ExtractResult, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("open package archive %q: %w", srcPath, err)
	}
	defer f.Close()
	return ExtractTarGz(f, dst, opts)
}

func extractTarGzInto(src io.Reader, staging string, opts normalizedExtractOptions) (ExtractResult, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return ExtractResult{}, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	seen := make(map[string]struct{})
	type pendingDir struct {
		path string
		mode os.FileMode
	}
	var directories []pendingDir
	result := ExtractResult{}
	var total int64

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ExtractResult{}, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}

		rel, err := sanitizeArchivePath(header.Name)
		if err != nil {
			return ExtractResult{}, err
		}
		if rel == "." {
			if header.Typeflag == tar.TypeDir {
				// A root directory entry such as "./" is redundant; the staging
				// directory already exists.
				continue
			}
			return ExtractResult{}, fmt.Errorf("%w: %q", ErrUnsafeArchiveEntry, header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if _, exists := seen[rel]; exists {
				return ExtractResult{}, fmt.Errorf("%w: %s", ErrDuplicateArchiveEntry, rel)
			}
			if !opts.allows(rel, true) {
				return ExtractResult{}, fmt.Errorf("%w: %s", ErrArchiveEntryNotAllowed, rel)
			}
			seen[rel] = struct{}{}

			target, err := archiveTarget(staging, rel)
			if err != nil {
				return ExtractResult{}, err
			}
			if err := os.MkdirAll(target, 0o700); err != nil {
				return ExtractResult{}, fmt.Errorf("create directory %s: %w", rel, err)
			}
			directories = append(directories, pendingDir{path: target, mode: directoryMode(header.Mode)})
			result.Directories++

		case tar.TypeReg, tar.TypeRegA:
			if _, exists := seen[rel]; exists {
				return ExtractResult{}, fmt.Errorf("%w: %s", ErrDuplicateArchiveEntry, rel)
			}
			if !opts.allows(rel, false) {
				return ExtractResult{}, fmt.Errorf("%w: %s", ErrArchiveEntryNotAllowed, rel)
			}
			if header.Size < 0 {
				return ExtractResult{}, fmt.Errorf("%w: %s has a negative size", ErrInvalidArchive, rel)
			}
			if header.Size > opts.maxEntryBytes {
				return ExtractResult{}, fmt.Errorf("%w: %s is %d bytes (limit %d)",
					ErrArchiveEntryTooLarge, rel, header.Size, opts.maxEntryBytes)
			}
			if header.Size > opts.maxTotalBytes-total {
				return ExtractResult{}, fmt.Errorf("%w: %s would exceed the %d-byte total limit",
					ErrArchiveTooLarge, rel, opts.maxTotalBytes)
			}
			seen[rel] = struct{}{}

			target, err := archiveTarget(staging, rel)
			if err != nil {
				return ExtractResult{}, err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return ExtractResult{}, fmt.Errorf("create parent for %s: %w", rel, err)
			}

			mode := regularFileMode(header.Mode)
			file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return ExtractResult{}, fmt.Errorf("create file %s: %w", rel, err)
			}
			written, copyErr := io.CopyN(file, tr, header.Size)
			closeErr := file.Close()
			if copyErr != nil {
				return ExtractResult{}, fmt.Errorf("%w: %s: %v", ErrInvalidArchive, rel, copyErr)
			}
			if written != header.Size {
				return ExtractResult{}, fmt.Errorf("%w: %s wrote %d of %d bytes", ErrInvalidArchive, rel, written, header.Size)
			}
			if closeErr != nil {
				return ExtractResult{}, fmt.Errorf("close file %s: %w", rel, closeErr)
			}
			if err := os.Chmod(target, mode); err != nil {
				return ExtractResult{}, fmt.Errorf("set mode on %s: %w", rel, err)
			}
			// Strip setuid/setgid/sticky bits even if a platform maps them into
			// the low permission bits.
			if err := os.Chmod(target, mode&0o777); err != nil {
				return ExtractResult{}, fmt.Errorf("sanitize mode on %s: %w", rel, err)
			}

			total += header.Size
			result.Files++
			result.Bytes += header.Size

		default:
			return ExtractResult{}, fmt.Errorf("%w: %s has type %q",
				ErrUnsupportedArchiveEntry, rel, header.Typeflag)
		}
	}

	// Apply directory permissions only after all children exist, deepest first,
	// so restrictive archive modes do not block extraction.
	sort.SliceStable(directories, func(i, j int) bool {
		return strings.Count(directories[i].path, string(filepath.Separator)) >
			strings.Count(directories[j].path, string(filepath.Separator))
	})
	for _, dir := range directories {
		if err := os.Chmod(dir.path, dir.mode); err != nil {
			return ExtractResult{}, fmt.Errorf("set directory mode %s: %w", dir.path, err)
		}
	}
	return result, nil
}

func sanitizeArchivePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty entry name", ErrUnsafeArchiveEntry)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: %q contains NUL", ErrUnsafeArchiveEntry, raw)
	}
	if strings.Contains(raw, "\\") {
		return "", fmt.Errorf("%w: %q contains a backslash", ErrUnsafeArchiveEntry, raw)
	}
	if strings.HasPrefix(raw, "/") || path.IsAbs(raw) {
		return "", fmt.Errorf("%w: %q is absolute", ErrUnsafeArchiveEntry, raw)
	}
	if len(raw) >= 2 && raw[1] == ':' {
		return "", fmt.Errorf("%w: %q looks like a Windows volume path", ErrUnsafeArchiveEntry, raw)
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: %q contains '..'", ErrUnsafeArchiveEntry, raw)
		}
	}

	cleaned := path.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: %q escapes the extraction root", ErrUnsafeArchiveEntry, raw)
	}
	return cleaned, nil
}

func archiveTarget(staging, rel string) (string, error) {
	target := filepath.Join(staging, filepath.FromSlash(rel))
	inside, err := filepath.Rel(staging, target)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return "", fmt.Errorf("%w: %q escapes the staging directory", ErrUnsafeArchiveEntry, rel)
	}
	return target, nil
}

func regularFileMode(mode int64) os.FileMode {
	perm := os.FileMode(mode) & 0o777
	if perm == 0 {
		perm = 0o644
	}
	return perm
}

func directoryMode(mode int64) os.FileMode {
	perm := os.FileMode(mode) & 0o777
	if perm == 0 {
		perm = 0o755
	}
	return perm
}

// InstallRequest describes one package installation from an already-resolved
// artifact. Signature, when set, is a detached Ed25519 signature over the
// compressed artifact bytes ("keyID:base64"); it is verified before extraction.
type InstallRequest struct {
	Name      string
	Version   string
	Artifact  Artifact
	Signature string
	TargetDir string
}

// PackageInstallResult describes a successful installation.
type PackageInstallResult struct {
	Name    string
	Version string
	Cache   CacheResult
	Extract ExtractResult
}

// PackageInstaller downloads a resolved artifact through the existing atomic
// artifact cache, optionally verifies a detached signature, and extracts the
// verified tar.gz into a target directory atomically. It never executes package
// code or install hooks.
type PackageInstaller struct {
	Registry         Registry
	Cache            *ArtifactCache
	TrustStore       *TrustStore
	ExtractOptions   ExtractOptions
	MaxArtifactBytes int64
}

// NewPackageInstaller returns an installer using reg and cache.
func NewPackageInstaller(reg Registry, cache *ArtifactCache) *PackageInstaller {
	return &PackageInstaller{Registry: reg, Cache: cache}
}

func (i *PackageInstaller) maxArtifactBytes() int64 {
	if i != nil && i.MaxArtifactBytes > 0 {
		return i.MaxArtifactBytes
	}
	return DefaultMaxArtifactSize
}

// Install validates the request, downloads and verifies the artifact, then
// extracts it atomically. If any step fails, no target directory is published.
func (i *PackageInstaller) Install(ctx context.Context, request InstallRequest) (PackageInstallResult, error) {
	if i == nil {
		return PackageInstallResult{}, ErrNilRegistry
	}
	if i.Registry == nil {
		return PackageInstallResult{}, ErrNilRegistry
	}
	if i.Cache == nil {
		return PackageInstallResult{}, ErrNilArtifactCache
	}
	if ctx == nil {
		ctx = context.Background()
	}

	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = strings.TrimSpace(request.Artifact.Name)
	}
	version := strings.TrimSpace(request.Version)
	if version == "" {
		version = strings.TrimSpace(request.Artifact.Version)
	}
	if err := ValidatePackageName(name); err != nil {
		return PackageInstallResult{}, err
	}
	if err := ValidatePackageVersion(version); err != nil {
		return PackageInstallResult{}, err
	}
	if strings.TrimSpace(request.TargetDir) == "" {
		return PackageInstallResult{}, fmt.Errorf("%w: empty target directory", ErrArchiveTargetExists)
	}

	artifact := request.Artifact
	artifact.Name = name
	artifact.Version = version
	if strings.TrimSpace(artifact.ResolvedURL()) == "" {
		return PackageInstallResult{}, fmt.Errorf("%w: %s@%s", ErrInvalidArtifactURL, name, version)
	}
	if strings.TrimSpace(artifact.Integrity) == "" ||
		strings.EqualFold(strings.TrimSpace(artifact.Integrity), UnresolvedIntegrity) {
		return PackageInstallResult{}, fmt.Errorf("%w: %s@%s", ErrUnresolvedIntegrity, name, version)
	}
	if _, err := ParseIntegrity(artifact.Integrity); err != nil {
		return PackageInstallResult{}, fmt.Errorf("install %s@%s: %w", name, version, err)
	}

	cached, err := i.Cache.Store(ctx, i.Registry, artifact)
	if err != nil {
		return PackageInstallResult{}, err
	}

	if strings.TrimSpace(request.Signature) != "" {
		if i.TrustStore == nil {
			return PackageInstallResult{}, ErrNilTrustStore
		}
		data, err := readFileLimited(cached.Path, i.maxArtifactBytes())
		if err != nil {
			return PackageInstallResult{}, fmt.Errorf("read cached artifact for signature check: %w", err)
		}
		if err := VerifySignedData(data, request.Signature, i.TrustStore); err != nil {
			return PackageInstallResult{}, fmt.Errorf("verify signature for %s@%s: %w", name, version, err)
		}
	}

	extracted, err := ExtractTarGzFile(cached.Path, request.TargetDir, i.ExtractOptions)
	if err != nil {
		return PackageInstallResult{}, fmt.Errorf("extract %s@%s: %w", name, version, err)
	}
	return PackageInstallResult{
		Name:    name,
		Version: version,
		Cache:   cached,
		Extract: extracted,
	}, nil
}

func readFileLimited(filePath string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactSize
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes (limit %d)", ErrArtifactTooLarge, filePath, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrArtifactTooLarge, filePath, maxBytes)
	}
	return data, nil
}
