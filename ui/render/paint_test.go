package render

import (
	"errors"
	"image/color"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/layout"
)

func paintTestTree() *engine.WidgetNode {
	page := engine.NewWidgetNode("page", "Page")
	page.SetProp("backgroundColor", "#FFFFFF")
	column := engine.NewWidgetNode("column", "Column")
	column.SetProp("padding", 8.0)
	text := engine.NewWidgetNode("title", "Text")
	text.SetProp("text", "Nil POS")
	text.SetProp("fontSize", 18.0)
	text.SetProp("height", 24.0)
	button := engine.NewWidgetNode("checkout", "Button")
	button.SetProp("text", "Checkout")
	button.SetProp("height", 40.0)
	input := engine.NewWidgetNode("query", "TextInput")
	input.SetProp("placeholder", "Search")
	input.SetProp("height", 44.0)
	column.AddChild(text)
	column.AddChild(button)
	column.AddChild(input)
	page.AddChild(column)
	return page
}

func TestPaintTreeDrawsLaidOutWidgets(t *testing.T) {
	root := paintTestTree()
	layout.ComputeLayout(root, layout.LayoutContext{ViewportWidth: 240, ViewportHeight: 180, Scale: 1})

	renderer := NewSoftwareRenderer()
	if err := renderer.BeginFrame(240, 180); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	if err := PaintTree(renderer, root, PaintOptions{}); err != nil {
		t.Fatalf("PaintTree: %v", err)
	}
	frame, err := renderer.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
	if frame.DrawCalls < 5 {
		t.Fatalf("draw calls = %d, want at least 5", frame.DrawCalls)
	}
	if frame.Empty() {
		t.Fatal("expected a non-empty frame")
	}

	// The page background must cover the top-left pixel and the button must
	// paint a different colour somewhere in its bounds.
	topLeft := frame.Image.RGBAAt(0, 0)
	if topLeft.A != 255 || topLeft.R != 255 || topLeft.G != 255 || topLeft.B != 255 {
		t.Fatalf("page background = %v, want opaque white", topLeft)
	}
	button := root.Children[0].Children[1]
	if !frameHasColor(frame.Image, button.Bounds, color.RGBA{R: 23, G: 107, B: 255, A: 255}) {
		t.Fatalf("button bounds %+v do not contain the button fill colour", button.Bounds)
	}
}

func TestPaintTreeNilAndInvisibleNodes(t *testing.T) {
	if err := PaintTree(nil, paintTestTree(), PaintOptions{}); !errors.Is(err, ErrNilRenderer) {
		t.Fatalf("nil renderer error = %v, want ErrNilRenderer", err)
	}

	renderer := NewSoftwareRenderer()
	if err := renderer.BeginFrame(10, 10); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	if err := PaintTree(renderer, nil, PaintOptions{}); err != nil {
		t.Fatalf("nil tree: %v", err)
	}
	invisible := engine.NewWidgetNode("hidden", "Text")
	invisible.SetProp("text", "secret")
	invisible.SetProp("visible", false)
	invisible.Bounds = engine.Rect{Width: 10, Height: 10}
	if err := PaintTree(renderer, invisible, PaintOptions{}); err != nil {
		t.Fatalf("invisible: %v", err)
	}
	zero := engine.NewWidgetNode("zero", "Text")
	zero.SetProp("text", "zero")
	if err := PaintTree(renderer, zero, PaintOptions{}); err != nil {
		t.Fatalf("zero bounds: %v", err)
	}
	frame, err := renderer.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
	if frame.DrawCalls != 0 {
		t.Fatalf("draw calls = %d, want 0", frame.DrawCalls)
	}
}

func TestPaintTreeRequiresActiveFrame(t *testing.T) {
	root := paintTestTree()
	layout.ComputeLayout(root, layout.LayoutContext{ViewportWidth: 100, ViewportHeight: 100})
	renderer := NewSoftwareRenderer()
	if err := PaintTree(renderer, root, PaintOptions{}); !errors.Is(err, ErrNoActiveFrame) {
		t.Fatalf("error = %v, want ErrNoActiveFrame", err)
	}
}

func TestPaintTreeCycleSafe(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	child := engine.NewWidgetNode("child", "Text")
	child.SetProp("text", "loop")
	child.Bounds = engine.Rect{Width: 20, Height: 20}
	root.AddChild(child)
	// Corrupt the tree with a cycle; painting must not recurse forever.
	child.AddChild(root)
	root.Bounds = engine.Rect{Width: 40, Height: 40}
	child.Bounds = engine.Rect{Width: 20, Height: 20}

	renderer := NewSoftwareRenderer()
	if err := renderer.BeginFrame(40, 40); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	if err := PaintTree(renderer, root, PaintOptions{}); err != nil {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := renderer.EndFrame(); err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
}

func TestPaintTreeColorAndAlignHelpers(t *testing.T) {
	node := engine.NewWidgetNode("", "Text")
	if got := numberProp(node, "fontSize", 12); got != 12 {
		t.Fatalf("numberProp default = %v", got)
	}
	if got := boolProp(node, "bold", true); got != true {
		t.Fatalf("boolProp default = %v", got)
	}
	node.SetProp("align", "center")
	if got := textAlignOf(node); got != AlignCenter {
		t.Fatalf("center align = %v", got)
	}
	node.SetProp("align", "right")
	if got := textAlignOf(node); got != AlignRight {
		t.Fatalf("right align = %v", got)
	}
	node.SetProp("align", "left")
	if got := textAlignOf(node); got != AlignLeft {
		t.Fatalf("left align = %v", got)
	}
	if got := parseColor(node, "color", color.Black); got != color.Black {
		t.Fatalf("missing colour should use fallback, got %v", got)
	}
}

func frameHasColor(img interface {
	RGBAAt(x, y int) color.RGBA
}, bounds engine.Rect, want color.RGBA) bool {
	x0, y0 := int(bounds.X), int(bounds.Y)
	x1, y1 := int(bounds.X+bounds.Width), int(bounds.Y+bounds.Height)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) == want {
				return true
			}
		}
	}
	return false
}
