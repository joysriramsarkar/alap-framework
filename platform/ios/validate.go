package ios

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	projectNameRe = regexp.MustCompile(`(?m)^name:\s*([^\s#]+)\s*$`)
	bundleIDRe    = regexp.MustCompile(`(?s)<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)
)

// ValidateProject checks the generated XcodeGen project, sources, bridge,
// Info.plist and NABC asset without requiring Xcode. It does NOT claim runtime
// NABC execution: the generated bridge is scaffold-only and returns an empty
// UI document. A real xcodebuild/simulator run remains a separate CI gate.
func ValidateProject(root string) error {
	projectYMLPath := filepath.Join(root, "project.yml")
	projectYML, err := os.ReadFile(projectYMLPath)
	if err != nil {
		return fmt.Errorf("ios: missing project.yml: %w", err)
	}
	if len(bytes.TrimSpace(projectYML)) == 0 {
		return fmt.Errorf("ios: project.yml is empty")
	}

	nameMatch := projectNameRe.FindSubmatch(projectYML)
	if len(nameMatch) != 2 {
		return fmt.Errorf("ios: project.yml has no project name")
	}
	appName := string(nameMatch[1])
	appDir := filepath.Join(root, "ios", appName)

	required := []string{
		filepath.Join(appDir, "AlapViewController.swift"),
		filepath.Join(appDir, "Sources", "AlapAccessibility.swift"),
		filepath.Join(appDir, "AppDelegate.swift"),
		filepath.Join(appDir, "AlapBridge.h"),
		filepath.Join(appDir, "AlapBridge.m"),
		filepath.Join(appDir, "Alap-Bridging-Header.h"),
		filepath.Join(appDir, "Info.plist"),
		filepath.Join(appDir, "Assets", "main.nabc"),
	}
	for _, path := range required {
		info, statErr := os.Stat(path)
		if statErr != nil {
			return fmt.Errorf("ios: missing %s: %w", path, statErr)
		}
		if info.IsDir() {
			return fmt.Errorf("ios: %s is a directory, expected a file", path)
		}
		if info.Size() == 0 {
			return fmt.Errorf("ios: %s is empty", path)
		}
	}

	read := func(path string) (string, error) {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", fmt.Errorf("ios: reading %s: %w", path, readErr)
		}
		return string(raw), nil
	}

	plistText, err := read(filepath.Join(appDir, "Info.plist"))
	if err != nil {
		return err
	}
	bundleMatch := bundleIDRe.FindStringSubmatch(plistText)
	if len(bundleMatch) != 2 {
		return fmt.Errorf("ios: Info.plist has no CFBundleIdentifier")
	}
	bundleID := strings.TrimSpace(bundleMatch[1])

	vcText, err := read(filepath.Join(appDir, "AlapViewController.swift"))
	if err != nil {
		return err
	}
	accessibilityText, err := read(filepath.Join(appDir, "Sources", "AlapAccessibility.swift"))
	if err != nil {
		return err
	}
	appDelegateText, err := read(filepath.Join(appDir, "AppDelegate.swift"))
	if err != nil {
		return err
	}
	bridgeHText, err := read(filepath.Join(appDir, "AlapBridge.h"))
	if err != nil {
		return err
	}
	bridgeMText, err := read(filepath.Join(appDir, "AlapBridge.m"))
	if err != nil {
		return err
	}
	bridgingHeaderText, err := read(filepath.Join(appDir, "Alap-Bridging-Header.h"))
	if err != nil {
		return err
	}

	ymlText := string(projectYML)
	projChecks := []struct {
		name      string
		substring string
	}{
		{"project target type", "type: application"},
		{"project platform", "platform: iOS"},
		{"project deployment target", `deploymentTarget: "`},
		{"project iOS deployment setting", `IPHONEOS_DEPLOYMENT_TARGET: "`},
		{"project source path", "path: ios/" + appName},
		{"project accessibility Sources path", "path: ios/" + appName + "/Sources"},
		{"project Info.plist", "INFOPLIST_FILE:"},
		{"project bridging header", "SWIFT_OBJC_BRIDGING_HEADER:"},
		{"project bundle id", "PRODUCT_BUNDLE_IDENTIFIER: " + bundleID},
		{"project scheme", "schemes:"},
		{"project scheme target", appName + ": all"},
		{"project UIKit linkage", "UIKit.framework"},
		{"project Metal linkage", "Metal.framework"},
		{"project QuartzCore linkage", "QuartzCore.framework"},
	}
	for _, check := range projChecks {
		if !strings.Contains(ymlText, check.substring) {
			return fmt.Errorf("ios: project.yml %s check failed; missing %q", check.name, check.substring)
		}
	}

	plistChecks := []string{
		"LSRequiresIPhoneOS",
		"UILaunchScreen",
		"metal",
		"CFBundleExecutable",
	}
	for _, marker := range plistChecks {
		if !strings.Contains(plistText, marker) {
			return fmt.Errorf("ios: Info.plist check failed; missing %q", marker)
		}
	}

	vcChecks := []string{
		"class AlapViewController",
		"Bundle.main.url(forResource: \"main\", withExtension: \"nabc\")",
		"AlapBridge.uiJSON()",
		"renderFallbackUI",
		"NABC runtime not connected",
		"AlapAccessibility.announce(",
		"AlapAccessibility.describe(",
		"alap_scaffold_title",
		"alap_scaffold_fallback_status",
	}
	for _, marker := range vcChecks {
		if !strings.Contains(vcText, marker) {
			return fmt.Errorf("ios: AlapViewController.swift check failed; missing %q", marker)
		}
	}

	a11yChecks := []string{
		"SCAFFOLD ONLY",
		"import UIKit",
		"enum AlapAccessibility",
		"static func announce(_ text: String, assertive: Bool = false)",
		"UIAccessibility.post(notification: .announcement",
		"static func describe(",
		"isAccessibilityElement",
		"accessibilityLabel",
		"accessibilityHint",
		"accessibilityTraits",
	}
	for _, marker := range a11yChecks {
		if !strings.Contains(accessibilityText, marker) {
			return fmt.Errorf("ios: AlapAccessibility.swift check failed; missing %q", marker)
		}
	}

	// The scaffold must not present itself as a working NilLang runtime.
	for _, claim := range []string{"Running natively on iOS Metal & UIKit", "Running natively"} {
		if strings.Contains(vcText, claim) {
			return fmt.Errorf("ios: AlapViewController.swift contains a fake runtime claim %q", claim)
		}
	}

	if !strings.Contains(appDelegateText, "@main") || !strings.Contains(appDelegateText, "AlapViewController()") {
		return fmt.Errorf("ios: AppDelegate.swift check failed; missing @main/AlapViewController")
	}
	if !strings.Contains(bridgeHText, "SCAFFOLD-ONLY") || !strings.Contains(bridgeHText, "+ (NSString *)uiJSON") {
		return fmt.Errorf("ios: AlapBridge.h is not the labelled scaffold bridge")
	}
	if !strings.Contains(bridgeMText, "SCAFFOLD-ONLY") || !strings.Contains(bridgeMText, `return @"{}";`) {
		return fmt.Errorf("ios: AlapBridge.m is not a labelled no-op scaffold bridge")
	}
	if !strings.Contains(bridgingHeaderText, "AlapBridge.h") {
		return fmt.Errorf("ios: Alap-Bridging-Header.h does not import AlapBridge.h")
	}

	// If XcodeGen has already run, also validate the emitted pbxproj.
	xcodeproj := filepath.Join(root, appName+".xcodeproj", "project.pbxproj")
	if _, statErr := os.Stat(xcodeproj); statErr == nil {
		pbx, readErr := read(xcodeproj)
		if readErr != nil {
			return readErr
		}
		for _, marker := range []string{appName, "AlapViewController.swift", "AlapAccessibility.swift", "AppDelegate.swift", "main.nabc"} {
			if !strings.Contains(pbx, marker) {
				return fmt.Errorf("ios: generated xcodeproj check failed; missing %q", marker)
			}
		}
	}

	if err := rejectStaleABIPrefix(root); err != nil {
		return err
	}

	return nil
}

// rejectStaleABIPrefix scans generated text files for the retired nilx_ ABI
// prefix, skipping NABC bytecode and derived build output.
func rejectStaleABIPrefix(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "DerivedData", "build", ".build":
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".nabc", ".a", ".app", ".dylib":
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > 2<<20 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte("nilx_")) {
			rel, _ := filepath.Rel(root, path)
			return fmt.Errorf("ios: stale nilx_ ABI prefix in %s", filepath.ToSlash(rel))
		}
		return nil
	})
}
