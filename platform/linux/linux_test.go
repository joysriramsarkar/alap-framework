package linux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxProjectGeneratorStaticConsistency(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "linux_validate_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tempDir)
	if err := New().GenerateProject(tempDir, []byte("NABC")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err != nil {
		t.Fatal(err)
	}
	if shell, err := exec.LookPath("sh"); err == nil {
		for _, name := range []string{filepath.Join(tempDir, "linux", "run.sh"), filepath.Join(tempDir, "linux", "AppDir", "AppRun"), filepath.Join(tempDir, "linux", "AppDir", "usr", "bin", "alap_app")} {
			if output, err := exec.Command(shell, "-n", name).CombinedOutput(); err != nil {
				t.Fatalf("shell syntax %s: %v %s", name, err, output)
			}
		}
	}
}

func TestAppImageRealPackagingWhenToolchainAvailable(t *testing.T) {
	appImageTool, err := exec.LookPath("appimagetool")
	if err != nil {
		t.Skip("appimagetool not installed")
	}
	tempDir, err := os.MkdirTemp("", "linux_appimage_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tempDir)
	if err := New().GenerateProject(tempDir, []byte("NABC")); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(tempDir, "AlapApp.AppImage")
	command := exec.Command(appImageTool, filepath.Join(tempDir, "linux", "AppDir"), output)
	command.Env = append(os.Environ(), "APPIMAGE_EXTRACT_AND_RUN=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("appimagetool: %v\n%s", err, output)
	}
	if info, err := os.Stat(output); err != nil || info.Size() == 0 {
		t.Fatalf("missing output %s err=%v", output, err)
	}
}

func TestLinuxProjectGenerator(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "linux_test_*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	adapter := New()
	bytecode := []byte("NABC_LINUX_TEST_BYTECODE")
	if err := adapter.GenerateProject(tempDir, bytecode); err != nil {
		t.Fatalf("GenerateProject failed: %v", err)
	}

	// Verify AppRun
	appRun, err := os.ReadFile(filepath.Join(tempDir, "linux", "AppDir", "AppRun"))
	if err != nil || !strings.Contains(string(appRun), "exec") {
		t.Errorf("expected AppRun script, got: %s", string(appRun))
	}

	// Verify .desktop file
	desktopFile, err := os.ReadFile(filepath.Join(tempDir, "linux", "AppDir", adapter.AppID+".desktop"))
	if err != nil || !strings.Contains(string(desktopFile), "[Desktop Entry]") {
		t.Errorf("expected .desktop file, got: %s", string(desktopFile))
	}

	// Verify Flatpak manifest
	manifest, err := os.ReadFile(filepath.Join(tempDir, "linux", adapter.AppID+".json"))
	if err != nil || !strings.Contains(string(manifest), "org.freedesktop.Platform") {
		t.Errorf("expected Flatpak manifest, got: %s", string(manifest))
	}
}
