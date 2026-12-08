package ios

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func generateTempProject(t *testing.T, adapter *Adapter, bytecode []byte) string {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "ios_test_*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(tempDir) })
	if err := adapter.GenerateProject(tempDir, bytecode); err != nil {
		t.Fatalf("GenerateProject failed: %v", err)
	}
	return tempDir
}

func TestIOSProjectGeneratorStaticConsistency(t *testing.T) {
	tempDir := generateTempProject(t, New(), []byte("NABC"))
	if err := ValidateProject(tempDir); err != nil {
		t.Fatal(err)
	}
}

func TestIOSProjectGeneratorEmitsXcodeGenScaffold(t *testing.T) {
	adapter := New()
	bytecode := []byte("NABC_IOS_TEST_BYTECODE")
	tempDir := generateTempProject(t, adapter, bytecode)
	appDir := filepath.Join(tempDir, "ios", adapter.AppName)

	files := []string{
		filepath.Join(tempDir, "project.yml"),
		filepath.Join(appDir, "AlapViewController.swift"),
		filepath.Join(appDir, "AppDelegate.swift"),
		filepath.Join(appDir, "AlapBridge.h"),
		filepath.Join(appDir, "AlapBridge.m"),
		filepath.Join(appDir, "Alap-Bridging-Header.h"),
		filepath.Join(appDir, "Info.plist"),
		filepath.Join(appDir, "Assets", "main.nabc"),
	}
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("expected generated file %s: %v", path, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("generated file %s is empty", path)
		}
	}

	asset, err := os.ReadFile(filepath.Join(appDir, "Assets", "main.nabc"))
	if err != nil {
		t.Fatalf("reading asset: %v", err)
	}
	if string(asset) != string(bytecode) {
		t.Errorf("asset bytecode mismatch: got %q want %q", asset, bytecode)
	}

	vc, err := os.ReadFile(filepath.Join(appDir, "AlapViewController.swift"))
	if err != nil {
		t.Fatalf("reading view controller: %v", err)
	}
	for _, marker := range []string{"class AlapViewController", "AlapBridge.uiJSON()", "renderFallbackUI"} {
		if !strings.Contains(string(vc), marker) {
			t.Errorf("AlapViewController.swift missing %q", marker)
		}
	}

	plist, err := os.ReadFile(filepath.Join(appDir, "Info.plist"))
	if err != nil {
		t.Fatalf("reading Info.plist: %v", err)
	}
	for _, marker := range []string{"CFBundleIdentifier", adapter.BundleID, "metal", "LSRequiresIPhoneOS"} {
		if !strings.Contains(string(plist), marker) {
			t.Errorf("Info.plist missing %q", marker)
		}
	}

	bridgeHeader, err := os.ReadFile(filepath.Join(appDir, "AlapBridge.h"))
	if err != nil {
		t.Fatalf("reading AlapBridge.h: %v", err)
	}
	if !strings.Contains(string(bridgeHeader), "SCAFFOLD-ONLY") {
		t.Errorf("AlapBridge.h must be clearly labelled scaffold-only")
	}
	bridgeImpl, err := os.ReadFile(filepath.Join(appDir, "AlapBridge.m"))
	if err != nil {
		t.Fatalf("reading AlapBridge.m: %v", err)
	}
	if !strings.Contains(string(bridgeImpl), `return @"{}";`) {
		t.Errorf("AlapBridge.m must return an empty UI document")
	}
}

func TestIOSProjectYMLTargetSourcesAndLinkage(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))

	raw, err := os.ReadFile(filepath.Join(tempDir, "project.yml"))
	if err != nil {
		t.Fatalf("reading project.yml: %v", err)
	}
	yml := string(raw)
	for _, marker := range []string{
		"name: " + adapter.AppName,
		"type: application",
		"platform: iOS",
		`deploymentTarget: "` + adapter.MinVersion + `"`,
		"path: ios/" + adapter.AppName,
		"PRODUCT_BUNDLE_IDENTIFIER: " + adapter.BundleID,
		"INFOPLIST_FILE:",
		"SWIFT_OBJC_BRIDGING_HEADER:",
		"Metal.framework",
		"QuartzCore.framework",
		"schemes:",
		adapter.AppName + ": all",
	} {
		if !strings.Contains(yml, marker) {
			t.Errorf("project.yml missing %q", marker)
		}
	}
}

func TestValidateProjectFailsOnMissingFile(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))

	if err := os.Remove(filepath.Join(tempDir, "ios", adapter.AppName, "AlapBridge.m")); err != nil {
		t.Fatalf("removing bridge implementation: %v", err)
	}
	err := ValidateProject(tempDir)
	if err == nil {
		t.Fatal("expected validation failure after removing AlapBridge.m")
	}
	if !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected a missing-file error, got: %v", err)
	}
}

func TestValidateProjectFailsOnMissingAsset(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))

	if err := os.Remove(filepath.Join(tempDir, "ios", adapter.AppName, "Assets", "main.nabc")); err != nil {
		t.Fatalf("removing asset: %v", err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("expected validation failure after removing main.nabc")
	}
}

func TestValidateProjectRejectsFakeRuntimeClaim(t *testing.T) {
	adapter := New()
	tempDir := generateTempProject(t, adapter, []byte("NABC"))
	vcPath := filepath.Join(tempDir, "ios", adapter.AppName, "AlapViewController.swift")

	file, err := os.OpenFile(vcPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("opening view controller: %v", err)
	}
	if _, err := file.WriteString("\n// Running natively on iOS Metal & UIKit\n"); err != nil {
		file.Close()
		t.Fatalf("appending fake claim: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("closing view controller: %v", err)
	}

	err = ValidateProject(tempDir)
	if err == nil {
		t.Fatal("expected validation failure for fake runtime claim")
	}
	if !strings.Contains(err.Error(), "fake runtime claim") {
		t.Fatalf("expected fake-runtime-claim error, got: %v", err)
	}
}

func TestValidateProjectRejectsStaleNilxPrefix(t *testing.T) {
	tempDir := generateTempProject(t, New(), []byte("NABC"))
	if err := os.WriteFile(filepath.Join(tempDir, "stale.txt"), []byte("nilx_runtime_create\n"), 0644); err != nil {
		t.Fatalf("writing stale prefix fixture: %v", err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("expected validation failure for stale nilx_ prefix")
	}
}

func TestIOSProjectGeneratorCustomAppNameValidates(t *testing.T) {
	adapter := New()
	adapter.AppName = "CustomAlap"
	adapter.BundleID = "io.alap.custom"
	tempDir := generateTempProject(t, adapter, []byte("NABC"))

	if _, err := os.Stat(filepath.Join(tempDir, "ios", "CustomAlap", "Assets", "main.nabc")); err != nil {
		t.Fatalf("custom app source dir not generated: %v", err)
	}
	if err := ValidateProject(tempDir); err != nil {
		t.Fatalf("ValidateProject failed for custom app name: %v", err)
	}
}
