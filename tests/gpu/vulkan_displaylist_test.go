package gpu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/render"
	nilrender "github.com/joysriramsarkar/nilLang/pkg/nilui/render"
)

// TestVulkanDisplayList proves a real programmable Vulkan graphics pipeline and
// wires it to Alap's actual software display list:
//
//	engine.WidgetNode tree -> render.BuildDisplayList -> rect commands
//	-> C Vulkan renderer (vertex/fragment SPIR-V, VkPipeline, vkCmdDraw)
//	-> offscreen image -> host RGBA readback -> pixel assertions
//
// The C program remains headless. There is no surface, swapchain, presenter,
// text/font pipeline, texture sampling, or Metal path.
func TestVulkanDisplayList(t *testing.T) {
	tc := detectToolchain(t)
	glslang := findGlslang(t)
	vertSPV, fragSPV := compileShaders(t, glslang)
	exe := buildDisplayListProbe(t, tc)

	dir := t.TempDir()
	spec := filepath.Join(dir, "frame.dl")
	raw := filepath.Join(dir, "frame.rgba")

	writeDisplayList(t, spec, testDisplayList(t))
	code, output := runProbe(t, exe, spec, vertSPV, fragSPV, raw)
	if code == skipExitCode {
		t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
	}
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\noutput:\n%s", code, output)
	}

	wantSummary := "vulkan-displaylist-ok size=64x64 rects=4 vertices=24"
	if !strings.Contains(output, wantSummary) {
		t.Fatalf("missing deterministic summary %q\noutput:\n%s", wantSummary, output)
	}

	pixels, err := os.ReadFile(raw)
	if err != nil {
		t.Fatalf("read raw RGBA: %v", err)
	}
	const width, height = 64, 64
	if len(pixels) != width*height*4 {
		t.Fatalf("readback length = %d, want %d", len(pixels), width*height*4)
	}

	// The display list below has four opaque rectangles, so blending must
	// produce the exact source colours.
	assertPixel(t, pixels, width, 1, 1, "102030ff")   // root background
	assertPixel(t, pixels, width, 16, 16, "c86432ff") // divider
	assertPixel(t, pixels, width, 48, 16, "32c864ff") // card background
	assertPixel(t, pixels, width, 32, 44, "f0f010ff") // button surface
	assertPixel(t, pixels, width, 32, 32, "102030ff") // gap between children
	assertPixel(t, pixels, width, 60, 60, "102030ff") // outside every child

	wantHash := fmt.Sprintf("hash=%016x", fnv1a(pixels))
	if !strings.Contains(output, wantHash) {
		t.Fatalf("readback checksum mismatch: summary missing %s\noutput:\n%s", wantHash, output)
	}

	t.Run("malformed-display-list-is-rejected", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.dl")
		if err := os.WriteFile(bad, []byte("size 8 8\nclear 0 0 0 255\nbogus 1 2 3\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, output := runProbe(t, exe, bad, vertSPV, fragSPV, filepath.Join(t.TempDir(), "bad.rgba"))
		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
		}
		if code == 0 {
			t.Fatalf("expected nonzero exit for malformed display list\noutput:\n%s", output)
		}
		if !strings.Contains(output, "vulkan-error:") || !strings.Contains(output, "unknown directive") {
			t.Fatalf("malformed input did not produce a clear error\noutput:\n%s", output)
		}
	})
}

// testDisplayList builds a real Alap display list from a laid-out widget tree.
// It deliberately uses WidgetNode bounds directly: layout is another verified
// layer, and this test isolates the display-list -> GPU path.
func testDisplayList(t *testing.T) *nilrender.DisplayList {
	t.Helper()

	root := engine.NewWidgetNode("root", "Column")
	root.Bounds = engine.Rect{X: 0, Y: 0, Width: 64, Height: 64}
	root.SetProp("backgroundColor", "#102030")

	divider := engine.NewWidgetNode("divider", "Divider")
	divider.Bounds = engine.Rect{X: 8, Y: 8, Width: 16, Height: 16}
	divider.SetProp("color", "#C86432")

	card := engine.NewWidgetNode("card", "Card")
	card.Bounds = engine.Rect{X: 40, Y: 8, Width: 16, Height: 16}
	card.SetProp("backgroundColor", "#32C864")

	button := engine.NewWidgetNode("button", "Button")
	button.Bounds = engine.Rect{X: 8, Y: 40, Width: 48, Height: 8}
	button.SetProp("backgroundColor", "#F0F010")

	root.Children = []*engine.WidgetNode{divider, card, button}

	list, err := render.BuildDisplayList(root, render.DisplayListOptions{})
	if err != nil {
		t.Fatalf("build display list: %v", err)
	}
	return list
}

// writeDisplayList serialises the rect commands of an Alap display list into the
// small text format consumed by vulkan_displaylist.c. Text/circle/line commands
// are counted and skipped, not silently treated as rectangles.
func writeDisplayList(t *testing.T, path string, list *nilrender.DisplayList) {
	t.Helper()

	if list == nil {
		t.Fatal("nil display list")
	}

	var builder strings.Builder
	builder.WriteString("# generated from ui/render.BuildDisplayList\n")
	builder.WriteString("size 64 64\n")
	builder.WriteString("clear 16 32 48 255\n")

	rects := 0
	skipped := 0
	for _, cmd := range list.Cmds {
		if cmd.Kind != "rect" {
			skipped++
			continue
		}
		rects++
		fmt.Fprintf(&builder, "rect %g %g %g %g %d %d %d %d\n",
			cmd.X, cmd.Y, cmd.W, cmd.H, cmd.R, cmd.G, cmd.B, cmd.A)
	}
	if rects != 4 {
		t.Fatalf("display list produced %d rect commands, want 4 (skipped %d non-rect commands)", rects, skipped)
	}
	t.Logf("display list: %d rects, %d non-rect commands skipped", rects, skipped)

	if err := os.WriteFile(path, []byte(builder.String()), 0o600); err != nil {
		t.Fatalf("write display list: %v", err)
	}
}

func assertPixel(t *testing.T, pixels []byte, width, x, y int, want string) {
	t.Helper()

	offset := (y*width + x) * 4
	got := fmt.Sprintf("%02x%02x%02x%02x",
		pixels[offset], pixels[offset+1], pixels[offset+2], pixels[offset+3])
	if got != want {
		t.Fatalf("pixel (%d,%d) = %s, want %s", x, y, got, want)
	}
}

func fnv1a(data []byte) uint64 {
	const (
		offset = 1469598103934665603
		prime  = 1099511628211
	)
	hash := uint64(offset)
	for _, b := range data {
		hash ^= uint64(b)
		hash *= prime
	}
	return hash
}

// findGlslang locates glslangValidator. CI installs glslang-tools; the /tmp
// fallbacks match the documented apt-get download extraction flow used on
// machines without root.
func findGlslang(t *testing.T) string {
	t.Helper()

	candidates := []string{
		os.Getenv("ALAP_GLSLANG"),
		"glslangValidator",
		"/tmp/glslangpkg/extract/usr/bin/glslangValidator",
		"/tmp/vkdev/usr/bin/glslangValidator",
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved
		}
	}
	t.Skip("glslangValidator not found (install glslang-tools or set ALAP_GLSLANG)")
	return ""
}

func compileShaders(t *testing.T, glslang string) (string, string) {
	t.Helper()

	dir := t.TempDir()
	jobs := []struct {
		source string
		output string
	}{
		{source: shaderPath(t, "rect.vert"), output: filepath.Join(dir, "rect.vert.spv")},
		{source: shaderPath(t, "rect.frag"), output: filepath.Join(dir, "rect.frag.spv")},
	}

	for _, job := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
		args := []string{"-V", "-o", job.output, job.source}
		output, err := exec.CommandContext(ctx, glslang, args...).CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("compile shader %s: %v\ncommand: %s %s\noutput:\n%s",
				job.source, err, glslang, strings.Join(args, " "), output)
		}
	}

	return jobs[0].output, jobs[1].output
}

func shaderPath(t *testing.T, name string) string {
	t.Helper()

	candidates := []string{
		filepath.Join("shaders", name),
		filepath.Join("tests", "gpu", "shaders", name),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Fatalf("shader %s not found (looked at %v)", name, candidates)
	return ""
}

func displayListSourcePath(t *testing.T) string {
	t.Helper()

	candidates := []string{
		"vulkan_displaylist.c",
		filepath.Join("tests", "gpu", "vulkan_displaylist.c"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Fatalf("vulkan_displaylist.c not found (looked at %v)", candidates)
	return ""
}

func buildDisplayListProbe(t *testing.T, tc *toolchain) string {
	t.Helper()

	source := displayListSourcePath(t)
	exe := filepath.Join(t.TempDir(), "vulkan_displaylist")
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
