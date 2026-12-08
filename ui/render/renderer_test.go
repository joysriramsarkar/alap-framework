package render

import (
	"errors"
	"image"
	"image/color"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func TestFrameLifecycleValidation(t *testing.T) {
	r := NewSoftwareRenderer()

	if err := r.DrawRect(engine.Rect{Width: 1, Height: 1}, DefaultStyle()); !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("DrawRect before BeginFrame = %v, want ErrNoActiveFrame", err)
	}
	if err := r.DrawText("x", DefaultTextStyle(), engine.Rect{Width: 10, Height: 10}); !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("DrawText before BeginFrame = %v, want ErrNoActiveFrame", err)
	}
	if err := r.DrawImage(nil, engine.Rect{Width: 10, Height: 10}); !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("DrawImage before BeginFrame = %v, want ErrNoActiveFrame", err)
	}
	if frame, err := r.EndFrame(); frame != nil || !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("EndFrame before BeginFrame = (%v, %v), want (nil, ErrNoActiveFrame)", frame, err)
	}

	if err := r.BeginFrame(20, 10); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	if err := r.BeginFrame(20, 10); !errors.Is(err, ErrFrameAlreadyActive) {
		t.Fatalf("double BeginFrame = %v, want ErrFrameAlreadyActive", err)
	}
	if err := r.DrawRect(engine.Rect{X: 1, Y: 1, Width: 2, Height: 2}, DefaultStyle()); err != nil {
		t.Fatalf("DrawRect: %v", err)
	}

	frame, err := r.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
	if frame.Width != 20 || frame.Height != 10 {
		t.Fatalf("frame size = %dx%d, want 20x10", frame.Width, frame.Height)
	}
	if frame.DrawCalls != 1 {
		t.Fatalf("DrawCalls = %d, want 1", frame.DrawCalls)
	}
	if frame.Empty() {
		t.Fatal("frame with one draw call reported Empty")
	}
	if frame.Image == nil || frame.Image.Bounds() != image.Rect(0, 0, 20, 10) {
		t.Fatalf("frame image bounds = %v, want 20x10", frame.Image.Bounds())
	}
	if _, err := r.EndFrame(); !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("double EndFrame = %v, want ErrNoActiveFrame", err)
	}
}

func TestEmptyAndZeroSizeFrames(t *testing.T) {
	r := NewSoftwareRenderer()

	if err := r.BeginFrame(0, 0); err != nil {
		t.Fatalf("BeginFrame(0,0): %v", err)
	}
	if err := r.DrawRect(engine.Rect{X: 0, Y: 0, Width: 0, Height: 0}, DefaultStyle()); err != nil {
		t.Fatalf("zero-size DrawRect: %v", err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
	if !frame.Empty() || frame.DrawCalls != 0 {
		t.Fatalf("empty frame DrawCalls = %d, Empty = %v", frame.DrawCalls, frame.Empty())
	}
	if frame.Width != 0 || frame.Height != 0 {
		t.Fatalf("frame size = %dx%d, want 0x0", frame.Width, frame.Height)
	}
	if frame.Image == nil {
		t.Fatal("empty frame image is nil")
	}

	// Negative dimensions and non-finite rects must not panic.
	if err := r.BeginFrame(-4, -2); err != nil {
		t.Fatalf("BeginFrame(-4,-2): %v", err)
	}
	for _, rect := range []engine.Rect{
		{X: -1, Y: -1, Width: -5, Height: -5},
		{X: 0, Y: 0, Width: 0, Height: 10},
		{X: 0, Y: 0, Width: 10, Height: 0},
	} {
		if err := r.DrawRect(rect, Style{}); err != nil {
			t.Fatalf("DrawRect(%+v): %v", rect, err)
		}
	}
	frame, err = r.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame after negative size: %v", err)
	}
	if frame.Width != 0 || frame.Height != 0 {
		t.Fatalf("negative frame size = %dx%d, want 0x0", frame.Width, frame.Height)
	}
}

func TestDrawRectClipping(t *testing.T) {
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(10, 10); err != nil {
		t.Fatal(err)
	}
	red := color.RGBA{R: 255, A: 255}
	if err := r.DrawRect(engine.Rect{X: -5, Y: -5, Width: 10, Height: 10}, Style{Fill: red}); err != nil {
		t.Fatal(err)
	}
	// A fully off-surface rectangle is silently clipped and does not count.
	if err := r.DrawRect(engine.Rect{X: 100, Y: 100, Width: 5, Height: 5}, Style{Fill: red}); err != nil {
		t.Fatal(err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.DrawCalls != 1 {
		t.Fatalf("DrawCalls = %d, want 1", frame.DrawCalls)
	}
	if got := frame.Image.RGBAAt(0, 0); got != red {
		t.Fatalf("pixel (0,0) = %v, want %v", got, red)
	}
	if got := frame.Image.RGBAAt(4, 4); got != red {
		t.Fatalf("pixel (4,4) = %v, want %v", got, red)
	}
	if got := frame.Image.RGBAAt(5, 5); got.A != 0 {
		t.Fatalf("pixel (5,5) should be outside the clipped rect, got %v", got)
	}
	if got := frame.Image.RGBAAt(9, 9); got.A != 0 {
		t.Fatalf("pixel (9,9) should be outside the clipped rect, got %v", got)
	}
}

func TestDrawRectNormalizesNegativeSize(t *testing.T) {
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(10, 10); err != nil {
		t.Fatal(err)
	}
	blue := color.RGBA{B: 255, A: 255}
	if err := r.DrawRect(engine.Rect{X: 10, Y: 0, Width: -5, Height: 5}, Style{Fill: blue}); err != nil {
		t.Fatal(err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if got := frame.Image.RGBAAt(7, 2); got != blue {
		t.Fatalf("pixel (7,2) = %v, want %v", got, blue)
	}
	if got := frame.Image.RGBAAt(4, 2); got.A != 0 {
		t.Fatalf("pixel (4,2) should be untouched, got %v", got)
	}
}

func TestStyleDefaults(t *testing.T) {
	style := DefaultStyle()
	if style.Fill == nil {
		t.Fatal("DefaultStyle fill is nil")
	}
	if got := style.Fill.(color.RGBA); got != (color.RGBA{A: 255}) {
		t.Fatalf("DefaultStyle fill = %v, want opaque black", got)
	}
	if style.StrokeWidth != 1 || style.CornerRadius != 0 {
		t.Fatalf("DefaultStyle = %+v", style)
	}

	textStyle := DefaultTextStyle()
	if textStyle.FontSize != DefaultFontSize || textStyle.Align != AlignLeft || textStyle.Color == nil {
		t.Fatalf("DefaultTextStyle = %+v", textStyle)
	}
	if got := textStyle.Color.(color.RGBA); got != (color.RGBA{A: 255}) {
		t.Fatalf("DefaultTextStyle color = %v, want opaque black", got)
	}

	// The zero style must still paint an opaque black rectangle.
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(2, 2); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawRect(engine.Rect{Width: 2, Height: 2}, Style{}); err != nil {
		t.Fatal(err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if got := frame.Image.RGBAAt(0, 0); got != (color.RGBA{A: 255}) {
		t.Fatalf("zero-style fill = %v, want opaque black", got)
	}

	// Zero text style falls back to the default size and colour.
	if err := r.BeginFrame(40, 20); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawText("A", TextStyle{}, engine.Rect{Width: 40, Height: 20}); err != nil {
		t.Fatal(err)
	}
	textFrame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if textFrame.Empty() {
		t.Fatal("zero text style produced an empty frame")
	}
	if textFrame.Image.RGBAAt(0, 0).A == 0 && !hasOpaquePixel(textFrame.Image) {
		t.Fatal("zero text style drew nothing")
	}
}

func TestDrawTextAndClipping(t *testing.T) {
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(80, 30); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawText("Hi\nOk", DefaultTextStyle(), engine.Rect{Width: 80, Height: 30}); err != nil {
		t.Fatal(err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.DrawCalls != 1 {
		t.Fatalf("DrawCalls = %d, want 1", frame.DrawCalls)
	}
	if !hasOpaquePixel(frame.Image) {
		t.Fatal("DrawText produced no visible pixels")
	}

	// Text must be clipped to its declared bounds.
	if err := r.BeginFrame(10, 10); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawText("MMMMMMMM", TextStyle{FontSize: 21}, engine.Rect{Width: 5, Height: 5}); err != nil {
		t.Fatal(err)
	}
	clipped, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			if (x >= 5 || y >= 5) && clipped.Image.RGBAAt(x, y).A != 0 {
				t.Fatalf("text leaked outside bounds at (%d,%d): %v", x, y, clipped.Image.RGBAAt(x, y))
			}
		}
	}

	// Fully off-surface text is a no-op and must not panic.
	if err := r.BeginFrame(10, 10); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawText("hidden", DefaultTextStyle(), engine.Rect{X: 100, Y: 100, Width: 50, Height: 20}); err != nil {
		t.Fatalf("off-surface DrawText: %v", err)
	}
	off, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if !off.Empty() {
		t.Fatalf("off-surface text recorded %d draw calls", off.DrawCalls)
	}
}

func TestDrawImageAndPlaceholder(t *testing.T) {
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(8, 8); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawImagePlaceholder(engine.Rect{X: 1, Y: 1, Width: 6, Height: 6}, Style{}); err != nil {
		t.Fatal(err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.DrawCalls != 1 {
		t.Fatalf("placeholder DrawCalls = %d, want 1", frame.DrawCalls)
	}
	if frame.Image.RGBAAt(4, 4).A == 0 {
		t.Fatal("placeholder did not paint inside its bounds")
	}
	if got := frame.Image.RGBAAt(5, 2); got != (color.RGBA{R: 0xE5, G: 0xE5, B: 0xEA, A: 255}) {
		t.Fatalf("placeholder fill = %v, want default neutral fill", got)
	}
	if frame.Image.RGBAAt(0, 0).A != 0 {
		t.Fatal("placeholder painted outside its bounds")
	}

	src := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 200, G: 10, B: 20, A: 255})
		}
	}
	if err := r.BeginFrame(4, 4); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawImage(src, engine.Rect{Width: 4, Height: 4}); err != nil {
		t.Fatal(err)
	}
	scaled, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if got := scaled.Image.RGBAAt(3, 3); got != (color.RGBA{R: 200, G: 10, B: 20, A: 255}) {
		t.Fatalf("scaled image pixel = %v", got)
	}

	// A nil image uses the placeholder path.
	if err := r.BeginFrame(4, 4); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawImage(nil, engine.Rect{Width: 4, Height: 4}); err != nil {
		t.Fatal(err)
	}
	nilFrame, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}
	if nilFrame.Empty() {
		t.Fatal("nil image produced an empty frame")
	}
}

func TestFramesAreSnapshots(t *testing.T) {
	r := NewSoftwareRenderer()
	red := color.RGBA{R: 255, A: 255}

	if err := r.BeginFrame(1, 1); err != nil {
		t.Fatal(err)
	}
	if err := r.DrawRect(engine.Rect{Width: 1, Height: 1}, Style{Fill: red}); err != nil {
		t.Fatal(err)
	}
	first, err := r.EndFrame()
	if err != nil {
		t.Fatal(err)
	}

	if err := r.BeginFrame(1, 1); err != nil {
		t.Fatal(err)
	}
	green := color.RGBA{G: 255, A: 255}
	if err := r.DrawRect(engine.Rect{Width: 1, Height: 1}, Style{Fill: green}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.EndFrame(); err != nil {
		t.Fatal(err)
	}

	if got := first.Image.RGBAAt(0, 0); got != red {
		t.Fatalf("first frame mutated after next frame: %v, want %v", got, red)
	}
}

func TestNoPanicOnInvalidRects(t *testing.T) {
	r := NewSoftwareRenderer()
	if err := r.BeginFrame(5, 5); err != nil {
		t.Fatal(err)
	}
	invalid := []engine.Rect{
		{X: -1e308, Y: -1e308, Width: 1e308, Height: 1e308},
		{X: 1e308, Y: 1e308, Width: 1e308, Height: 1e308},
		{X: 0, Y: 0, Width: -1e308, Height: -1e308},
	}
	for _, rect := range invalid {
		if err := r.DrawRect(rect, Style{}); err != nil {
			t.Fatalf("DrawRect(%+v): %v", rect, err)
		}
		if err := r.DrawText("x", DefaultTextStyle(), rect); err != nil {
			t.Fatalf("DrawText(%+v): %v", rect, err)
		}
		if err := r.DrawImagePlaceholder(rect, Style{}); err != nil {
			t.Fatalf("DrawImagePlaceholder(%+v): %v", rect, err)
		}
	}
	if _, err := r.EndFrame(); err != nil {
		t.Fatal(err)
	}
}

func hasOpaquePixel(img *image.RGBA) bool {
	if img == nil {
		return false
	}
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if img.RGBAAt(x, y).A != 0 {
				return true
			}
		}
	}
	return false
}
