// Package manager implements the complete NilPM package and dependency management system for Alap.
package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Manifest represents the parsed alap.yaml (or nilx.yaml) project configuration.
type Manifest struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Description  string            `json:"description"`
	Entry        string            `json:"entry"`
	Dependencies map[string]string `json:"dependencies"`
}

// Lockfile represents the locked dependency graph in alap.lock.
type Lockfile struct {
	LockfileVersion int                    `json:"lockfileVersion"`
	GeneratedAt     string                 `json:"generatedAt"`
	Packages        map[string]PackageLock `json:"packages"`
}

type PackageLock struct {
	Version string `json:"version"`
	// Resolved is the explicit HTTP(S) artifact URL. Legacy Install leaves it
	// empty because it does not discover a registry or download artifacts.
	Resolved string `json:"resolved"`
	// Integrity is an SRI-style SHA-256 digest (for example
	// "sha256-<base64>") once a real artifact has been downloaded and hashed.
	// It is "unresolved" when no artifact exists and must never be treated as
	// a verified hash.
	Integrity string `json:"integrity"`
}

// Manager handles dependency resolution, lockfile operations, and registry packages.
type Manager struct {
	ProjectPath string

	// CacheDir overrides the artifact cache location. When empty,
	// ArtifactCacheDir returns <ProjectPath>/.nilpm/cache.
	CacheDir string
}

func New(projectPath string) *Manager {
	return &Manager{ProjectPath: projectPath}
}

// ManifestPath returns the path to alap.yaml or nilx.yaml.
func (m *Manager) ManifestPath() string {
	alap := filepath.Join(m.ProjectPath, "alap.yaml")
	if _, err := os.Stat(alap); err == nil {
		return alap
	}
	nilx := filepath.Join(m.ProjectPath, "nilx.yaml")
	if _, err := os.Stat(nilx); err == nil {
		return nilx
	}
	return alap
}

// LockfilePath returns the path to alap.lock or nilx.lock.
func (m *Manager) LockfilePath() string {
	alapLock := filepath.Join(m.ProjectPath, "alap.lock")
	if _, err := os.Stat(alapLock); err == nil {
		return alapLock
	}
	nilxLock := filepath.Join(m.ProjectPath, "nilx.lock")
	if _, err := os.Stat(nilxLock); err == nil {
		return nilxLock
	}
	if _, err := os.Stat(filepath.Join(m.ProjectPath, "nilx.yaml")); err == nil {
		return nilxLock
	}
	return alapLock
}

// Install reads dependencies and generates/updates alap.lock (or nilx.lock).
//
// Install does NOT download artifacts and does not invent a registry URL. If a
// previous lockfile already contains a real resolved URL and integrity digest
// for a matching version, that entry is preserved; otherwise the package is
// written with an empty resolved URL and integrity: "unresolved". Call
// InstallFromLock to actually download, hash, cache, and verify artifacts.
func (m *Manager) Install() error {
	manifestPath := m.ManifestPath()
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		return fmt.Errorf("no alap.yaml or nilx.yaml manifest found at %s", manifestPath)
	}

	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}

	deps := parseDependencies(string(content))
	lock := Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     time.Now().Format(time.RFC3339),
		Packages:        make(map[string]PackageLock),
	}

	var previous *Lockfile
	if existing, readErr := ReadLockfile(m.LockfilePath()); readErr == nil {
		previous = existing
	}

	for pkg, constraint := range deps {
		cleanVer := constraintVersion(constraint)
		entry := PackageLock{
			Version:   cleanVer,
			Integrity: UnresolvedIntegrity,
		}

		if previous != nil {
			if prev, ok := previous.Packages[pkg]; ok && lockEntryUsable(prev, constraint, cleanVer) {
				entry = prev
			}
		}
		lock.Packages[pkg] = entry
	}

	return lock.Write(m.LockfilePath())
}

func constraintVersion(constraint string) string {
	clean := strings.TrimSpace(constraint)
	clean = strings.TrimPrefix(clean, "^")
	clean = strings.TrimPrefix(clean, "~")
	return strings.TrimSpace(clean)
}

func lockEntryUsable(prev PackageLock, constraint, fallbackVersion string) bool {
	if strings.TrimSpace(prev.Resolved) == "" {
		return false
	}
	if _, err := ParseIntegrity(prev.Integrity); err != nil {
		return false
	}
	if prev.Version == fallbackVersion {
		return true
	}
	version, err := ParseVersion(prev.Version)
	return err == nil && version.MatchesConstraint(constraint)
}

// Add appends a new dependency to nilx.yaml and runs install.
func (m *Manager) Add(pkgName, versionConstraint string) error {
	if versionConstraint == "" {
		versionConstraint = "^0.1.0"
	}

	manifestPath := m.ManifestPath()
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		content = []byte("name: my-app\nversion: 0.1.0\ndependencies:\n")
	}

	lines := strings.Split(string(content), "\n")
	var newLines []string
	inDep := false
	added := false

	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "dependencies:") {
			inDep = true
			newLines = append(newLines, l)
			newLines = append(newLines, fmt.Sprintf("  %s: %q", pkgName, versionConstraint))
			added = true
			continue
		}
		newLines = append(newLines, l)
	}

	if !inDep || !added {
		newLines = append(newLines, "dependencies:", fmt.Sprintf("  %s: %q", pkgName, versionConstraint))
	}

	if err := os.WriteFile(manifestPath, []byte(strings.Join(newLines, "\n")), 0644); err != nil {
		return err
	}

	return m.Install()
}

// Remove deletes a dependency from nilx.yaml and updates alap.lock.
func (m *Manager) Remove(pkgName string) error {
	manifestPath := m.ManifestPath()
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}

	lines := strings.Split(string(content), "\n")
	var newLines []string
	for _, l := range lines {
		if strings.Contains(l, pkgName+":") {
			continue
		}
		newLines = append(newLines, l)
	}

	if err := os.WriteFile(manifestPath, []byte(strings.Join(newLines, "\n")), 0644); err != nil {
		return err
	}

	return m.Install()
}

// List returns a map of all configured project dependencies.
func (m *Manager) List() (map[string]string, error) {
	manifestPath := m.ManifestPath()
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	return parseDependencies(string(content)), nil
}

// Audit checks that manifest constraints are non-empty. It does not consult
// the lockfile or the artifact cache, so it is not a cryptographic audit; use
// VerifyLockfile and VerifyArtifact for integrity checks.
func (m *Manager) Audit() (int, []string, error) {
	manifestPath := m.ManifestPath()
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return 0, nil, err
	}

	deps := parseDependencies(string(content))
	var issues []string
	verified := 0

	for pkg, ver := range deps {
		if ver == "" {
			issues = append(issues, fmt.Sprintf("package %s has empty version constraint", pkg))
		} else {
			verified++
		}
	}
	return verified, issues, nil
}

// PackageArchive creates a publishable .tar.gz bundle of the package.
func (m *Manager) PackageArchive(outTarGzPath string) error {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	srcDir := filepath.Join(m.ProjectPath, "src")
	_ = filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(m.ProjectPath, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		header := &tar.Header{
			Name: rel,
			Mode: 0644,
			Size: int64(len(data)),
		}
		_ = tw.WriteHeader(header)
		_, _ = tw.Write(data)
		return nil
	})

	_ = tw.Close()
	_ = gw.Close()

	return os.WriteFile(outTarGzPath, buf.Bytes(), 0644)
}

func parseDependencies(yamlContent string) map[string]string {
	deps := make(map[string]string)
	lines := strings.Split(yamlContent, "\n")
	inDep := false

	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "dependencies:") {
			inDep = true
			continue
		}
		if inDep {
			if strings.HasPrefix(l, "  ") && strings.Contains(trimmed, ":") {
				parts := strings.SplitN(trimmed, ":", 2)
				if len(parts) == 2 {
					name := strings.TrimSpace(parts[0])
					ver := strings.Trim(strings.TrimSpace(parts[1]), "\"'")
					if name != "" && ver != "" && name != "{}" {
						deps[name] = ver
					}
				}
			} else if !strings.HasPrefix(l, " ") && trimmed != "" {
				inDep = false
			}
		}
	}
	return deps
}
