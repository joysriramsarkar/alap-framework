package gpu

import (
	"context"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/render"
	nilrender "github.com/joysriramsarkar/nilLang/pkg/nilui/render"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// TestVulkanDisplayList proves a real programmable Vulkan graphics pipeline and
// wires it to Alap's actual software display list:
//
//	engine.WidgetNode tree -> render.BuildDisplayList -> rect/text commands
//	-> C Vulkan renderer (SPIR-V, VkPipeline, glyph texture atlas, vkCmdDraw)
//	-> offscreen image -> host RGBA readback -> pixel assertions
//
// The C program remains headless. There is no surface, swapchain, presenter,
// TTF shaping, Unicode coverage, or Metal path.
func TestVulkanDisplayList(t *testing.T) {
	tc := detectToolchain(t)
	glslang := findGlslang(t)
	shaders := compileShaders(t, glslang)
	exe := buildDisplayListProbe(t, tc)

	dir := t.TempDir()
	atlas, metrics := buildFontAtlas(t)
	atlasPath := filepath.Join(dir, "frame.atlas")
	if err := os.WriteFile(atlasPath, atlas, 0o600); err != nil {
		t.Fatalf("write font atlas: %v", err)
	}

	spec := filepath.Join(dir, "frame.dl")
	raw := filepath.Join(dir, "frame.rgba")

	writeDisplayList(t, spec, atlasPath, metrics, testDisplayList(t))
	code, output := runProbe(t, exe, spec,
		shaders.vert, shaders.frag, shaders.textVert, shaders.textFrag, raw)
	if code == skipExitCode {
		t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
	}
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\noutput:\n%s", code, output)
	}

	wantSummary := "vulkan-displaylist-ok size=64x64 rects=4 vertices=24 texts=1 text_vertices=12"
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

	// Four opaque rectangles plus one "A1" text run over the root background.
	assertPixel(t, pixels, width, 1, 1, "102030ff")   // root background
	assertPixel(t, pixels, width, 16, 16, "c86432ff") // divider
	assertPixel(t, pixels, width, 48, 16, "32c864ff") // card background
	assertPixel(t, pixels, width, 32, 44, "f0f010ff") // button surface
	assertPixel(t, pixels, width, 60, 60, "102030ff") // outside every child

	// Text origin is (26,2). The exact glyph mask is replayed from the same
	// atlas, so every pixel inside the run must be either red text or the
	// untouched background.
	assertTextPixels(t, pixels, width, atlas, metrics, "A1", 26, 2, "ff0000ff", "102030ff")

	wantHash := fmt.Sprintf("hash=%016x", fnv1a(pixels))
	if !strings.Contains(output, wantHash) {
		t.Fatalf("readback checksum mismatch: summary missing %s\noutput:\n%s", wantHash, output)
	}

	t.Run("rect-only-display-list-without-atlas", func(t *testing.T) {
		dir := t.TempDir()
		spec := filepath.Join(dir, "rect-only.dl")
		raw := filepath.Join(dir, "rect-only.rgba")
		if err := os.WriteFile(spec, []byte("size 8 8\nclear 0 0 0 255\nrect 0 0 8 8 255 0 0 255\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, output := runProbe(t, exe, spec,
			shaders.vert, shaders.frag, shaders.textVert, shaders.textFrag, raw)
		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
		}
		if code != 0 {
			t.Fatalf("expected exit 0 for rect-only display list, got %d\noutput:\n%s", code, output)
		}
		if !strings.Contains(output, "rects=1 vertices=6 texts=0 text_vertices=0") {
			t.Fatalf("rect-only summary did not report an unused text path\noutput:\n%s", output)
		}
		pixels, err := os.ReadFile(raw)
		if err != nil {
			t.Fatalf("read rect-only RGBA: %v", err)
		}
		assertPixel(t, pixels, 8, 4, 4, "ff0000ff")
	})

	t.Run("malformed-display-list-is-rejected", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.dl")
		if err := os.WriteFile(bad, []byte("size 8 8\nclear 0 0 0 255\nbogus 1 2 3\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, output := runProbe(t, exe, bad,
			shaders.vert, shaders.frag, shaders.textVert, shaders.textFrag,
			filepath.Join(t.TempDir(), "bad.rgba"))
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

	// "A1" at 7px advance is exactly 14x13 pixels. The position avoids all
	// rectangles so every text pixel can be compared against the atlas.
	label := engine.NewWidgetNode("label", "Text")
	label.Bounds = engine.Rect{X: 26, Y: 2, Width: 14, Height: 13}
	label.SetProp("text", "A1")
	label.SetProp("color", "#FF0000")

	root.Children = []*engine.WidgetNode{divider, card, button, label}

	list, err := render.BuildDisplayList(root, render.DisplayListOptions{})
	if err != nil {
		t.Fatalf("build display list: %v", err)
	}
	return list
}

// ─── bitmap font atlas ────────────────────────────────────────────────────────

type fontMetrics struct {
	CellW      int
	CellH      int
	Columns    int
	FirstASCII int
	Advance    int
	Ascent     int
	AtlasW     int
	AtlasH     int
}

// buildFontAtlas rasterises golang.org/x/image's fixed bitmap font into a
// compact R8 atlas. It is a real font rasteriser (not a hand-written glyph
// table), but it is deliberately a fixed bitmap face: no TTF outline,
// hinting, shaping, kerning, or Unicode beyond printable ASCII.
func buildFontAtlas(t *testing.T) ([]byte, fontMetrics) {
	t.Helper()

	face := basicfont.Face7x13
	const (
		first   = 32
		last    = 126
		columns = 16
	)
	cellW := face.Advance // 7px advance in the basicfont face
	cellH := face.Height  // 13px cell: 11px ascent + 2px descent
	rows := (last - first + 1 + columns - 1) / columns
	metrics := fontMetrics{
		CellW:      cellW,
		CellH:      cellH,
		Columns:    columns,
		FirstASCII: first,
		Advance:    cellW,
		Ascent:     face.Ascent,
		AtlasW:     columns * cellW,
		AtlasH:     rows * cellH,
	}

	atlas := make([]byte, metrics.AtlasW*metrics.AtlasH)
	cell := image.NewAlpha(image.Rect(0, 0, cellW, cellH))
	for ch := first; ch <= last; ch++ {
		draw.Draw(cell, cell.Bounds(), image.Transparent, image.Point{}, draw.Src)
		drawer := &font.Drawer{
			Dst:  cell,
			Src:  image.NewUniform(color.Alpha{A: 255}),
			Face: face,
			Dot:  fixed.P(0, face.Ascent),
		}
		drawer.DrawString(string(rune(ch)))

		index := ch - first
		cellX := (index % columns) * cellW
		cellY := (index / columns) * cellH
		for y := 0; y < cellH; y++ {
			copy(atlas[(cellY+y)*metrics.AtlasW+cellX:], cell.Pix[y*cell.Stride:y*cell.Stride+cellW])
		}
	}

	return atlas, metrics
}

// writeDisplayList serialises rect and text commands into the small text format
// consumed by vulkan_displaylist.c. Circle/line commands are counted and
// skipped, not silently treated as rectangles.
func writeDisplayList(t *testing.T, path, atlasPath string, metrics fontMetrics, list *nilrender.DisplayList) {
	t.Helper()

	if list == nil {
		t.Fatal("nil display list")
	}

	var builder strings.Builder
	builder.WriteString("# generated from ui/render.BuildDisplayList\n")
	builder.WriteString("size 64 64\n")
	builder.WriteString("clear 16 32 48 255\n")
	fmt.Fprintf(&builder, "atlas %d %d %s\n", metrics.AtlasW, metrics.AtlasH, atlasPath)
	fmt.Fprintf(&builder, "font %d %d %d %d %d %d\n",
		metrics.CellW, metrics.CellH, metrics.Columns,
		metrics.FirstASCII, metrics.Advance, metrics.Ascent)

	rects, texts, skipped := 0, 0, 0
	for _, cmd := range list.Cmds {
		switch cmd.Kind {
		case "rect":
			rects++
			fmt.Fprintf(&builder, "rect %g %g %g %g %d %d %d %d\n",
				cmd.X, cmd.Y, cmd.W, cmd.H, cmd.R, cmd.G, cmd.B, cmd.A)
		case "text":
			texts++
			fmt.Fprintf(&builder, "text %g %g %g %g %d %d %d %d %s\n",
				cmd.X, cmd.Y, cmd.W, cmd.H, cmd.R, cmd.G, cmd.B, cmd.A,
				hex.EncodeToString([]byte(cmd.Text)))
		default:
			skipped++
		}
	}
	if rects != 4 || texts != 1 {
		t.Fatalf("display list produced %d rects and %d text runs, want 4 and 1 (skipped %d)", rects, texts, skipped)
	}
	t.Logf("display list: %d rects, %d text runs, %d other commands skipped", rects, texts, skipped)

	if err := os.WriteFile(path, []byte(builder.String()), 0o600); err != nil {
		t.Fatalf("write display list: %v", err)
	}
}

// assertTextPixels reconstructs the expected glyph mask from the same atlas and
// compares every pixel in the run against either the text colour or the
// untouched background.
func assertTextPixels(t *testing.T, pixels []byte, width int, atlas []byte, metrics fontMetrics, text string, originX, originY int, textColor, backgroundColor string) {
	t.Helper()

	expected := make(map[int]bool)
	for i, ch := range []byte(text) {
		index := int(ch) - metrics.FirstASCII
		if index < 0 || index >= metrics.Columns*(metrics.AtlasH/metrics.CellH) {
			t.Fatalf("character %q is outside the generated atlas", ch)
		}
		cellX := (index % metrics.Columns) * metrics.CellW
		cellY := (index / metrics.Columns) * metrics.CellH
		for y := 0; y < metrics.CellH; y++ {
			for x := 0; x < metrics.CellW; x++ {
				if atlas[(cellY+y)*metrics.AtlasW+cellX+x] == 0 {
					continue
				}
				expected[(originY+y)*width+originX+i*metrics.Advance+x] = true
			}
		}
	}

	runWidth := len([]byte(text)) * metrics.Advance
	lit := 0
	for y := originY; y < originY+metrics.CellH; y++ {
		for x := originX; x < originX+runWidth; x++ {
			offset := (y*width + x) * 4
			got := fmt.Sprintf("%02x%02x%02x%02x",
				pixels[offset], pixels[offset+1], pixels[offset+2], pixels[offset+3])
			if expected[y*width+x] {
				lit++
				if got != textColor {
					t.Fatalf("text pixel (%d,%d) = %s, want %s", x, y, got, textColor)
				}
				continue
			}
			if got != backgroundColor {
				t.Fatalf("blank text pixel (%d,%d) = %s, want background %s", x, y, got, backgroundColor)
			}
		}
	}
	if lit == 0 {
		t.Fatal("text run contained no lit glyph pixels")
	}
	t.Logf("text run %q: %d lit pixels matched the atlas", text, lit)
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

type shaderSet struct {
	vert     string
	frag     string
	textVert string
	textFrag string
}

func compileShaders(t *testing.T, glslang string) shaderSet {
	t.Helper()

	dir := t.TempDir()
	jobs := []struct {
		name   string
		source string
		output string
	}{
		{name: "vert", source: shaderPath(t, "rect.vert"), output: filepath.Join(dir, "rect.vert.spv")},
		{name: "frag", source: shaderPath(t, "rect.frag"), output: filepath.Join(dir, "rect.frag.spv")},
		{name: "textVert", source: shaderPath(t, "text.vert"), output: filepath.Join(dir, "text.vert.spv")},
		{name: "textFrag", source: shaderPath(t, "text.frag"), output: filepath.Join(dir, "text.frag.spv")},
	}

	set := shaderSet{}
	for _, job := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
		args := []string{"-V", "-o", job.output, job.source}
		output, err := exec.CommandContext(ctx, glslang, args...).CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("compile shader %s: %v\ncommand: %s %s\noutput:\n%s",
				job.source, err, glslang, strings.Join(args, " "), output)
		}
		switch job.name {
		case "vert":
			set.vert = job.output
		case "frag":
			set.frag = job.output
		case "textVert":
			set.textVert = job.output
		case "textFrag":
			set.textFrag = job.output
		}
	}
	return set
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
