package android

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGeneratedAndroidAccessibilityHooks checks the native accessibility helper
// emitted into the scaffold. It asserts meaningful symbols, not whitespace: the
// generated Kotlin must compile in the existing Gradle CI gate.
func TestGeneratedAndroidAccessibilityHooks(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))

	a11y := readGenerated(t, tempDir, "app/src/main/java/io/alap/app/AlapAccessibility.kt")
	for _, want := range []string{
		"package io.alap.app",
		"import android.content.Context",
		"import android.view.View",
		"import android.view.accessibility.AccessibilityEvent",
		"import android.view.accessibility.AccessibilityManager",
		"object AlapAccessibility",
		"fun announce(context: Context, text: String, assertive: Boolean = false): Boolean",
		"AccessibilityEvent.TYPE_ANNOUNCEMENT",
		"AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED",
		"manager.isEnabled",
		"fun describe(view: View, label: String, hint: String? = null)",
		"contentDescription",
		"IMPORTANT_FOR_ACCESSIBILITY_YES",
		"fun markLiveRegion(view: View, assertive: Boolean = false)",
		"class AlapLiveRegion",
	} {
		if !strings.Contains(a11y, want) {
			t.Errorf("AlapAccessibility.kt missing %q", want)
		}
	}

	if !strings.Contains(a11y, "SCAFFOLD ONLY") {
		t.Error("AlapAccessibility.kt must be labelled as a scaffold-only hook")
	}
	// The generated hook must not claim to be a full screen-reader bridge.
	for _, overclaim := range []string{
		"screen-reader bridge is complete",
		"full accessibility bridge",
		"NilLang UI is rendered natively",
	} {
		if strings.Contains(a11y, overclaim) {
			t.Errorf("AlapAccessibility.kt contains an overclaim %q", overclaim)
		}
	}

	activity := readGenerated(t, tempDir, "app/src/main/java/io/alap/app/AlapActivity.kt")
	for _, want := range []string{
		"const val FALLBACK_A11Y_LABEL",
		"const val FALLBACK_A11Y_STATUS",
		"AlapAccessibility.describe(statusText, FALLBACK_A11Y_LABEL)",
		"AlapAccessibility.markLiveRegion(statusText)",
		"AlapAccessibility.announce(this, FALLBACK_A11Y_STATUS)",
	} {
		if !strings.Contains(activity, want) {
			t.Errorf("AlapActivity.kt accessibility wiring missing %q", want)
		}
	}

	// The announcement must stay a scaffold status, not a fabricated execution
	// claim.
	if strings.Contains(activity, "NilLang UI rendered") && !strings.Contains(activity, "no NilLang UI is rendered") {
		t.Error("AlapActivity.kt must not claim that a NilLang UI was rendered")
	}
}

func TestGeneratedAndroidAccessibilityNeedsNoManifestPermission(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	manifest := readGenerated(t, tempDir, "app/src/main/AndroidManifest.xml")

	for _, forbidden := range []string{
		"BIND_ACCESSIBILITY_SERVICE",
		"android.permission.ACCESSIBILITY",
	} {
		if strings.Contains(manifest, forbidden) {
			t.Errorf("AndroidManifest.xml must not request accessibility permission %q", forbidden)
		}
	}
}

func TestValidateProjectRejectsMissingAccessibilityHelper(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "src", "main", "java", "io", "alap", "app", "AlapAccessibility.kt")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without AlapAccessibility.kt")
	}
}

func TestValidateProjectRejectsAccessibilityHelperWithoutAnnounce(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "src", "main", "java", "io", "alap", "app", "AlapAccessibility.kt")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw), "AccessibilityEvent.TYPE_ANNOUNCEMENT", "AccessibilityEvent.TYPE_VIEW_CLICKED", 1)
	if broken == string(raw) {
		t.Fatal("test fixture did not contain the announcement event")
	}
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without an announcement event")
	}
}
