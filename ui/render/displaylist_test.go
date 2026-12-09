package render

import (
	"image/color"
	"reflect"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/layout"
	nilrender "github.com/joysriramsarkar/nilLang/pkg/nilui/render"
)

func TestBuildDisplayListFromWidgetTree(t *testing.T) {
	root := paintTestTree()
	layout.ComputeLayout(root, layout.LayoutContext{ViewportWidth: 240, ViewportHeight: 180, Scale: 1})

	list, err := BuildDisplayList(root, DisplayListOptions{})
	if err != nil {
		t.Fatalf("BuildDisplayList: %v", err)
	}
	if list == nil || len(list.Cmds) < 5 {
		t.Fatalf("display list = %#v, want at least 5 commands", list)
	}

	var sawText, sawButtonFill bool
	for _, cmd := range list.Cmds {
		if cmd.Kind == "text" && cmd.Text == "Nil POS" {
			sawText = true
		}
		if cmd.Kind == "rect" {
			got := color.RGBA{R: cmd.R, G: cmd.G, B: cmd.B, A: cmd.A}
			if got == (color.RGBA{R: 23, G: 107, B: 255, A: 255}) {
				sawButtonFill = true
			}
		}
	}
	if !sawText {
		t.Fatalf("display list has no text command for the title: %#v", list.Cmds)
	}
	if !sawButtonFill {
		t.Fatalf("display list has no button fill command: %#v", list.Cmds)
	}

	surface := RenderDisplayList(list, 240, 180)
	if surface == nil {
		t.Fatal("RenderDisplayList returned nil")
	}
	nonTransparent := surface.NonBackgroundPixels(color.RGBA{})
	if nonTransparent == 0 {
		t.Fatal("software display-list surface contains no painted pixels")
	}
}

func TestBuildDisplayListDeterministic(t *testing.T) {
	root := paintTestTree()
	layout.ComputeLayout(root, layout.LayoutContext{ViewportWidth: 240, ViewportHeight: 180, Scale: 1})

	first, err := BuildDisplayList(root, DisplayListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildDisplayList(root, DisplayListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("display list output is not deterministic")
	}
}

func TestBuildDisplayListNilTree(t *testing.T) {
	list, err := BuildDisplayList(nil, DisplayListOptions{})
	if err != nil {
		t.Fatalf("nil tree: %v", err)
	}
	if list == nil || len(list.Cmds) != 0 {
		t.Fatalf("nil tree list = %#v, want empty", list)
	}
	if surface := RenderDisplayList(nil, 4, 4); surface == nil || surface.W != 4 || surface.H != 4 {
		t.Fatalf("nil display list surface = %#v", surface)
	}
}

func TestDisplayListRendererFrameLifecycle(t *testing.T) {
	r := &displayListRenderer{list: &nilrender.DisplayList{}}
	if _, err := r.EndFrame(); err != ErrNoActiveFrame {
		t.Fatalf("EndFrame before BeginFrame = %v, want ErrNoActiveFrame", err)
	}
	if err := r.BeginFrame(10, 20); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	frame, err := r.EndFrame()
	if err != nil {
		t.Fatalf("EndFrame: %v", err)
	}
	if frame.Width != 10 || frame.Height != 20 {
		t.Fatalf("frame = %#v", frame)
	}
}
