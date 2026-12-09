// Package swapchain contains a real Vulkan window-system/swapchain present
// proof for Alap.
//
// Unlike the offscreen proofs in tests/gpu, this test drives a real XCB window,
// a real VkSurfaceKHR (VK_KHR_xcb_surface), a real VkSwapchainKHR
// (VK_KHR_swapchain), an acquire/clear/submit/present cycle, and a queue wait.
// It does not render text or UI, and it makes no hardware-GPU claim.
package swapchain

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	buildTimeout = 30 * time.Second
	runTimeout   = 30 * time.Second

	// Exit code used by vulkan_swapchain.c when the environment (loader,
	// ICD, X11 display, surface, or present-capable device) is unavailable.
	skipExitCode = 77
)

// summaryRE matches the deterministic success line printed by the C probe.
var summaryRE = regexp.MustCompile(
	`^vulkan-swapchain-ok size=([1-9][0-9]*)x([1-9][0-9]*) ` +
		`format=(VK_FORMAT_[A-Z0-9_]+) ` +
		`present_mode=(VK_PRESENT_MODE_[A-Z0-9_]+) ` +
		`images=([0-9]+) queue_family=([0-9]+)$`)

type toolchain struct {
	cc           string
	includeFlags []string
	linkFlags    []string
}

// TestVulkanSwapchainWindow proves that the C probe creates a real XCB window
// and Vulkan surface/swapchain, acquires and clears an image, presents it, and
// reports a well-formed summary. It also exercises a negative path where an
// unsupported instance extension must be rejected with a clear error.
func TestVulkanSwapchainWindow(t *testing.T) {
	tc := detectToolchain(t)
	exe := buildProbe(t, tc)

	t.Run("xcb-surface-swapchain-present", func(t *testing.T) {
		code, output := runProbe(t, exe)

		if code == skipExitCode {
			t.Skipf("Vulkan/XCB window runtime unavailable: %s",
				strings.TrimSpace(output))
		}
		if code != 0 {
			t.Fatalf("expected exit 0, got %d\noutput:\n%s", code,
				output)
		}

		line := summaryLine(output)
		if line == "" {
			t.Fatalf("missing vulkan-swapchain-ok summary\noutput:\n%s",
				output)
		}

		match := summaryRE.FindStringSubmatch(line)
		if match == nil {
			t.Fatalf("summary has unexpected shape: %q", line)
		}

		images, err := strconv.Atoi(match[5])
		if err != nil {
			t.Fatalf("parse image count %q: %v", match[5], err)
		}
		if images < 2 {
			t.Fatalf("swapchain reported %d images; at least 2 required",
				images)
		}
	})

	t.Run("unsupported-extension-is-rejected", func(t *testing.T) {
		code, output := runProbe(t, exe, "--negative-extension")

		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s",
				strings.TrimSpace(output))
		}
		if code == 0 {
			t.Fatalf("expected nonzero exit for unsupported extension\noutput:\n%s",
				output)
		}
		if !strings.Contains(output, "vulkan-error:") {
			t.Fatalf("negative path did not print vulkan-error\noutput:\n%s",
				output)
		}
		if !strings.Contains(output, "VK_ERROR_EXTENSION_NOT_PRESENT") {
			t.Fatalf("negative path did not name the Vulkan result\noutput:\n%s",
				output)
		}
		if !strings.Contains(output, "VK_KHR_alap_nonexistent_surface") {
			t.Fatalf("negative path did not name the unsupported extension\noutput:\n%s",
				output)
		}
	})
}

// detectToolchain skips the test when the compiler, Vulkan headers, Vulkan
// loader, XCB headers, XCB library, or X11 display is missing. A compile error
// in the probe itself is a real failure in buildProbe.
func detectToolchain(t *testing.T) *toolchain {
	t.Helper()

	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skipf("C compiler (cc) not available: %v", err)
	}

	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		t.Skip("DISPLAY is not set; no X11 window server available")
	}

	vulkanInclude, ok := findIncludeFlags(cc, "ALAP_VULKAN_INCLUDE",
		"#include <vulkan/vulkan.h>\n", "/tmp/vkdev/usr/include")
	if !ok {
		t.Skip("Vulkan headers <vulkan/vulkan.h> not available " +
			"(install libvulkan-dev or set ALAP_VULKAN_INCLUDE)")
	}

	xcbInclude, ok := findIncludeFlags(cc, "ALAP_XCB_INCLUDE",
		"#include <xcb/xcb.h>\n", "/tmp/xcbdev/usr/include")
	if !ok {
		t.Skip("XCB headers <xcb/xcb.h> not available " +
			"(install libxcb1-dev or set ALAP_XCB_INCLUDE)")
	}

	vulkanLink, ok := findLinkFlags(cc, []string{
		"-lvulkan",
		"-l:libvulkan.so.1",
	})
	if !ok {
		t.Skip("Vulkan loader library not available " +
			"(tried -lvulkan and -l:libvulkan.so.1)")
	}

	xcbLink, ok := findLinkFlags(cc, []string{
		"-lxcb",
		"-l:libxcb.so.1",
	})
	if !ok {
		t.Skip("XCB library not available (tried -lxcb and -l:libxcb.so.1)")
	}

	includeFlags := append([]string{}, vulkanInclude...)
	includeFlags = append(includeFlags, xcbInclude...)
	linkFlags := append([]string{}, xcbLink...)
	linkFlags = append(linkFlags, vulkanLink...)

	return &toolchain{
		cc:           cc,
		includeFlags: includeFlags,
		linkFlags:    linkFlags,
	}
}

// findIncludeFlags probes the preprocessor, so no header tree is vendored.
// ALAP_*_INCLUDE supports systems without root access; the /tmp/*dev fallback
// matches the documented apt-get download extraction flow.
func findIncludeFlags(cc, envName, source string, fallbacks ...string) ([]string, bool) {
	candidates := make([][]string, 0, 2+len(fallbacks))
	if dir := os.Getenv(envName); dir != "" {
		candidates = append(candidates, []string{"-I", dir})
	}
	candidates = append(candidates, nil)
	for _, dir := range fallbacks {
		candidates = append(candidates, []string{"-I", dir})
	}

	for _, flags := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := []string{"-E", "-x", "c"}
		args = append(args, flags...)
		args = append(args, "-")

		cmd := exec.CommandContext(ctx, cc, args...)
		cmd.Stdin = strings.NewReader(source)
		err := cmd.Run()
		cancel()

		if err == nil {
			return flags, true
		}
	}

	return nil, false
}

// findLinkFlags links a tiny program to distinguish "library not installed"
// (skip) from a compile/link error in the real probe (fail).
func findLinkFlags(cc string, candidates []string) ([]string, bool) {
	dir, err := os.MkdirTemp("", "alap-linkprobe-")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(dir)

	src := filepath.Join(dir, "link_probe.c")
	exe := filepath.Join(dir, "link_probe")
	if err := os.WriteFile(src, []byte("int main(void) { return 0; }\n"), 0o600); err != nil {
		return nil, false
	}

	for _, flags := range candidates {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := []string{"-O2", "-std=c11", "-o", exe, src}
		args = append(args, flags)

		err := exec.CommandContext(ctx, cc, args...).Run()
		cancel()

		if err == nil {
			return []string{flags}, true
		}
	}

	return nil, false
}

func sourcePath(t *testing.T) string {
	t.Helper()

	candidates := []string{
		"vulkan_swapchain.c",
		filepath.Join("tests", "gpu", "swapchain", "vulkan_swapchain.c"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}

	t.Fatalf("vulkan_swapchain.c not found (looked at %v)", candidates)
	return ""
}

func buildProbe(t *testing.T, tc *toolchain) string {
	t.Helper()

	source := sourcePath(t)
	exe := filepath.Join(t.TempDir(), "vulkan_swapchain")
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
		t.Fatalf("vulkan_swapchain timed out after %s\noutput:\n%s",
			runTimeout, output)
	}
	if err == nil {
		return 0, string(output)
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(output)
	}

	t.Fatalf("could not run vulkan_swapchain: %v\noutput:\n%s", err, output)
	return -1, ""
}

func summaryLine(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "vulkan-swapchain-ok ") {
			return line
		}
	}
	return ""
}

// vulkanEnv honors an already configured ICD, otherwise prefers lavapipe for
// deterministic software CI and falls back to the first installed ICD.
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
