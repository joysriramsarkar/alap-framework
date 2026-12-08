package ios

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateProject checks generated source/assets consistency without Xcode. It
// does not claim runtime NABC rendering; generated output currently renders
// fallback UI until canonical NilLang mobile bridges are connected.
func ValidateProject(root string) error {
	appName := "AlapApp"
	sourceDir := filepath.Join(root, "ios", appName)
	required := []string{filepath.Join(sourceDir, "AlapViewController.swift"), filepath.Join(sourceDir, "AppDelegate.swift"), filepath.Join(sourceDir, "Info.plist"), filepath.Join(sourceDir, "Assets", "main.nabc")}
	for _, name := range required {
		if _, err := os.Stat(name); err != nil {
			return fmt.Errorf("ios: missing %s: %w", name, err)
		}
	}
	source, err := os.ReadFile(filepath.Join(sourceDir, "AlapViewController.swift"))
	if err != nil {
		return err
	}
	text := string(source)
	for _, marker := range []string{"AlapViewController", "Bundle.main.url(forResource: \"main\", withExtension: \"nabc\")", "renderFallbackUI"} {
		if !strings.Contains(text, marker) {
			return fmt.Errorf("ios: generated check failed; missing %q", marker)
		}
	}
	if strings.Contains(text, "nilx_") {
		return fmt.Errorf("ios: stale nilx_ ABI prefix")
	}
	return nil
}
