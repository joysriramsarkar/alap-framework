package linux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateProject checks generated AppImage/Flatpak scaffolding. appimagetool,
// Flatpak runtime, alapc installation and headless display checks are separate.
func ValidateProject(root string) error {
	linuxDir := filepath.Join(root, "linux")
	appDir := filepath.Join(linuxDir, "AppDir")
	appID := "org.alap.app"
	required := []string{filepath.Join(appDir, "AppRun"), filepath.Join(appDir, "usr", "bin", "alap_app"), filepath.Join(appDir, "usr", "bin", "main.nabc"), filepath.Join(appDir, appID+".desktop"), filepath.Join(linuxDir, "run.sh"), filepath.Join(linuxDir, "main.nabc"), filepath.Join(linuxDir, appID+".json")}
	for _, name := range required {
		if _, err := os.Stat(name); err != nil {
			return fmt.Errorf("linux: missing %s: %w", name, err)
		}
	}
	launcher, err := os.ReadFile(filepath.Join(appDir, "usr", "bin", "alap_app"))
	if err != nil {
		return err
	}
	launcherText := string(launcher)
	for _, marker := range []string{"alapc -nabc -in", "main.nabc", "-run"} {
		if !strings.Contains(launcherText, marker) {
			return fmt.Errorf("linux: launcher check failed; missing %q", marker)
		}
	}
	if strings.Contains(launcherText, "nilc -in") {
		return fmt.Errorf("linux: stale nilc NABC launcher")
	}
	return nil
}
