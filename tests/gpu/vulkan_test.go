// Package gpu contains GPU-backend proof tests for Alap.
//
// The tests drive real, headless Vulkan API paths through small C programs:
// one uses vkCmdClearAttachments for a minimal API/readback proof, and one uses
// programmable shader pipelines to render Alap's display-list rectangles and
// anti-aliased TTF glyph quads offscreen. They intentionally do not use a
// window, swapchain, shaping engine, or any platform UI toolkit.
package gpu

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	buildTimeout = 30 * time.Second
	runTimeout   = 30 * time.Second

	// Exit code used by vulkan_offscreen.c when the environment (loader, ICD,
	// physical device, or graphics queue) is unavailable.
	skipExitCode = 77
)

type toolchain struct {
	cc           string
	includeFlags []string
	linkFlags    []string
}

// TestVulkanOffscreen proves that the offscreen Vulkan C program builds and
// that its readback matches the documented clear/rectangle colors. It also
// exercises a negative path where an unsupported image format must be rejected
// with a nonzero exit and a clear error message.
func TestVulkanOffscreen(t *testing.T) {
	tc := detectToolchain(t)
	exe := buildProbe(t, tc, sourcePath(t))

	t.Run("clear-and-rectangles", func(t *testing.T) {
		code, output := runProbe(t, exe)

		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d\noutput:\n%s", code, output)
		}

		want := "vulkan-ok bg=102030ff rect=c86432ff size=64x64 format=VK_FORMAT_R8G8B8A8_UNORM"
		if !strings.Contains(output, want) {
			t.Fatalf("missing deterministic summary %q\noutput:\n%s", want, output)
		}
	})

	t.Run("unsupported-format-is-rejected", func(t *testing.T) {
		code, output := runProbe(t, exe, "--negative-format")

		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
		}
		if code == 0 {
			t.Fatalf("expected nonzero exit for unsupported format\noutput:\n%s", output)
		}
		if !strings.Contains(output, "vulkan-error:") {
			t.Fatalf("negative path did not print a clear error\noutput:\n%s", output)
		}
		if !strings.Contains(output, "COLOR_ATTACHMENT_BIT") {
			t.Fatalf("negative path error does not name the missing format feature\noutput:\n%s", output)
		}
		if !strings.Contains(output, "negative test") {
			t.Fatalf("negative path error does not identify the test mode\noutput:\n%s", output)
		}
	})
}

// detectToolchain skips the test when cc, the Vulkan headers, or the Vulkan
// loader are not installed. A source compile error is not skipped; it is a
// real failure in buildProbe.
func detectToolchain(t *testing.T) *toolchain {
	t.Helper()

	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skipf("C compiler (cc) not available: %v", err)
	}

	includeFlags, ok := findVulkanHeaders(cc)
	if !ok {
		t.Skip("Vulkan headers <vulkan/vulkan.h> not available " +
			"(install libvulkan-dev or set ALAP_VULKAN_INCLUDE)")
	}

	linkFlags, ok := findVulkanLoader(t, cc)
	if !ok {
		t.Skip("Vulkan loader library not available (tried -lvulkan and -l:libvulkan.so.1)")
	}

	return &toolchain{cc: cc, includeFlags: includeFlags, linkFlags: linkFlags}
}

// findVulkanHeaders probes the preprocessor, so no header tree is vendored.
// ALAP_VULKAN_INCLUDE is useful on systems without root access; the /tmp/vkdev
// fallback matches the documented `apt-get download` extraction flow.
func findVulkanHeaders(cc string) ([]string, bool) {
	candidates := make([][]string, 0, 3)
	if dir := os.Getenv("ALAP_VULKAN_INCLUDE"); dir != "" {
		candidates = append(candidates, []string{"-I", dir})
	}
	candidates = append(candidates, nil)
	candidates = append(candidates, []string{"-I", "/tmp/vkdev/usr/include"})

	for _, flags := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := []string{"-E", "-x", "c"}
		args = append(args, flags...)
		args = append(args, "-")

		cmd := exec.CommandContext(ctx, cc, args...)
		cmd.Stdin = strings.NewReader("#include <vulkan/vulkan.h>\n")
		err := cmd.Run()
		cancel()

		if err == nil {
			return flags, true
		}
	}

	return nil, false
}

// findVulkanLoader links a tiny program to distinguish "no loader installed"
// (skip) from a compile/link error in the real probe (fail).
func findVulkanLoader(t *testing.T, cc string) ([]string, bool) {
	t.Helper()

	dir := t.TempDir()
	src := filepath.Join(dir, "loader_probe.c")
	exe := filepath.Join(dir, "loader_probe")
	if err := os.WriteFile(src, []byte("int main(void) { return 0; }\n"), 0o600); err != nil {
		t.Fatalf("write loader probe: %v", err)
	}

	candidates := [][]string{
		{"-lvulkan"},
		{"-l:libvulkan.so.1"},
	}

	for _, linkFlags := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := []string{"-O2", "-std=c11", "-o", exe, src}
		args = append(args, linkFlags...)

		err := exec.CommandContext(ctx, cc, args...).Run()
		cancel()

		if err == nil {
			return linkFlags, true
		}
	}

	return nil, false
}

func sourcePath(t *testing.T) string {
	t.Helper()

	candidates := []string{
		"vulkan_offscreen.c",
		filepath.Join("tests", "gpu", "vulkan_offscreen.c"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}

	t.Fatalf("vulkan_offscreen.c not found (looked at %v)", candidates)
	return ""
}

func buildProbe(t *testing.T, tc *toolchain, source string) string {
	t.Helper()

	exe := filepath.Join(t.TempDir(), "vulkan_offscreen")
	args := []string{"-O2", "-std=c11", "-o", exe}
	args = append(args, tc.includeFlags...)
	args = append(args, source)
	args = append(args, tc.linkFlags...)

	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()

	output, err := exec.CommandContext(ctx, tc.cc, args...).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("compiling %s timed out after %s", source, buildTimeout)
	}
	if err != nil {
		t.Fatalf("compile %s: %v\ncommand: %s %s\noutput:\n%s",
			source, err, tc.cc, strings.Join(args, " "), output)
	}

	return exe
}

func runProbe(t *testing.T, exe string, args ...string) (int, string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = vulkanEnv()
	output, err := cmd.CombinedOutput()

	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("vulkan_offscreen timed out after %s\noutput:\n%s", runTimeout, output)
	}
	if err == nil {
		return 0, string(output)
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(output)
	}

	t.Fatalf("could not run vulkan_offscreen: %v\noutput:\n%s", err, output)
	return -1, ""
}

// vulkanEnv honors an already configured ICD, otherwise prefers lavapipe for
// deterministic headless CI and falls back to the first installed ICD.
func vulkanEnv() []string {
	env := os.Environ()

	if os.Getenv("VK_ICD_FILENAMES") != "" || os.Getenv("VK_DRIVER_FILES") != "" {
		return env
	}

	dirs := []string{
		"/usr/share/vulkan/icd.d",
		"/etc/vulkan/icd.d",
		"/usr/local/share/vulkan/icd.d",
	}

	for _, dir := range dirs {
		lvp := filepath.Join(dir, "lvp_icd.json")
		if _, err := os.Stat(lvp); err == nil {
			return append(env, "VK_ICD_FILENAMES="+lvp)
		}
	}

	for _, dir := range dirs {
		matches, err := filepath.Glob(filepath.Join(dir, "*_icd.json"))
		if err != nil || len(matches) == 0 {
			continue
		}
		sort.Strings(matches)
		return append(env, "VK_ICD_FILENAMES="+matches[0])
	}

	return env
}
