package layout

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func sizedNode(id, widgetType string, width, height float64) *engine.WidgetNode {
	node := engine.NewWidgetNode(id, widgetType)
	node.Props["width"] = width
	node.Props["height"] = height
	return node
}

func TestFullFlexWrappingRowsAndColumns(t *testing.T) {
	root := engine.NewWidgetNode("root", "Row")
	root.Props["wrap"] = true
	root.Props["spacing"] = 10.0
	children := []*engine.WidgetNode{sizedNode("a", "Button", 60, 20), sizedNode("b", "Button", 60, 20), sizedNode("c", "Button", 60, 20), sizedNode("d", "Button", 60, 20)}
	for _, child := range children {
		root.AddChild(child)
	}
	ComputeLayout(root, LayoutContext{ViewportWidth: 130, ViewportHeight: 100})
	if children[0].Bounds.X != 0 || children[0].Bounds.Y != 0 || children[1].Bounds.X != 70 || children[1].Bounds.Y != 0 {
		t.Fatalf("first line=%+v %+v", children[0].Bounds, children[1].Bounds)
	}
	if children[2].Bounds.X != 0 || children[2].Bounds.Y != 30 || children[3].Bounds.X != 70 || children[3].Bounds.Y != 30 {
		t.Fatalf("second line=%+v %+v", children[2].Bounds, children[3].Bounds)
	}

	column := engine.NewWidgetNode("column", "Column")
	column.Props["flexWrap"] = "wrap"
	column.Props["spacing"] = 10.0
	a := sizedNode("a", "Button", 20, 60)
	b := sizedNode("b", "Button", 20, 60)
	c := sizedNode("c", "Button", 20, 60)
	column.AddChild(a)
	column.AddChild(b)
	column.AddChild(c)
	ComputeLayout(column, LayoutContext{ViewportWidth: 100, ViewportHeight: 130})
	if c.Bounds.X != 30 || c.Bounds.Y != 0 {
		t.Fatalf("column wrapped=%+v", c.Bounds)
	}
}

func TestFlexShrinkMinMaxGrowBasisAndSelfAlign(t *testing.T) {
	shrinkRoot := engine.NewWidgetNode("shrink", "Row")
	a := sizedNode("a", "Button", 80, 20)
	b := sizedNode("b", "Button", 80, 20)
	a.Props["minWidth"] = 50.0
	b.Props["minWidth"] = 50.0
	shrinkRoot.AddChild(a)
	shrinkRoot.AddChild(b)
	ComputeLayout(shrinkRoot, LayoutContext{ViewportWidth: 100, ViewportHeight: 50})
	if a.Bounds.Width != 50 || b.Bounds.Width != 50 {
		t.Fatalf("shrink a=%+v b=%+v", a.Bounds, b.Bounds)
	}

	maxRoot := engine.NewWidgetNode("max", "Row")
	capped := sizedNode("capped", "Button", 100, 20)
	capped.Props["maxWidth"] = 50.0
	maxRoot.AddChild(capped)
	ComputeLayout(maxRoot, LayoutContext{ViewportWidth: 100, ViewportHeight: 50})
	if capped.Bounds.Width != 50 {
		t.Fatalf("max=%+v", capped.Bounds)
	}
	growRoot := engine.NewWidgetNode("grow", "Row")
	growing := sizedNode("growing", "Button", 10, 20)
	growing.Props["flexGrow"] = 1.0
	growing.Props["maxWidth"] = 50.0
	growRoot.AddChild(growing)
	ComputeLayout(growRoot, LayoutContext{ViewportWidth: 100, ViewportHeight: 50})
	if growing.Bounds.Width != 50 {
		t.Fatalf("grow max=%+v", growing.Bounds)
	}
	basisRoot := engine.NewWidgetNode("basis", "Row")
	basis := sizedNode("basis", "Button", 10, 20)
	basis.Props["flexBasis"] = 40.0
	basisRoot.AddChild(basis)
	ComputeLayout(basisRoot, LayoutContext{ViewportWidth: 40, ViewportHeight: 50})
	if basis.Bounds.Width != 40 {
		t.Fatalf("basis=%+v", basis.Bounds)
	}
	selfRoot := engine.NewWidgetNode("self", "Row")
	selfRoot.Props["alignItems"] = "flex-start"
	inside := sizedNode("inside", "Button", 20, 20)
	inside.Props["alignSelf"] = "flex-end"
	selfRoot.AddChild(inside)
	ComputeLayout(selfRoot, LayoutContext{ViewportWidth: 50, ViewportHeight: 50})
	if inside.Bounds.Y != 30 {
		t.Fatalf("align self=%+v", inside.Bounds)
	}
}

func TestBaselineAndVisualJSONGolden(t *testing.T) {
	root := engine.NewWidgetNode("root", "Row")
	root.Props["alignItems"] = "baseline"
	text := engine.NewWidgetNode("text", "Text")
	text.Props["text"] = "A"
	text.Props["fontSize"] = 14.0
	button := sizedNode("button", "Button", 30, 40)
	root.AddChild(text)
	root.AddChild(button)
	ComputeLayout(root, LayoutContext{ViewportWidth: 200, ViewportHeight: 100})
	if text.Bounds.Y != 14 || button.Bounds.Y != 0 {
		t.Fatalf("baseline text=%+v button=%+v", text.Bounds, button.Bounds)
	}

	// Stable JSON layout golden (pixels are not required); generated once and
	// checked in. It captures complete output for wrapping + alignment.
	goldenRoot := engine.NewWidgetNode("root", "Row")
	goldenRoot.Props["wrap"] = true
	goldenRoot.Props["spacing"] = 8.0
	goldenRoot.Props["alignItems"] = "center"
	for i, width := range []float64{50, 70, 40} {
		child := sizedNode(string(rune('a'+i)), "Button", width, 24)
		child.AddChild(engine.NewWidgetNode("label", "Text"))
		goldenRoot.AddChild(child)
	}
	ComputeLayout(goldenRoot, LayoutContext{ViewportWidth: 120, ViewportHeight: 100})
	output, err := json.MarshalIndent(goldenRoot, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if update := os.Getenv("UPDATE_GOLDEN"); update == "1" {
		if err := os.WriteFile("testdata/flex_wrap_align.json", output, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := os.ReadFile("testdata/flex_wrap_align.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != string(expected) {
		t.Fatalf("golden mismatch\nwant:\n%s\n\ngot:\n%s", expected, output)
	}
}
