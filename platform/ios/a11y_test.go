package ios

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readIOSGenerated(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(raw)
}

// TestGeneratedIOSAccessibilityHooks checks the native Swift accessibility
// helper emitted into the scaffold. It asserts meaningful symbols and UIKit
// usage rather than exact whitespace.
func TestGeneratedIOSAccessibilityHooks(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))
	path := filepath.Join(tempDir, "ios", adapter.AppName, "Sources", "AlapAccessibility.swift")

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected generated file %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatal("AlapAccessibility.swift is empty")
	}

	swift := readIOSGenerated(t, path)
	for _, want := range []string{
		"import UIKit",
		"enum AlapAccessibility",
		"static func announce(_ text: String, assertive: Bool = false)",
		"UIAccessibility.post(notification: .announcement",
		"static func describe(",
		"UIView",
		"isAccessibilityElement",
		"accessibilityLabel",
		"accessibilityHint",
		"accessibilityTraits",
		"UIAccessibilityTraits",
	} {
		if !strings.Contains(swift, want) {
			t.Errorf("AlapAccessibility.swift missing %q", want)
		}
	}
	if !strings.Contains(swift, "SCAFFOLD ONLY") {
		t.Error("AlapAccessibility.swift must be labelled as a scaffold-only hook")
	}
	for _, overclaim := range []string{
		"screen-reader bridge is complete",
		"full accessibility bridge",
		"NilLang UI is rendered natively",
	} {
		if strings.Contains(swift, overclaim) {
			t.Errorf("AlapAccessibility.swift contains an overclaim %q", overclaim)
		}
	}
}

func TestIOSFallbackViewControllerWiresAccessibility(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))
	vcPath := filepath.Join(tempDir, "ios", adapter.AppName, "AlapViewController.swift")
	vc := readIOSGenerated(t, vcPath)

	for _, want := range []string{
		`titleLabel.accessibilityIdentifier = "alap_scaffold_title"`,
		`subtitleLabel.accessibilityIdentifier = "alap_scaffold_fallback_status"`,
		"AlapAccessibility.describe(titleLabel",
		"AlapAccessibility.describe(",
		`label: "Scaffold UI. NABC runtime not connected."`,
		"AlapAccessibility.describe(button",
		"AlapAccessibility.announce(",
		"Alap scaffold shown. Native runtime not connected.",
	} {
		if !strings.Contains(vc, want) {
			t.Errorf("AlapViewController.swift accessibility wiring missing %q", want)
		}
	}
	// The hook must describe the scaffold, not claim that NABC execution
	// happened.
	if strings.Contains(vc, "NABC executed successfully") {
		t.Error("AlapViewController.swift must not claim NABC execution")
	}
}

func TestIOSProjectYMLIncludesAccessibilitySources(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))

	yml := readIOSGenerated(t, filepath.Join(tempDir, "project.yml"))
	for _, want := range []string{
		"path: ios/" + adapter.AppName + "/Sources",
		"- Sources",
	} {
		if !strings.Contains(yml, want) {
			t.Errorf("project.yml missing accessibility source wiring %q", want)
		}
	}

	if err := ValidateProject(tempDir); err != nil {
		t.Fatalf("generated scaffold should validate with accessibility sources: %v", err)
	}
}

func TestValidateProjectRejectsMissingAccessibilitySwift(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))
	path := filepath.Join(tempDir, "ios", adapter.AppName, "Sources", "AlapAccessibility.swift")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without AlapAccessibility.swift")
	}
}

func TestValidateProjectRejectsAccessibilityWithoutAnnouncement(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))
	path := filepath.Join(tempDir, "ios", adapter.AppName, "Sources", "AlapAccessibility.swift")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw), "notification: .announcement", "notification: .layoutChanged", 1)
	if broken == string(raw) {
		t.Fatal("test fixture did not contain an announcement notification")
	}
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without a UIAccessibility announcement")
	}
}
