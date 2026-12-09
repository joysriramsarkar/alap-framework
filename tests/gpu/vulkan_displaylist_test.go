package gpu

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/render"
	nilrender "github.com/joysriramsarkar/nilLang/pkg/nilui/render"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	canvasW = 128
	canvasH = 96

	atlasColumns = 16
	cellW        = 32
	cellH        = 32
	glyphPad     = 4
	baseline     = 18
	fontSize     = 18
)

// TestVulkanDisplayList proves real programmable Vulkan graphics pipelines
// wired to Alap's actual software display list:
//
//	engine.WidgetNode tree -> render.BuildDisplayList -> rect/text commands
//	-> TTF/Unicode glyph atlas + per-glyph UV quads
//	-> C Vulkan renderer (SPIR-V, VkPipeline, sampled R8 glyph atlas)
//	-> offscreen image -> host RGBA readback -> composited pixel assertions
//
// The C program remains headless. There is no surface, swapchain, presenter,
// OpenType shaping, complex-script shaping, or Metal path.
func TestVulkanDisplayList(t *testing.T) {
	tc := detectToolchain(t)
	glslang := findGlslang(t)
	shaders := compileShaders(t, glslang)
	exe := buildDisplayListProbe(t, tc)
	dir := t.TempDir()
	atlas := buildFontAtlas(t)
	atlasPath := filepath.Join(dir, "frame.atlas")
	if err := os.WriteFile(atlasPath, atlas.pixels, 0o600); err != nil {
		t.Fatalf("write glyph atlas: %v", err)
	}
	texturePath := filepath.Join(dir, "frame.texture")
	if err := os.WriteFile(texturePath, checkerboardTexture(), 0o600); err != nil {
		t.Fatalf("write image texture: %v", err)
	}

	spec := filepath.Join(dir, "frame.dl")
	raw := filepath.Join(dir, "frame.rgba")

	glyphs := writeDisplayList(t, spec, atlasPath, texturePath, atlas, testDisplayList(t))
	code, output := runProbe(t, exe, spec,
		shaders.vert, shaders.frag, shaders.textVert, shaders.textFrag,
		shaders.imageVert, shaders.imageFrag, raw)
	if code == skipExitCode {
		t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
	}
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\noutput:\n%s", code, output)
	}

	wantSummary := "vulkan-displaylist-ok size=128x96 rects=4 vertices=24 glyphs=4 text_vertices=24 images=1 image_vertices=6"
	if !strings.Contains(output, wantSummary) {
		t.Fatalf("missing deterministic summary %q\noutput:\n%s", wantSummary, output)
	}

	pixels, err := os.ReadFile(raw)
	if err != nil {
		t.Fatalf("read raw RGBA: %v", err)
	}
	if len(pixels) != canvasW*canvasH*4 {
		t.Fatalf("readback length = %d, want %d", len(pixels), canvasW*canvasH*4)
	}

	// Four opaque rectangles plus one Unicode text run over the background.
	assertPixel(t, pixels, canvasW, 1, 1, "102030ff")    // root background
	assertPixel(t, pixels, canvasW, 16, 16, "c86432ff")  // divider
	assertPixel(t, pixels, canvasW, 48, 16, "32c864ff")  // card background
	assertPixel(t, pixels, canvasW, 32, 44, "f0f010ff")  // button surface
	assertPixel(t, pixels, canvasW, 120, 80, "102030ff") // far background

	// Checkerboard RGBA texture drawn at (24,28) size 16x8 with a 4px
	// rounded-corner SDF. The top-left corner is discarded; edge/centre
	// pixels remain textured.
	assertPixel(t, pixels, canvasW, 24, 28, "102030ff") // rounded corner outside SDF
	assertPixel(t, pixels, canvasW, 27, 30, "ff0000ff") // inside top-left red
	assertPixel(t, pixels, canvasW, 32, 28, "0000ffff") // top-right blue
	assertPixel(t, pixels, canvasW, 24, 32, "00ff00ff") // left-edge green
	assertPixel(t, pixels, canvasW, 32, 32, "ffff00ff") // centre/bottom-right yellow

	// The text region has no rectangles. Its expected pixels are composited
	// from the same TTF atlas and the same per-glyph quads the GPU received.
	lit := assertTextComposition(t, pixels, atlas, glyphs,
		image.Rect(60, 0, canvasW, 40), [4]uint8{16, 32, 48, 255})
	if lit == 0 {
		t.Fatal("text run contained no lit glyph pixels")
	}
	t.Logf("text run: %d glyph quad(s), %d lit/composited pixels checked", len(glyphs), lit)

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
			shaders.vert, shaders.frag, shaders.textVert, shaders.textFrag,
			shaders.imageVert, shaders.imageFrag, raw)
		if code == skipExitCode {
			t.Skipf("Vulkan runtime unavailable: %s", strings.TrimSpace(output))
		}
		if code != 0 {
			t.Fatalf("expected exit 0 for rect-only display list, got %d\noutput:\n%s", code, output)
		}
		if !strings.Contains(output, "rects=1 vertices=6 glyphs=0 text_vertices=0") {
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
			shaders.imageVert, shaders.imageFrag, filepath.Join(t.TempDir(), "bad.rgba"))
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
	root.Bounds = engine.Rect{X: 0, Y: 0, Width: canvasW, Height: canvasH}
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

	// Unicode text in the clear region right of the rectangles. The bounds are
	// the clip rectangle; glyph quads carry their own atlas UVs.
	label := engine.NewWidgetNode("label", "Text")
	label.Bounds = engine.Rect{X: 64, Y: 2, Width: 64, Height: 32}
	label.SetProp("text", "AΩЖé")
	label.SetProp("color", "#FF0000")

	root.Children = []*engine.WidgetNode{divider, card, button, label}

	list, err := render.BuildDisplayList(root, render.DisplayListOptions{})
	if err != nil {
		t.Fatalf("build display list: %v", err)
	}
	// The canonical display list has no image payload yet. Append a synthetic
	// image command to exercise the real RGBA texture pipeline; this is not an
	// integration claim for ui/render image assets.
	list.Push(nilrender.Cmd{
		Kind: "image",
		X:    24, Y: 28, W: 16, H: 8,
		R: 255, G: 255, B: 255, A: 255,
	})
	return list
}

// checkerboardTexture returns an 8x8 RGBA image with four 4x4 quadrants:
// red, blue, green, yellow. It is a real image asset uploaded through a
// VkImage + VkSampler + descriptor set.
func checkerboardTexture() []byte {
	const size = 8
	quadrants := [4][4]uint8{
		{255, 0, 0, 255},   // top-left red
		{0, 0, 255, 255},   // top-right blue
		{0, 255, 0, 255},   // bottom-left green
		{255, 255, 0, 255}, // bottom-right yellow
	}
	pixels := make([]byte, size*size*4)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			quadrant := 0
			if x >= size/2 {
				quadrant++
			}
			if y >= size/2 {
				quadrant += 2
			}
			offset := (y*size + x) * 4
			copy(pixels[offset:offset+4], quadrants[quadrant][:])
		}
	}
	return pixels
}

// ─── TTF / Unicode glyph atlas ────────────────────────────────────────────────

type fontCell struct {
	col, row int
	advance  float64 // pixels
}

type fontAtlas struct {
	pixels []byte
	width  int
	height int
	cells  map[rune]fontCell
	face   font.Face
}

type glyphQuad struct {
	x, y, w, h     float64
	r, g, b, a     uint8
	u0, v0, u1, v1 float64
}

// buildFontAtlas rasterises selected Unicode ranges from Go Regular (a real
// OpenType font embedded in golang.org/x/image) into a fixed-cell R8 atlas.
// It uses real glyph bounds/advances and applies font.Face.Kern between runes.
// There is no shaping: complex scripts and contextual forms are out of scope.
func buildFontAtlas(t *testing.T) *fontAtlas {
	t.Helper()

	parsed, err := opentype.Parse(goregular.TTF)
	if err != nil {
		t.Fatalf("parse Go Regular TTF: %v", err)
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{
		Size:    fontSize,
		DPI:     72,
		Hinting: font.HintingNone,
	})
	if err != nil {
		t.Fatalf("create OpenType face: %v", err)
	}
	t.Cleanup(func() { _ = face.Close() })

	var runes []rune
	for _, r := range []rune{'?'} {
		runes = append(runes, r)
	}
	for _, span := range [][2]rune{
		{0x20, 0x7E},   // printable ASCII
		{0xA0, 0xFF},   // Latin-1 supplement
		{0x370, 0x3FF}, // Greek
		{0x400, 0x4FF}, // Cyrillic
	} {
		for r := span[0]; r <= span[1]; r++ {
			if r == '?' {
				continue
			}
			if _, _, ok := face.GlyphBounds(r); ok {
				runes = append(runes, r)
			}
		}
	}

	rows := (len(runes) + atlasColumns - 1) / atlasColumns
	atlas := &fontAtlas{
		pixels: make([]byte, atlasColumns*cellW*rows*cellH),
		width:  atlasColumns * cellW,
		height: rows * cellH,
		cells:  make(map[rune]fontCell, len(runes)),
		face:   face,
	}

	cell := image.NewAlpha(image.Rect(0, 0, cellW, cellH))
	for i, r := range runes {
		draw.Draw(cell, cell.Bounds(), image.Transparent, image.Point{}, draw.Src)
		drawer := &font.Drawer{
			Dst:  cell,
			Src:  image.NewUniform(color.Alpha{A: 255}),
			Face: face,
			Dot:  fixed.P(glyphPad, baseline),
		}
		drawer.DrawString(string(r))

		col := i % atlasColumns
		row := i / atlasColumns
		for y := 0; y < cellH; y++ {
			copy(atlas.pixels[(row*cellH+y)*atlas.width+col*cellW:],
				cell.Pix[y*cell.Stride:y*cell.Stride+cellW])
		}
		advance, _ := face.GlyphAdvance(r)
		atlas.cells[r] = fontCell{col: col, row: row, advance: float64(advance) / 64.0}
	}

	return atlas
}

// layoutText converts one display-list text run into per-glyph quads. Pen
// positions use real advances and font.Face.Kern; each quad is clipped to the
// text run bounds and carries atlas UVs.
func (a *fontAtlas) layoutText(text string, x, y float64, color color.RGBA, bounds engine.Rect) []glyphQuad {
	pen := x
	var previous rune
	havePrevious := false
	var quads []glyphQuad

	for _, r := range text {
		cell, ok := a.cells[r]
		if !ok {
			r = '?'
			cell = a.cells[r]
		}
		if havePrevious {
			if kern, ok := a.face.(interface {
				Kern(rune, rune) fixed.Int26_6
			}); ok {
				pen += float64(kern.Kern(previous, r)) / 64.0
			}
		}
		previous = r
		havePrevious = true

		qx0 := pen - glyphPad
		qy0 := y
		qx1 := qx0 + cellW
		qy1 := qy0 + cellH

		cx0 := math.Max(qx0, bounds.X)
		cy0 := math.Max(qy0, bounds.Y)
		cx1 := math.Min(qx1, bounds.X+bounds.Width)
		cy1 := math.Min(qy1, bounds.Y+bounds.Height)
		if cx1 > cx0 && cy1 > cy0 {
			atlasX := float64(cell.col * cellW)
			atlasY := float64(cell.row * cellH)
			quads = append(quads, glyphQuad{
				x: cx0, y: cy0, w: cx1 - cx0, h: cy1 - cy0,
				r: color.R, g: color.G, b: color.B, a: color.A,
				u0: (atlasX + (cx0 - qx0)) / float64(a.width),
				v0: (atlasY + (cy0 - qy0)) / float64(a.height),
				u1: (atlasX + (cx1 - qx0)) / float64(a.width),
				v1: (atlasY + (cy1 - qy0)) / float64(a.height),
			})
		}

		pen += cell.advance
	}
	return quads
}

// writeDisplayList serialises rect/image/glyph commands into the small text
// format consumed by vulkan_displaylist.c. It returns the exact glyph quads so
// the test can composite the expected pixels independently.
func writeDisplayList(t *testing.T, path, atlasPath, texturePath string, atlas *fontAtlas, list *nilrender.DisplayList) []glyphQuad {
	t.Helper()

	if list == nil {
		t.Fatal("nil display list")
	}

	var builder strings.Builder
	builder.WriteString("# generated from ui/render.BuildDisplayList + TTF layout\n")
	fmt.Fprintf(&builder, "size %d %d\n", canvasW, canvasH)
	builder.WriteString("clear 16 32 48 255\n")
	fmt.Fprintf(&builder, "atlas %d %d %s\n", atlas.width, atlas.height, atlasPath)
	fmt.Fprintf(&builder, "texture 8 8 %s\n", texturePath)

	rects, texts, images, skipped := 0, 0, 0, 0
	var glyphs []glyphQuad
	for _, cmd := range list.Cmds {
		switch cmd.Kind {
		case "rect":
			rects++
			fmt.Fprintf(&builder, "rect %g %g %g %g %d %d %d %d\n",
				cmd.X, cmd.Y, cmd.W, cmd.H, cmd.R, cmd.G, cmd.B, cmd.A)
		case "image":
			images++
			fmt.Fprintf(&builder, "image %g %g %g %g %d %d %d %d 4\n",
				cmd.X, cmd.Y, cmd.W, cmd.H, cmd.R, cmd.G, cmd.B, cmd.A)
		case "text":
			texts++
			bounds := engine.Rect{X: cmd.X, Y: cmd.Y, Width: cmd.W, Height: cmd.H}
			run := atlas.layoutText(cmd.Text, cmd.X, cmd.Y,
				color.RGBA{R: cmd.R, G: cmd.G, B: cmd.B, A: cmd.A}, bounds)
			glyphs = append(glyphs, run...)
			for _, g := range run {
				fmt.Fprintf(&builder, "glyph %g %g %g %g %d %d %d %d %.9f %.9f %.9f %.9f\n",
					g.x, g.y, g.w, g.h, g.r, g.g, g.b, g.a,
					g.u0, g.v0, g.u1, g.v1)
			}
		default:
			skipped++
		}
	}
	if rects != 4 || texts != 1 || len(glyphs) != 4 || images != 1 {
		t.Fatalf("display list produced %d rects, %d texts, %d glyphs, %d images; want 4, 1, 4, 1 (skipped %d)",
			rects, texts, len(glyphs), images, skipped)
	}
	t.Logf("display list: %d rects, %d text runs -> %d glyph quads, %d image(s), %d other commands skipped",
		rects, texts, len(glyphs), images, skipped)

	if err := os.WriteFile(path, []byte(builder.String()), 0o600); err != nil {
		t.Fatalf("write display list: %v", err)
	}
	return glyphs
}

// assertTextComposition rebuilds the expected pixels by compositing the same
// glyph quads over the background with the atlas coverage values, then compares
// the whole text region. Anti-aliasing means a one-step UNORM tolerance is
// allowed.
func assertTextComposition(t *testing.T, actual []byte, atlas *fontAtlas, glyphs []glyphQuad, region image.Rectangle, background [4]uint8) int {
	t.Helper()

	expected := make([]float64, canvasW*canvasH*4)
	for y := 0; y < canvasH; y++ {
		for x := 0; x < canvasW; x++ {
			offset := (y*canvasW + x) * 4
			for c := 0; c < 4; c++ {
				expected[offset+c] = float64(background[c])
			}
		}
	}

	for _, g := range glyphs {
		for y := int(g.y); y < int(g.y+g.h); y++ {
			for x := int(g.x); x < int(g.x+g.w); x++ {
				u := g.u0 + (float64(x)+0.5-float64(g.x))/g.w*(g.u1-g.u0)
				v := g.v0 + (float64(y)+0.5-float64(g.y))/g.h*(g.v1-g.v0)
				tx := int(u * float64(atlas.width))
				ty := int(v * float64(atlas.height))
				if tx < 0 {
					tx = 0
				}
				if tx >= atlas.width {
					tx = atlas.width - 1
				}
				if ty < 0 {
					ty = 0
				}
				if ty >= atlas.height {
					ty = atlas.height - 1
				}
				coverage := float64(atlas.pixels[ty*atlas.width+tx]) / 255.0
				alpha := coverage * float64(g.a) / 255.0
				offset := (y*canvasW + x) * 4
				for c := 0; c < 4; c++ {
					src := [4]float64{float64(g.r), float64(g.g), float64(g.b), float64(g.a)}[c]
					expected[offset+c] = src*alpha + expected[offset+c]*(1-alpha)
				}
			}
		}
	}

	lit := 0
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			offset := (y*canvasW + x) * 4
			nonBackground := false
			for c := 0; c < 3; c++ {
				got := int(actual[offset+c])
				want := int(math.Round(expected[offset+c]))
				if got < want-1 || got > want+1 {
					wire := (y*canvasW + x) * 4
					t.Fatalf("text pixel (%d,%d) channel %d = %d, want %d±1 (got=%02x%02x%02x%02x want=%02x%02x%02x%02x)",
						x, y, c, got, want,
						actual[wire], actual[wire+1], actual[wire+2], actual[wire+3],
						int(math.Round(expected[wire])), int(math.Round(expected[wire+1])),
						int(math.Round(expected[wire+2])), int(math.Round(expected[wire+3])))
				}
				if got != int(background[c]) {
					nonBackground = true
				}
			}
			if nonBackground {
				lit++
			}
		}
	}
	return lit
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
	vert      string
	frag      string
	textVert  string
	textFrag  string
	imageVert string
	imageFrag string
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
		{name: "imageVert", source: shaderPath(t, "image.vert"), output: filepath.Join(dir, "image.vert.spv")},
		{name: "imageFrag", source: shaderPath(t, "image.frag"), output: filepath.Join(dir, "image.frag.spv")},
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
		case "imageVert":
			set.imageVert = job.output
		case "imageFrag":
			set.imageFrag = job.output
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
