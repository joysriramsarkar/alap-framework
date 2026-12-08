package onuron

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	nilbundle "github.com/joysriramsarkar/nilLang/pkg/bundle"
	"github.com/joysriramsarkar/nilLang/pkg/contract"
)

// ─── Helpers ─────────────────────────────────────────────────────────────────

func writeCanonicalTestZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	writer := zip.NewWriter(file)
	// Sort for reproducible test fixtures; canonical manifests do not depend on
	// this map.
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := entry.Write(files[name]); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

type legacyTestMember struct {
	name     string
	data     []byte
	typeflag byte
	linkname string
}

func writeLegacyTestArchive(t *testing.T, path string, members []legacyTestMember) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	gzipWriter := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, member := range members {
		typeflag := member.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{
			Name:     member.name,
			Mode:     0o644,
			Typeflag: typeflag,
			Size:     int64(len(member.data)),
			Linkname: member.linkname,
		}
		if typeflag != tar.TypeReg {
			header.Size = 0
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("write tar header %q: %v", member.name, err)
		}
		if typeflag == tar.TypeReg && len(member.data) > 0 {
			if _, err := tarWriter.Write(member.data); err != nil {
				t.Fatalf("write tar body %q: %v", member.name, err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func canonicalTestManifestJSON(t *testing.T, manifest *nilbundle.Manifest) []byte {
	t.Helper()
	data, err := manifest.ToJSON()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readCanonicalTestBytecode(t *testing.T, path string) []byte {
	t.Helper()
	reader, err := nilbundle.OpenBundle(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := reader.GetBytecode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ─── Canonical packaging ─────────────────────────────────────────────────────

func TestPackageCanonicalNilaxDeterministicAndManifest(t *testing.T) {
	root := t.TempDir()
	fixed := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	bytecode := []byte("NABC\x00\x01\x02")

	opts := CanonicalNilaxOptions{
		Name:         "AlapDemo",
		Version:      "1.2.3",
		Author:       "Tester",
		Description:  "a demo",
		Entry:        "src/main.nil",
		Targets:      []string{"onuron", "linux"},
		Capabilities: []string{"storage.read", "notifications"},
		Dependencies: map[string]string{"core": "^1.0.0"},
		Metadata:     map[string]string{"custom": "value"},
		BuildTime:    fixed,
		AddFiles: map[string][]byte{
			"resources/data/hello.txt": []byte("hello"),
		},
	}

	first := filepath.Join(root, "first.nilax")
	second := filepath.Join(root, "second.nilax")
	if err := PackageCanonicalNilax(first, bytecode, opts); err != nil {
		t.Fatal(err)
	}
	if err := PackageCanonicalNilax(second, bytecode, opts); err != nil {
		t.Fatal(err)
	}

	firstBytes, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatalf("canonical build is not deterministic: %d vs %d bytes", len(firstBytes), len(secondBytes))
	}

	manifest, files, err := ReadCanonicalNilax(first)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.FormatVersion != 1 {
		t.Fatalf("format_version = %d, want 1", manifest.FormatVersion)
	}
	if manifest.AppName != "AlapDemo" {
		t.Fatalf("app_name = %q", manifest.AppName)
	}
	if manifest.AppVersion != "1.2.3" {
		t.Fatalf("app_version = %q", manifest.AppVersion)
	}
	if manifest.Author != "Tester" {
		t.Fatalf("author = %q", manifest.Author)
	}
	if manifest.Description != "a demo" {
		t.Fatalf("description = %q", manifest.Description)
	}
	if manifest.EntryBytecode != "bytecode/main.nabc" {
		t.Fatalf("entry_bytecode = %q", manifest.EntryBytecode)
	}
	if len(manifest.Targets) != 2 || manifest.Targets[0] != "onuron" || manifest.Targets[1] != "linux" {
		t.Fatalf("targets = %v", manifest.Targets)
	}
	if len(manifest.Permissions) != 2 || manifest.Permissions[0] != "storage.read" || manifest.Permissions[1] != "notifications" {
		t.Fatalf("permissions = %v", manifest.Permissions)
	}
	if got := manifest.Dependencies["core"]; got != "^1.0.0" {
		t.Fatalf("dependencies = %v", manifest.Dependencies)
	}
	if got := manifest.Metadata["custom"]; got != "value" {
		t.Fatalf("metadata custom = %q", got)
	}
	if got := manifest.Metadata["platform"]; got != "onuron" {
		t.Fatalf("metadata platform = %q", got)
	}
	if !manifest.CreatedAt.Equal(fixed) {
		t.Fatalf("created_at = %v, want %v", manifest.CreatedAt, fixed)
	}

	wantFiles := []string{"bytecode/main.nabc", "manifest.json", "resources/data/hello.txt"}
	if len(files) != len(wantFiles) {
		t.Fatalf("files = %v, want %v", files, wantFiles)
	}
	for i, want := range wantFiles {
		if files[i] != want {
			t.Fatalf("files[%d] = %q, want %q (all: %v)", i, files[i], want, files)
		}
	}

	if got := readCanonicalTestBytecode(t, first); !bytes.Equal(got, bytecode) {
		t.Fatalf("bytecode round-trip = %q, want %q", got, bytecode)
	}
	if err := VerifyCanonicalNilax(first); err != nil {
		t.Fatal(err)
	}
}

func TestPackageCanonicalNilaxDefaults(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "defaults.nilax")
	if err := PackageCanonicalNilax(path, []byte("NABC"), CanonicalNilaxOptions{}); err != nil {
		t.Fatal(err)
	}

	manifest, _, err := ReadCanonicalNilax(path)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.AppName != "AlapApp" {
		t.Fatalf("app_name = %q, want AlapApp", manifest.AppName)
	}
	if manifest.AppVersion != "0.1.0" {
		t.Fatalf("app_version = %q, want 0.1.0", manifest.AppVersion)
	}
	if manifest.EntryBytecode != canonicalEntryBytecode {
		t.Fatalf("entry_bytecode = %q", manifest.EntryBytecode)
	}
	if len(manifest.Targets) != 1 || manifest.Targets[0] != "onuron" {
		t.Fatalf("targets = %v", manifest.Targets)
	}
	if manifest.Metadata["platform"] != "onuron" {
		t.Fatalf("metadata platform = %q", manifest.Metadata["platform"])
	}
	if manifest.CreatedAt.IsZero() {
		t.Fatal("created_at is zero")
	}
	if err := VerifyCanonicalNilax(path); err != nil {
		t.Fatal(err)
	}
}

func TestPackageCanonicalNilaxRejectsEmptyBytecode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.nilax")
	err := PackageCanonicalNilax(path, nil, CanonicalNilaxOptions{})
	if err == nil || !strings.Contains(err.Error(), "empty bytecode") {
		t.Fatalf("err = %v, want empty bytecode error", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("output should not exist after rejection: %v", statErr)
	}
}

func TestPackageCanonicalNilaxRejectsUnsafeAddFiles(t *testing.T) {
	unsafe := []string{
		"../evil",
		"/absolute",
		"a/../../evil",
		`a\b`,
		"C:/evil",
		"manifest.json",
		canonicalEntryBytecode,
		".",
	}
	for _, name := range unsafe {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "unsafe.nilax")
			err := PackageCanonicalNilax(path, []byte("NABC"), CanonicalNilaxOptions{
				AddFiles: map[string][]byte{name: []byte("x")},
			})
			if err == nil {
				t.Fatalf("AddFiles path %q was accepted", name)
			}
		})
	}
}

func TestPackageCanonicalProject(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "project")
	path := filepath.Join(root, "app.nilax")
	fixed := time.Date(2026, 4, 5, 0, 0, 0, 0, time.UTC)

	err := PackageCanonicalProject(projectDir, path, []byte("NABC-PROJECT"), CanonicalNilaxOptions{
		Name:      "ProjectApp",
		Version:   "3.0.0",
		BuildTime: fixed,
	})
	if err != nil {
		t.Fatal(err)
	}

	manifest, err := os.Stat(filepath.Join(projectDir, "onuron", "app.alapmanifest"))
	if err != nil {
		t.Fatalf("generated project manifest missing: %v", err)
	}
	if manifest.IsDir() {
		t.Fatal("generated project manifest is a directory")
	}

	bundleManifest, _, err := ReadCanonicalNilax(path)
	if err != nil {
		t.Fatal(err)
	}
	if bundleManifest.AppName != "ProjectApp" || bundleManifest.AppVersion != "3.0.0" {
		t.Fatalf("manifest = %s v%s", bundleManifest.AppName, bundleManifest.AppVersion)
	}
	if err := VerifyCanonicalNilax(path); err != nil {
		t.Fatal(err)
	}
}

// ─── Canonical read/verify rejection ─────────────────────────────────────────

func TestVerifyCanonicalNilaxRejectsBrokenBundles(t *testing.T) {
	root := t.TempDir()
	manifest := &nilbundle.Manifest{
		FormatVersion: 1,
		AppName:       "Broken",
		AppVersion:    "1.0.0",
		EntryBytecode: canonicalEntryBytecode,
	}
	manifestJSON := canonicalTestManifestJSON(t, manifest)

	t.Run("missing entry bytecode", func(t *testing.T) {
		path := filepath.Join(root, "missing.nilax")
		writeCanonicalTestZip(t, path, map[string][]byte{
			"manifest.json": manifestJSON,
		})
		if err := VerifyCanonicalNilax(path); err == nil || !strings.Contains(err.Error(), "missing entry") {
			t.Fatalf("err = %v, want missing entry error", err)
		}
		// Reading a structurally valid manifest still works; verification is
		// what refuses the artifact.
		if _, _, err := ReadCanonicalNilax(path); err != nil {
			t.Fatalf("ReadCanonicalNilax: %v", err)
		}
	})

	t.Run("invalid zip", func(t *testing.T) {
		path := filepath.Join(root, "garbage.nilax")
		if err := os.WriteFile(path, []byte("this is not a zip archive"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := VerifyCanonicalNilax(path); err == nil {
			t.Fatal("invalid zip was accepted")
		}
	})

	t.Run("path traversal member", func(t *testing.T) {
		path := filepath.Join(root, "traversal.nilax")
		writeCanonicalTestZip(t, path, map[string][]byte{
			"manifest.json":        manifestJSON,
			canonicalEntryBytecode: []byte("NABC"),
			"../evil":              []byte("x"),
		})
		if err := VerifyCanonicalNilax(path); err == nil || !strings.Contains(err.Error(), "unsafe") {
			t.Fatalf("err = %v, want unsafe member error", err)
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		path := filepath.Join(root, "oversized.nilax")
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		writer := zip.NewWriter(file)
		for i := 0; i <= contract.MaxArchiveEntries; i++ {
			if _, err := writer.Create(fmt.Sprintf("entries/%05d", i)); err != nil {
				t.Fatalf("create entry %d: %v", i, err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := VerifyCanonicalNilax(path); err == nil {
			t.Fatal("archive over entry limit was accepted")
		}
	})
}

// ─── Legacy import ───────────────────────────────────────────────────────────

func TestImportLegacyNilaxRoundTrip(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "legacy-source")
	if err := os.MkdirAll(filepath.Join(source, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "res"), 0o755); err != nil {
		t.Fatal(err)
	}

	bytecode := []byte("NABC-LEGACY")
	if err := os.WriteFile(filepath.Join(source, "bin", "main.nabc"), bytecode, 0o644); err != nil {
		t.Fatal(err)
	}
	// Lower-priority member; bin/main.nabc must win.
	if err := os.WriteFile(filepath.Join(source, "main.nabc"), []byte("WRONG"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.alapmanifest"), []byte("[NilAx]\nName=Legacy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "res", "unused.txt"), []byte("not imported"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "onuron-launcher.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(root, "legacy.nilax")
	if err := PackageNilax(source, legacyPath, privateKey); err != nil {
		t.Fatal(err)
	}

	fixed := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	opts := CanonicalNilaxOptions{
		Name:         "Imported",
		Version:      "2.0.0",
		Author:       "Importer",
		Description:  "legacy import",
		Targets:      []string{"onuron"},
		Capabilities: []string{"storage.read"},
		Metadata:     map[string]string{"team": "platform"},
		BuildTime:    fixed,
	}

	signedPath := filepath.Join(root, "signed.nilax")
	manifest, err := ImportLegacyNilax(legacyPath, signedPath, publicKey, opts)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.AppName != "Imported" || manifest.AppVersion != "2.0.0" {
		t.Fatalf("manifest = %s v%s", manifest.AppName, manifest.AppVersion)
	}
	if manifest.Metadata["imported_from"] != "legacy-nilax-1" {
		t.Fatalf("imported_from = %q", manifest.Metadata["imported_from"])
	}
	if manifest.Metadata["legacy_bytecode_path"] != "bin/main.nabc" {
		t.Fatalf("legacy_bytecode_path = %q", manifest.Metadata["legacy_bytecode_path"])
	}
	if manifest.Metadata["platform"] != "onuron" {
		t.Fatalf("platform = %q", manifest.Metadata["platform"])
	}
	if manifest.Metadata["team"] != "platform" {
		t.Fatalf("team = %q", manifest.Metadata["team"])
	}
	if err := VerifyCanonicalNilax(signedPath); err != nil {
		t.Fatal(err)
	}
	if got := readCanonicalTestBytecode(t, signedPath); !bytes.Equal(got, bytecode) {
		t.Fatalf("imported bytecode = %q, want %q", got, bytecode)
	}

	// Only the bytecode and manifest are carried forward. Legacy scripts,
	// resources, MANIFEST, and SIGNATURE are not copied.
	_, files, err := ReadCanonicalNilax(signedPath)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{"bytecode/main.nabc", "manifest.json"}
	if len(files) != len(wantFiles) || files[0] != wantFiles[0] || files[1] != wantFiles[1] {
		t.Fatalf("imported files = %v, want %v", files, wantFiles)
	}
	for _, name := range files {
		if strings.Contains(name, "unused") || strings.Contains(name, "launcher") {
			t.Fatalf("legacy file copied into canonical bundle: %s", name)
		}
	}

	// Importing without a public key is allowed; it simply skips legacy
	// signature verification. Defaults still apply.
	unsignedCheckPath := filepath.Join(root, "unsigned.nilax")
	defaultsManifest, err := ImportLegacyNilax(legacyPath, unsignedCheckPath, nil, CanonicalNilaxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if defaultsManifest.AppName != "AlapApp" || defaultsManifest.AppVersion != "0.1.0" {
		t.Fatalf("defaults manifest = %s v%s", defaultsManifest.AppName, defaultsManifest.AppVersion)
	}
	if defaultsManifest.Metadata["imported_from"] != "legacy-nilax-1" {
		t.Fatalf("defaults imported_from = %q", defaultsManifest.Metadata["imported_from"])
	}
	if err := VerifyCanonicalNilax(unsignedCheckPath); err != nil {
		t.Fatal(err)
	}

	// A different key must be refused.
	wrongPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongPath := filepath.Join(root, "wrong-key.nilax")
	if _, err := ImportLegacyNilax(legacyPath, wrongPath, wrongPublic, opts); err == nil {
		t.Fatal("legacy archive imported with the wrong public key")
	}
	if _, statErr := os.Stat(wrongPath); !os.IsNotExist(statErr) {
		t.Fatalf("output should not exist after signature rejection: %v", statErr)
	}
}

func TestImportLegacyNilaxAcceptedBytecodePaths(t *testing.T) {
	root := t.TempDir()
	for _, candidate := range legacyBytecodeCandidates {
		t.Run(candidate, func(t *testing.T) {
			source := filepath.Join(root, strings.ReplaceAll(candidate, "/", "-"))
			target := filepath.Join(source, filepath.FromSlash(candidate))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			bytecode := []byte("NABC-" + candidate)
			if err := os.WriteFile(target, bytecode, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(source, "app.alapmanifest"), []byte("[NilAx]\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			legacyPath := filepath.Join(root, "legacy-"+strings.ReplaceAll(candidate, "/", "-")+".nilax")
			if err := createLegacyTestPackage(t, source, legacyPath); err != nil {
				t.Fatal(err)
			}

			outputPath := filepath.Join(root, "canonical-"+strings.ReplaceAll(candidate, "/", "-")+".nilax")
			manifest, err := ImportLegacyNilax(legacyPath, outputPath, nil, CanonicalNilaxOptions{Name: "Candidate"})
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Metadata["legacy_bytecode_path"] != candidate {
				t.Fatalf("legacy_bytecode_path = %q, want %q", manifest.Metadata["legacy_bytecode_path"], candidate)
			}
			if got := readCanonicalTestBytecode(t, outputPath); !bytes.Equal(got, bytecode) {
				t.Fatalf("bytecode = %q, want %q", got, bytecode)
			}
		})
	}
}

// createLegacyTestPackage packages the source with a throwaway key. The caller
// only imports without a key; the key exists because PackageNilax requires one.
func createLegacyTestPackage(t *testing.T, source, output string) error {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	return PackageNilax(source, output, privateKey)
}

func TestImportLegacyNilaxMissingBytecode(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "no-bytecode")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.alapmanifest"), []byte("[NilAx]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(root, "no-bytecode.nilax")
	if err := PackageNilax(source, legacyPath, privateKey); err != nil {
		t.Fatal(err)
	}

	outputPath := filepath.Join(root, "out.nilax")
	_, err = ImportLegacyNilax(legacyPath, outputPath, nil, CanonicalNilaxOptions{})
	if err == nil {
		t.Fatal("legacy archive without bytecode was accepted")
	}
	if !strings.Contains(err.Error(), "accepted paths") {
		t.Fatalf("err = %v, want accepted paths in message", err)
	}
	if _, statErr := os.Stat(outputPath); !os.IsNotExist(statErr) {
		t.Fatalf("output should not exist after rejection: %v", statErr)
	}
}

func TestImportLegacyNilaxRejectsUnsafeMembers(t *testing.T) {
	root := t.TempDir()
	bytecode := []byte("NABC")

	tests := []struct {
		name    string
		members []legacyTestMember
	}{
		{
			name: "parent traversal",
			members: []legacyTestMember{
				{name: "../evil", data: []byte("x")},
				{name: "bin/main.nabc", data: bytecode},
			},
		},
		{
			name: "embedded traversal",
			members: []legacyTestMember{
				{name: "a/../../evil", data: []byte("x")},
				{name: "bin/main.nabc", data: bytecode},
			},
		},
		{
			name: "symlink",
			members: []legacyTestMember{
				{name: "link", typeflag: tar.TypeSymlink, linkname: "../../etc/passwd"},
				{name: "bin/main.nabc", data: bytecode},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			legacyPath := filepath.Join(root, strings.ReplaceAll(test.name, " ", "-")+".nilax")
			writeLegacyTestArchive(t, legacyPath, test.members)

			outputPath := filepath.Join(root, strings.ReplaceAll(test.name, " ", "-")+"-out.nilax")
			_, err := ImportLegacyNilax(legacyPath, outputPath, nil, CanonicalNilaxOptions{})
			if err == nil {
				t.Fatal("unsafe legacy archive was accepted")
			}
			if !strings.Contains(err.Error(), "unsafe") && !strings.Contains(err.Error(), "non-regular") {
				t.Fatalf("err = %v, want unsafe/non-regular member error", err)
			}
			if _, statErr := os.Stat(outputPath); !os.IsNotExist(statErr) {
				t.Fatalf("output should not exist after rejection: %v", statErr)
			}
		})
	}
}
