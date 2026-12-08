package onuron

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseManifestPermissionsBasic(t *testing.T) {
	manifest := []byte(`[NilAx]
Name = Demo
Version = 1.0.0
Permissions = storage.read, notifications, sensors, network
DisplayServer = wayland
`)
	got, err := ParseManifestPermissions(manifest)
	if err != nil {
		t.Fatalf("ParseManifestPermissions failed: %v", err)
	}
	want := []string{"storage.read", "notifications", "sensors", "network"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("permissions = %v, want %v", got, want)
	}
}

func TestParseManifestPermissionsToleratesFormatting(t *testing.T) {
	manifest := []byte("\r\n; comment\r\n# another\r\n[NilAx]\r\nName = Demo\r\n" +
		"Permissions = \"storage.read\", notifications # inline comment\r\n" +
		"Permissions = sensors, notifications\r\n" +
		"[NilBus]\r\nPermissions = ignored.value\r\n" +
		"[NilAx]\r\npermissions = network\r\n")
	got, err := ParseManifestPermissions(manifest)
	if err != nil {
		t.Fatalf("ParseManifestPermissions failed: %v", err)
	}
	want := []string{"storage.read", "notifications", "sensors", "network"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("permissions = %v, want %v", got, want)
	}
}

func TestParseManifestPermissionsAbsent(t *testing.T) {
	cases := [][]byte{
		nil,
		[]byte{},
		[]byte("[NilAx]\nName = Demo\n"),
		[]byte("[Other]\nPermissions = network\n"),
		[]byte("[NilAx]\nPermissions =\n"),
	}
	for _, manifest := range cases {
		got, err := ParseManifestPermissions(manifest)
		if err != nil {
			t.Fatalf("ParseManifestPermissions(%q) failed: %v", manifest, err)
		}
		if len(got) != 0 {
			t.Fatalf("ParseManifestPermissions(%q) = %v, want none", manifest, got)
		}
	}
}

func TestParseManifestPermissionsRejectsInvalidNames(t *testing.T) {
	cases := [][]byte{
		[]byte("[NilAx]\nPermissions = storage.read, bad capability\n"),
		[]byte("[NilAx]\nPermissions = 1nope\n"),
		[]byte("[NilAx]\nPermissions = ../escape\n"),
	}
	for _, manifest := range cases {
		if _, err := ParseManifestPermissions(manifest); err == nil {
			t.Fatalf("expected invalid permission error for %q", manifest)
		}
	}

	if _, err := ParseManifestPermissions([]byte("[NilAx\nPermissions = network\n")); err == nil {
		t.Fatal("expected malformed section header error")
	}
}

func TestParseManifestPermissionsFromGeneratedProject(t *testing.T) {
	outputDir := t.TempDir()
	adapter := New()
	if err := adapter.GenerateProject(outputDir, []byte("NABC")); err != nil {
		t.Fatalf("GenerateProject failed: %v", err)
	}

	manifestPath := filepath.Join(outputDir, "onuron", "app.alapmanifest")
	got, err := ParseManifestPermissionsFile(manifestPath)
	if err != nil {
		t.Fatalf("ParseManifestPermissionsFile failed: %v", err)
	}
	want := []string{"storage.read", "notifications", "sensors", "network"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("permissions = %v, want %v", got, want)
	}
}

func TestApplyManifestPermissionsFile(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "app.alapmanifest")
	if err := os.WriteFile(manifestPath, []byte("[NilAx]\nPermissions = notifications\n"), 0o644); err != nil {
		t.Fatalf("writing manifest: %v", err)
	}

	adapter := New()
	adapter.SetCapabilityProvider(&grantingCapabilityProvider{granted: make(map[string]bool)})
	if err := adapter.ApplyManifestPermissionsFile(manifestPath); err != nil {
		t.Fatalf("ApplyManifestPermissionsFile failed: %v", err)
	}
	if got, want := adapter.Capabilities(), []string{"notifications"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}

	missing := filepath.Join(dir, "missing.alapmanifest")
	if err := adapter.ApplyManifestPermissionsFile(missing); err == nil {
		t.Fatal("expected error for missing manifest file")
	} else if !strings.Contains(err.Error(), "reading manifest") {
		t.Fatalf("expected clear read error, got %v", err)
	}
}
