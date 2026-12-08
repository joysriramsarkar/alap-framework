package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type archiveEntry struct {
	name     string
	mode     int64
	typeflag byte
	body     []byte
	linkname string
}

func makeTarGz(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		body := entry.body
		size := int64(len(body))
		if typeflag == tar.TypeDir || typeflag == tar.TypeSymlink || typeflag == tar.TypeLink {
			body = nil
			size = 0
		}
		header := &tar.Header{
			Name:     entry.name,
			Mode:     entry.mode,
			Typeflag: typeflag,
			Size:     size,
			Linkname: entry.linkname,
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("WriteHeader(%q): %v", entry.name, err)
		}
		if size > 0 {
			if _, err := tarWriter.Write(body); err != nil {
				t.Fatalf("Write(%q): %v", entry.name, err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buffer.Bytes()
}

func assertNoStagingLeftovers(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", parent, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nilpm-extract-") {
			t.Errorf("staging directory left behind: %s", entry.Name())
		}
	}
}

func TestExtractTarGzValidAtomic(t *testing.T) {
	payload := makeTarGz(t, []archiveEntry{
		{name: "pkg/", mode: 0o750, typeflag: tar.TypeDir},
		{name: "pkg/main.nil", mode: 0o640, body: []byte("function main(): void {}")},
		{name: "pkg/run.sh", mode: 0o755, body: []byte("#!/bin/sh\n")},
		{name: "pkg/nested/deep.txt", mode: 0o600, body: []byte("deep")},
	})

	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	result, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{})
	if err != nil {
		t.Fatalf("ExtractTarGz: %v", err)
	}
	if result.Target != target {
		t.Errorf("Target = %q, want %q", result.Target, target)
	}
	if result.Files != 3 || result.Directories != 1 {
		t.Errorf("files/dirs = %d/%d, want 3/1", result.Files, result.Directories)
	}

	content, err := os.ReadFile(filepath.Join(target, "pkg", "main.nil"))
	if err != nil {
		t.Fatalf("read extracted file: %v", err)
	}
	if string(content) != "function main(): void {}" {
		t.Errorf("extracted content = %q", content)
	}

	fileInfo, err := os.Stat(filepath.Join(target, "pkg", "main.nil"))
	if err != nil {
		t.Fatal(err)
	}
	scriptInfo, err := os.Stat(filepath.Join(target, "pkg", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(filepath.Join(target, "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows does not preserve Unix permission bits; content and atomicity are
	// still verified there. The mode assertions run on Unix filesystems.
	if runtime.GOOS != "windows" {
		if fileInfo.Mode().Perm() != 0o640 {
			t.Errorf("file mode = %o, want 640", fileInfo.Mode().Perm())
		}
		if scriptInfo.Mode().Perm() != 0o755 {
			t.Errorf("script mode = %o, want 755", scriptInfo.Mode().Perm())
		}
		if dirInfo.Mode().Perm() != 0o750 {
			t.Errorf("dir mode = %o, want 750", dirInfo.Mode().Perm())
		}
	}

	assertNoStagingLeftovers(t, parent)
}

func TestExtractTarGzStripsSetuid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not represent Unix setuid/permission bits")
	}
	payload := makeTarGz(t, []archiveEntry{
		{name: "binary", mode: 0o4755, body: []byte("bin")},
	})
	target := filepath.Join(t.TempDir(), "out")
	if _, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{}); err != nil {
		t.Fatalf("ExtractTarGz: %v", err)
	}
	info, err := os.Stat(filepath.Join(target, "binary"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("setuid mode not stripped: %o", info.Mode().Perm())
	}
	if info.Mode()&os.ModeSetuid != 0 {
		t.Errorf("setuid bit survived extraction")
	}
}

func TestExtractTarGzRejectsTraversal(t *testing.T) {
	cases := []string{
		"../evil.txt",
		"/absolute.txt",
		"a/../../evil.txt",
		`..\evil.txt`,
		`C:\evil.txt`,
	}
	for _, name := range cases {
		t.Run(strings.ReplaceAll(name, string(filepath.Separator), "_"), func(t *testing.T) {
			payload := makeTarGz(t, []archiveEntry{
				{name: name, mode: 0o644, body: []byte("evil")},
			})
			parent := t.TempDir()
			target := filepath.Join(parent, "out")
			_, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{})
			if !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Fatalf("expected ErrUnsafeArchiveEntry for %q, got %v", name, err)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("target was created for unsafe archive")
			}
			assertNoStagingLeftovers(t, parent)
		})
	}

	if _, err := sanitizeArchivePath("a\x00b"); !errors.Is(err, ErrUnsafeArchiveEntry) {
		t.Errorf("expected NUL-byte path rejection, got %v", err)
	}
}

func TestExtractTarGzRejectsLinksAndDevices(t *testing.T) {
	cases := []struct {
		name     string
		typeflag byte
	}{
		{"symlink", tar.TypeSymlink},
		{"hardlink", tar.TypeLink},
		{"char-device", tar.TypeChar},
		{"block-device", tar.TypeBlock},
		{"fifo", tar.TypeFifo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := makeTarGz(t, []archiveEntry{
				{name: "entry", mode: 0o644, typeflag: tc.typeflag, linkname: "target"},
			})
			parent := t.TempDir()
			target := filepath.Join(parent, "out")
			_, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{})
			if !errors.Is(err, ErrUnsupportedArchiveEntry) {
				t.Fatalf("expected ErrUnsupportedArchiveEntry for %s, got %v", tc.name, err)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("target was created for unsupported archive")
			}
			assertNoStagingLeftovers(t, parent)
		})
	}
}

func TestExtractTarGzRejectsDuplicates(t *testing.T) {
	payload := makeTarGz(t, []archiveEntry{
		{name: "dir/file.txt", mode: 0o644, body: []byte("one")},
		{name: "dir/./file.txt", mode: 0o644, body: []byte("two")},
	})
	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	_, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{})
	if !errors.Is(err, ErrDuplicateArchiveEntry) {
		t.Fatalf("expected ErrDuplicateArchiveEntry, got %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("target was created for duplicate archive")
	}
	assertNoStagingLeftovers(t, parent)
}

func TestExtractTarGzSizeLimitsAndCleanup(t *testing.T) {
	entryPayload := makeTarGz(t, []archiveEntry{
		{name: "big.bin", mode: 0o644, body: []byte("12345")},
	})
	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	_, err := ExtractTarGz(bytes.NewReader(entryPayload), target, ExtractOptions{MaxEntryBytes: 4})
	if !errors.Is(err, ErrArchiveEntryTooLarge) {
		t.Fatalf("expected ErrArchiveEntryTooLarge, got %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("target was created for oversized entry")
	}
	assertNoStagingLeftovers(t, parent)

	totalPayload := makeTarGz(t, []archiveEntry{
		{name: "one.bin", mode: 0o644, body: []byte("123")},
		{name: "two.bin", mode: 0o644, body: []byte("456")},
	})
	parent = t.TempDir()
	target = filepath.Join(parent, "out")
	_, err = ExtractTarGz(bytes.NewReader(totalPayload), target, ExtractOptions{MaxTotalBytes: 5})
	if !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge, got %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("target was created for oversized archive")
	}
	assertNoStagingLeftovers(t, parent)
}

func TestExtractTarGzAllowlist(t *testing.T) {
	payload := makeTarGz(t, []archiveEntry{
		{name: "keep.txt", mode: 0o644, body: []byte("keep")},
		{name: "secret.txt", mode: 0o644, body: []byte("secret")},
	})
	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	_, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{Allowlist: []string{"keep.txt"}})
	if !errors.Is(err, ErrArchiveEntryNotAllowed) {
		t.Fatalf("expected ErrArchiveEntryNotAllowed, got %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("target was created for disallowed entry")
	}
	assertNoStagingLeftovers(t, parent)

	allowedPayload := makeTarGz(t, []archiveEntry{
		{name: "dir/", mode: 0o755, typeflag: tar.TypeDir},
		{name: "dir/keep.txt", mode: 0o644, body: []byte("keep")},
	})
	target = filepath.Join(t.TempDir(), "out")
	if _, err := ExtractTarGz(bytes.NewReader(allowedPayload), target, ExtractOptions{Allowlist: []string{"dir/keep.txt"}}); err != nil {
		t.Fatalf("allowlisted extraction failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "dir", "keep.txt")); err != nil {
		t.Errorf("allowlisted file missing: %v", err)
	}
}

func TestExtractTarGzExistingTargetAndInvalidInput(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := makeTarGz(t, []archiveEntry{
		{name: "file.txt", mode: 0o644, body: []byte("x")},
	})
	if _, err := ExtractTarGz(bytes.NewReader(payload), target, ExtractOptions{}); !errors.Is(err, ErrArchiveTargetExists) {
		t.Errorf("expected ErrArchiveTargetExists, got %v", err)
	}

	badTarget := filepath.Join(t.TempDir(), "out")
	if _, err := ExtractTarGz(bytes.NewReader([]byte("not gzip")), badTarget, ExtractOptions{}); !errors.Is(err, ErrInvalidArchive) {
		t.Errorf("expected ErrInvalidArchive, got %v", err)
	}
	if _, err := ExtractTarGz(nil, badTarget, ExtractOptions{}); err == nil {
		t.Error("nil reader unexpectedly succeeded")
	}
}

func TestPackageInstaller(t *testing.T) {
	archive := makeTarGz(t, []archiveEntry{
		{name: "pkg/", mode: 0o755, typeflag: tar.TypeDir},
		{name: "pkg/index.nil", mode: 0o644, body: []byte("package demo")},
	})
	integrity := SHA256Integrity(archive).String()
	artifact := Artifact{
		URL:       "https://example.com/demo-1.0.0.tar.gz",
		Integrity: integrity,
	}
	registry := &fakeRegistry{data: archive}
	cache := NewArtifactCache(filepath.Join(t.TempDir(), "cache"))
	installer := NewPackageInstaller(registry, cache)

	target := filepath.Join(t.TempDir(), "installed")
	result, err := installer.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  artifact,
		TargetDir: target,
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if result.Cache.Cached {
		t.Error("first install should not be a cache hit")
	}
	if result.Extract.Files != 1 {
		t.Errorf("extracted files = %d, want 1", result.Extract.Files)
	}
	content, err := os.ReadFile(filepath.Join(target, "pkg", "index.nil"))
	if err != nil || string(content) != "package demo" {
		t.Errorf("installed content = %q, err = %v", content, err)
	}

	// A second install from the same cache is still verified and extracted.
	secondTarget := filepath.Join(t.TempDir(), "installed2")
	if _, err := installer.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  artifact,
		TargetDir: secondTarget,
	}); err != nil {
		t.Fatalf("cached Install: %v", err)
	}

	// Missing integrity fails closed before extraction.
	missingIntegrityTarget := filepath.Join(t.TempDir(), "missing-integrity")
	if _, err := installer.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  Artifact{URL: artifact.URL},
		TargetDir: missingIntegrityTarget,
	}); !errors.Is(err, ErrUnresolvedIntegrity) {
		t.Errorf("expected ErrUnresolvedIntegrity, got %v", err)
	}
	if _, err := os.Stat(missingIntegrityTarget); !os.IsNotExist(err) {
		t.Error("target created despite unresolved integrity")
	}
}

func TestPackageInstallerSignature(t *testing.T) {
	archive := makeTarGz(t, []archiveEntry{
		{name: "main.nil", mode: 0o644, body: []byte("main")},
	})
	integrity := SHA256Integrity(archive).String()
	artifact := Artifact{
		URL:       "https://example.com/demo-1.0.0.tar.gz",
		Integrity: integrity,
	}

	publicKey, privateKey := testSigningKey(t)
	trust := NewTrustStore()
	if err := trust.AddKey("publisher", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	signature, err := SignData("publisher", privateKey, archive)
	if err != nil {
		t.Fatalf("SignData: %v", err)
	}

	registry := &fakeRegistry{data: archive}
	installer := NewPackageInstaller(registry, NewArtifactCache(filepath.Join(t.TempDir(), "cache")))
	installer.TrustStore = trust

	target := filepath.Join(t.TempDir(), "signed")
	if _, err := installer.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  artifact,
		Signature: signature,
		TargetDir: target,
	}); err != nil {
		t.Fatalf("signed Install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "main.nil")); err != nil {
		t.Errorf("signed package not extracted: %v", err)
	}

	_, wrongPrivate := testSigningKey(t)
	badSignature, err := SignData("publisher", wrongPrivate, archive)
	if err != nil {
		t.Fatalf("SignData wrong key: %v", err)
	}
	badTarget := filepath.Join(t.TempDir(), "bad-signature")
	_, err = installer.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  artifact,
		Signature: badSignature,
		TargetDir: badTarget,
	})
	if !errors.Is(err, ErrSignatureVerification) {
		t.Fatalf("expected ErrSignatureVerification, got %v", err)
	}
	if _, err := os.Stat(badTarget); !os.IsNotExist(err) {
		t.Error("target created despite bad signature")
	}

	noTrustTarget := filepath.Join(t.TempDir(), "no-trust")
	unsignedInstaller := NewPackageInstaller(registry, NewArtifactCache(filepath.Join(t.TempDir(), "cache2")))
	_, err = unsignedInstaller.Install(context.Background(), InstallRequest{
		Name:      "demo",
		Version:   "1.0.0",
		Artifact:  artifact,
		Signature: signature,
		TargetDir: noTrustTarget,
	})
	if !errors.Is(err, ErrNilTrustStore) {
		t.Fatalf("expected ErrNilTrustStore, got %v", err)
	}
}
