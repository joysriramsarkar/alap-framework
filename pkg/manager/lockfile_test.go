package manager

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLockfileRoundTrip(t *testing.T) {
	payload := []byte("lockfile payload")
	hexDigest := hex.EncodeToString(SHA256Integrity(payload).Digests[0].Value)

	lock := &Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages: map[string]PackageLock{
			"@alap/ui-charts": {
				Version:   "1.2.0",
				Resolved:  "https://example.com/ui-charts-1.2.0.tar.gz",
				Integrity: SHA256Integrity(payload).String(),
			},
			"plain-package": {
				Version:   "0.1.0",
				Resolved:  "https://example.com/plain-package-0.1.0.tar.gz",
				Integrity: hexDigest,
			},
		},
	}

	path := filepath.Join(t.TempDir(), "alap.lock")
	if err := lock.Write(path); err != nil {
		t.Fatalf("Write: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"@alap/ui-charts":`) {
		t.Fatalf("lockfile did not quote the scoped package name:\n%s", raw)
	}

	got, err := ReadLockfile(path)
	if err != nil {
		t.Fatalf("ReadLockfile: %v", err)
	}
	if !reflect.DeepEqual(got, lock) {
		t.Fatalf("round trip mismatch:\n got: %#v\nwant: %#v", got, lock)
	}
	if err := VerifyLockfile(got); err != nil {
		t.Fatalf("VerifyLockfile: %v", err)
	}
}

func TestReadLockfileLegacyUnquoted(t *testing.T) {
	payload := []byte("legacy")
	integrity := SHA256Integrity(payload).String()
	content := "# alap.lock\nlockfile_version: 1\ngenerated_at: \"2026-01-02T03:04:05Z\"\npackages:\n" +
		"  legacy-pkg:\n    version: '1.0.0'\n    resolved: https://example.com/legacy.tar.gz\n    integrity: " + integrity + "\n"

	path := filepath.Join(t.TempDir(), "alap.lock")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := ReadLockfile(path)
	if err != nil {
		t.Fatalf("ReadLockfile: %v", err)
	}
	pkg, ok := lock.Packages["legacy-pkg"]
	if !ok {
		t.Fatal("legacy-pkg missing")
	}
	if pkg.Version != "1.0.0" || pkg.Resolved != "https://example.com/legacy.tar.gz" || pkg.Integrity != integrity {
		t.Fatalf("legacy package = %#v", pkg)
	}
	if err := VerifyLockfile(lock); err != nil {
		t.Fatalf("VerifyLockfile legacy: %v", err)
	}
}

func TestVerifyLockfileFailures(t *testing.T) {
	payload := []byte("lockfile verify")
	validIntegrity := SHA256Integrity(payload).String()

	base := func() *Lockfile {
		return &Lockfile{
			LockfileVersion: CurrentLockfileVersion,
			GeneratedAt:     "2026-12-08T00:00:00Z",
			Packages: map[string]PackageLock{
				"demo": {
					Version:   "1.0.0",
					Resolved:  "https://example.com/demo-1.0.0.tar.gz",
					Integrity: validIntegrity,
				},
			},
		}
	}

	cases := []struct {
		name   string
		mutate func(*Lockfile)
		want   error
	}{
		{"zero version", func(l *Lockfile) { l.LockfileVersion = 0 }, nil},
		{"missing generatedAt", func(l *Lockfile) { l.GeneratedAt = "" }, nil},
		{"unsafe package name", func(l *Lockfile) {
			delete(l.Packages, "demo")
			l.Packages["../evil"] = PackageLock{Version: "1.0.0", Resolved: "https://example.com/x", Integrity: validIntegrity}
		}, ErrUnsafePackageName},
		{"unsafe version", func(l *Lockfile) {
			pkg := l.Packages["demo"]
			pkg.Version = "../1.0.0"
			l.Packages["demo"] = pkg
		}, ErrUnsafeVersion},
		{"missing resolved", func(l *Lockfile) {
			pkg := l.Packages["demo"]
			pkg.Resolved = ""
			l.Packages["demo"] = pkg
		}, ErrInvalidArtifactURL},
		{"non-http resolved", func(l *Lockfile) {
			pkg := l.Packages["demo"]
			pkg.Resolved = "ftp://example.com/demo.tar.gz"
			l.Packages["demo"] = pkg
		}, ErrInvalidArtifactURL},
		{"unresolved integrity", func(l *Lockfile) {
			pkg := l.Packages["demo"]
			pkg.Integrity = UnresolvedIntegrity
			l.Packages["demo"] = pkg
		}, ErrUnresolvedIntegrity},
		{"invalid integrity", func(l *Lockfile) {
			pkg := l.Packages["demo"]
			pkg.Integrity = "sha256-not-valid!!"
			l.Packages["demo"] = pkg
		}, ErrInvalidIntegrity},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lock := base()
			tc.mutate(lock)
			err := VerifyLockfile(lock)
			if err == nil {
				t.Fatal("VerifyLockfile returned nil")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("VerifyLockfile error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestInstallFromLockDownloadsThenCaches(t *testing.T) {
	payloads := map[string][]byte{
		"/a.tar.gz": []byte("alpha artifact bytes"),
		"/b.tar.gz": []byte("beta artifact bytes"),
	}
	var serverHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHits.Add(1)
		payload, ok := payloads[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	project := t.TempDir()
	lock := &Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages: map[string]PackageLock{
			"@alap/a": {
				Version:   "1.0.0",
				Resolved:  server.URL + "/a.tar.gz",
				Integrity: SHA256Integrity(payloads["/a.tar.gz"]).String(),
			},
			"b-package": {
				Version:   "2.0.0",
				Resolved:  server.URL + "/b.tar.gz",
				Integrity: SHA256Integrity(payloads["/b.tar.gz"]).String(),
			},
		},
	}
	if err := lock.Write(filepath.Join(project, "alap.lock")); err != nil {
		t.Fatal(err)
	}

	pm := New(project)
	reg := NewHTTPRegistry(server.Client())

	report, err := pm.InstallFromLock(context.Background(), reg)
	if err != nil {
		t.Fatalf("InstallFromLock: %v", err)
	}
	if report.Downloaded != 2 || report.Cached != 0 || report.Failed != 0 || len(report.Results) != 2 {
		t.Fatalf("first report = %#v", report)
	}
	for _, result := range report.Results {
		if result.Status != InstallStatusDownloaded {
			t.Fatalf("%s status = %s, want downloaded", result.Package, result.Status)
		}
		if _, err := os.Stat(result.Path); err != nil {
			t.Fatalf("%s cache file: %v", result.Package, err)
		}
	}
	if got := serverHits.Load(); got != 2 {
		t.Fatalf("server hits after first install = %d, want 2", got)
	}

	report, err = pm.InstallFromLock(context.Background(), reg)
	if err != nil {
		t.Fatalf("second InstallFromLock: %v", err)
	}
	if report.Downloaded != 0 || report.Cached != 2 || report.Failed != 0 {
		t.Fatalf("second report = %#v", report)
	}
	if got := serverHits.Load(); got != 2 {
		t.Fatalf("server hits after cached install = %d, want 2", got)
	}
}

func TestInstallFromLockReportsPerPackageFailure(t *testing.T) {
	goodPayload := []byte("good artifact")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good.tar.gz" {
			_, _ = w.Write(goodPayload)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	project := t.TempDir()
	lock := &Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages: map[string]PackageLock{
			"good": {
				Version:   "1.0.0",
				Resolved:  server.URL + "/good.tar.gz",
				Integrity: SHA256Integrity(goodPayload).String(),
			},
			"bad": {
				Version:   "1.0.0",
				Resolved:  server.URL + "/bad.tar.gz",
				Integrity: SHA256Integrity([]byte("missing")).String(),
			},
		},
	}
	if err := lock.Write(filepath.Join(project, "alap.lock")); err != nil {
		t.Fatal(err)
	}

	pm := New(project)
	report, err := pm.InstallFromLock(context.Background(), NewHTTPRegistry(server.Client()))
	if !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("InstallFromLock error = %v, want ErrHTTPStatus", err)
	}
	if report == nil {
		t.Fatal("InstallFromLock returned a nil report for a per-package failure")
	}
	if report.Downloaded != 1 || report.Failed != 1 || report.OK() {
		t.Fatalf("report = %#v", report)
	}
	statuses := make(map[string]InstallStatus)
	for _, result := range report.Results {
		statuses[result.Package] = result.Status
	}
	if statuses["good"] != InstallStatusDownloaded || statuses["bad"] != InstallStatusFailed {
		t.Fatalf("statuses = %#v", statuses)
	}
}

func TestInstallFromLockRejectsUnresolvedLegacyLockfile(t *testing.T) {
	project := t.TempDir()
	lock := &Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages: map[string]PackageLock{
			"demo": {
				Version:   "1.0.0",
				Resolved:  "https://example.com/demo.tar.gz",
				Integrity: UnresolvedIntegrity,
			},
		},
	}
	if err := lock.Write(filepath.Join(project, "alap.lock")); err != nil {
		t.Fatal(err)
	}

	pm := New(project)
	report, err := pm.InstallFromLock(context.Background(), &fakeRegistry{data: []byte("x")})
	if report != nil {
		t.Fatalf("report = %#v, want nil for invalid lockfile", report)
	}
	if !errors.Is(err, ErrUnresolvedIntegrity) {
		t.Fatalf("InstallFromLock error = %v, want ErrUnresolvedIntegrity", err)
	}
}

func TestInstallFromLockContextCancellation(t *testing.T) {
	payload := []byte("context payload")
	project := t.TempDir()
	lock := &Lockfile{
		LockfileVersion: CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages: map[string]PackageLock{
			"demo": {
				Version:   "1.0.0",
				Resolved:  "https://example.com/demo.tar.gz",
				Integrity: SHA256Integrity(payload).String(),
			},
		},
	}
	if err := lock.Write(filepath.Join(project, "alap.lock")); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pm := New(project)
	report, err := pm.InstallFromLock(ctx, &fakeRegistry{data: payload})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("InstallFromLock error = %v, want context.Canceled", err)
	}
	if report.Skipped != 1 || report.Downloaded != 0 || report.OK() {
		t.Fatalf("report = %#v", report)
	}
}

func TestInstallPreservesRealLockEntriesAndClearsPlaceholders(t *testing.T) {
	payload := []byte("preserved artifact")
	integrity := SHA256Integrity(payload).String()

	t.Run("preserves resolved and integrity", func(t *testing.T) {
		project := t.TempDir()
		manifest := "name: app\nversion: 0.1.0\ndependencies:\n  demo: \"^1.2.0\"\n"
		if err := os.WriteFile(filepath.Join(project, "alap.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		existing := &Lockfile{
			LockfileVersion: CurrentLockfileVersion,
			GeneratedAt:     "2026-01-01T00:00:00Z",
			Packages: map[string]PackageLock{
				"demo": {
					Version:   "1.2.3",
					Resolved:  "https://example.com/demo-1.2.3.tar.gz",
					Integrity: integrity,
				},
			},
		}
		if err := existing.Write(filepath.Join(project, "alap.lock")); err != nil {
			t.Fatal(err)
		}

		pm := New(project)
		if err := pm.Install(); err != nil {
			t.Fatalf("Install: %v", err)
		}
		got, err := pm.ReadLockfile()
		if err != nil {
			t.Fatal(err)
		}
		pkg := got.Packages["demo"]
		if pkg.Resolved != "https://example.com/demo-1.2.3.tar.gz" || pkg.Integrity != integrity || pkg.Version != "1.2.3" {
			t.Fatalf("resolved entry was not preserved: %#v", pkg)
		}
	})

	t.Run("clears fabricated placeholder", func(t *testing.T) {
		project := t.TempDir()
		manifest := "name: app\nversion: 0.1.0\ndependencies:\n  demo: \"^1.2.0\"\n"
		if err := os.WriteFile(filepath.Join(project, "alap.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		existing := &Lockfile{
			LockfileVersion: CurrentLockfileVersion,
			GeneratedAt:     "2026-01-01T00:00:00Z",
			Packages: map[string]PackageLock{
				"demo": {
					Version:   "1.2.0",
					Resolved:  "https://pkg.alap.io/demo/-/demo-1.2.0.tar.gz",
					Integrity: UnresolvedIntegrity,
				},
			},
		}
		if err := existing.Write(filepath.Join(project, "alap.lock")); err != nil {
			t.Fatal(err)
		}

		pm := New(project)
		if err := pm.Install(); err != nil {
			t.Fatalf("Install: %v", err)
		}
		got, err := pm.ReadLockfile()
		if err != nil {
			t.Fatal(err)
		}
		pkg := got.Packages["demo"]
		if pkg.Resolved != "" || pkg.Integrity != UnresolvedIntegrity {
			t.Fatalf("placeholder was not cleared: %#v", pkg)
		}
	})
}
