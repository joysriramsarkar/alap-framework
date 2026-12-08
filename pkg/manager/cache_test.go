package manager

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArtifactCacheStoreSuccess(t *testing.T) {
	payload := []byte("cache payload bytes")
	reg := &fakeRegistry{data: payload}
	cache := NewArtifactCache(t.TempDir())
	artifact := Artifact{
		Name:      "@alap/ui-charts",
		Version:   "1.2.3",
		URL:       "https://example.invalid/ui-charts.tar.gz",
		Integrity: SHA256Integrity(payload).String(),
	}

	result, err := cache.Store(context.Background(), reg, artifact)
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	if result.Cached {
		t.Fatal("first Store reported Cached=true")
	}
	if result.Size != int64(len(payload)) {
		t.Fatalf("result size = %d, want %d", result.Size, len(payload))
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read cached file: %v", err)
	}
	if string(data) != string(payload) {
		t.Fatalf("cached contents = %q, want %q", data, payload)
	}
	if files := tempCacheFiles(t, cache.Dir); len(files) != 0 {
		t.Fatalf("temporary files left behind: %v", files)
	}

	again, err := cache.Store(context.Background(), reg, artifact)
	if err != nil {
		t.Fatalf("second Store: %v", err)
	}
	if !again.Cached {
		t.Fatal("second Store did not report Cached=true")
	}
	if got := reg.calls.Load(); got != 1 {
		t.Fatalf("registry calls = %d, want 1", got)
	}
}

func TestArtifactCacheHashMismatchLeavesNoFinalFile(t *testing.T) {
	reg := &fakeRegistry{data: []byte("tampered")}
	cache := NewArtifactCache(t.TempDir())
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.0.0",
		URL:       "https://example.invalid/demo.tar.gz",
		Integrity: SHA256Integrity([]byte("expected")).String(),
	}

	_, err := cache.Store(context.Background(), reg, artifact)
	if !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("Store error = %v, want ErrIntegrityMismatch", err)
	}

	final, pathErr := cache.ArtifactPath(artifact.Name, artifact.Version)
	if pathErr != nil {
		t.Fatal(pathErr)
	}
	if _, statErr := os.Stat(final); !os.IsNotExist(statErr) {
		t.Fatalf("final file exists after hash mismatch: %v", statErr)
	}
	if files := tempCacheFiles(t, cache.Dir); len(files) != 0 {
		t.Fatalf("temporary files left behind: %v", files)
	}
}

func TestArtifactCacheDownloadFailureLeavesNoFinalFile(t *testing.T) {
	reg := &fakeRegistry{err: errFakeRegistry}
	cache := NewArtifactCache(t.TempDir())
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.0.0",
		URL:       "https://example.invalid/demo.tar.gz",
		Integrity: SHA256Integrity([]byte("anything")).String(),
	}

	_, err := cache.Store(context.Background(), reg, artifact)
	if !errors.Is(err, errFakeRegistry) {
		t.Fatalf("Store error = %v, want errFakeRegistry", err)
	}

	final, pathErr := cache.ArtifactPath(artifact.Name, artifact.Version)
	if pathErr != nil {
		t.Fatal(pathErr)
	}
	if _, statErr := os.Stat(final); !os.IsNotExist(statErr) {
		t.Fatalf("final file exists after download failure: %v", statErr)
	}
	if files := tempCacheFiles(t, cache.Dir); len(files) != 0 {
		t.Fatalf("temporary files left behind: %v", files)
	}
}

func TestArtifactCacheRejectsTraversal(t *testing.T) {
	cache := NewArtifactCache(t.TempDir())
	reg := &fakeRegistry{data: []byte("x")}
	integrity := SHA256Integrity([]byte("x")).String()

	cases := []struct {
		name    string
		version string
		want    error
	}{
		{"../evil", "1.0.0", ErrUnsafePackageName},
		{"/absolute", "1.0.0", ErrUnsafePackageName},
		{"@scope/../../evil", "1.0.0", ErrUnsafePackageName},
		{"a/b", "1.0.0", ErrUnsafePackageName},
		{`foo\bar`, "1.0.0", ErrUnsafePackageName},
		{"..", "1.0.0", ErrUnsafePackageName},
		{"@scope/", "1.0.0", ErrUnsafePackageName},
		{"@scope/name/extra", "1.0.0", ErrUnsafePackageName},
		{"valid-name", "../1.0.0", ErrUnsafeVersion},
		{"valid-name", "1.0.0/evil", ErrUnsafeVersion},
		{"valid-name", "..", ErrUnsafeVersion},
		{"valid-name", "1.0.0\x00", ErrUnsafeVersion},
	}

	for _, tc := range cases {
		t.Run(tc.name+"@"+tc.version, func(t *testing.T) {
			_, err := cache.ArtifactPath(tc.name, tc.version)
			if !errors.Is(err, tc.want) {
				t.Fatalf("ArtifactPath error = %v, want %v", err, tc.want)
			}
			_, err = cache.Store(context.Background(), reg, Artifact{
				Name:      tc.name,
				Version:   tc.version,
				URL:       "https://example.invalid/x.tar.gz",
				Integrity: integrity,
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Store error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestArtifactCacheReplacesCorruptEntry(t *testing.T) {
	payload := []byte("fresh and valid")
	cache := NewArtifactCache(t.TempDir())
	artifact := Artifact{
		Name:      "demo",
		Version:   "2.0.0",
		URL:       "https://example.invalid/demo.tar.gz",
		Integrity: SHA256Integrity(payload).String(),
	}

	final, err := cache.ArtifactPath(artifact.Name, artifact.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(final, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &fakeRegistry{data: payload}
	result, err := cache.Store(context.Background(), reg, artifact)
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	if result.Cached {
		t.Fatal("corrupt entry was treated as a cache hit")
	}
	if reg.calls.Load() != 1 {
		t.Fatalf("registry calls = %d, want 1", reg.calls.Load())
	}
	data, err := os.ReadFile(final)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(payload) {
		t.Fatalf("cached contents = %q, want %q", data, payload)
	}
}

func TestArtifactCacheVerify(t *testing.T) {
	payload := []byte("verify me")
	cache := NewArtifactCache(t.TempDir())
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.0.0",
		URL:       "https://example.invalid/demo.tar.gz",
		Integrity: SHA256Integrity(payload).String(),
	}
	if _, err := cache.Store(context.Background(), &fakeRegistry{data: payload}, artifact); err != nil {
		t.Fatal(err)
	}
	if err := cache.Verify(artifact.Name, artifact.Version, SHA256Integrity(payload)); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := cache.Verify(artifact.Name, artifact.Version, SHA256Integrity([]byte("other"))); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("Verify error = %v, want ErrIntegrityMismatch", err)
	}
}

func TestVerifyArtifactFunction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.bin")
	payload := []byte("artifact on disk")
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := VerifyArtifact(path, SHA256Integrity(payload).String()); err != nil {
		t.Fatalf("VerifyArtifact SRI: %v", err)
	}
	hexDigest := hex.EncodeToString(SHA256Integrity(payload).Digests[0].Value)
	if err := VerifyArtifact(path, hexDigest); err != nil {
		t.Fatalf("VerifyArtifact bare hex: %v", err)
	}
	if err := VerifyArtifact(path, "sha256:"+hexDigest); err != nil {
		t.Fatalf("VerifyArtifact prefixed hex: %v", err)
	}
	if err := VerifyArtifact(path, SHA256Integrity([]byte("other")).String()); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("VerifyArtifact mismatch = %v, want ErrIntegrityMismatch", err)
	}
	if err := VerifyArtifact(path, UnresolvedIntegrity); !errors.Is(err, ErrUnresolvedIntegrity) {
		t.Fatalf("VerifyArtifact unresolved = %v, want ErrUnresolvedIntegrity", err)
	}
}

func tempCacheFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".nilpm-") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk cache: %v", err)
	}
	return files
}
