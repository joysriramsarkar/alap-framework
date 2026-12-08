package render

import (
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func TestRenderHTMLSafeProjectionAndInteractiveNodes(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	text := engine.NewWidgetNode("text", "Text")
	text.SetProp("text", `<script>alert("x")</script>`)
	button := engine.NewWidgetNode("button", "Button")
	button.SetProp("label", "Save & Continue")
	input := engine.NewWidgetNode("input", "TextInput")
	input.SetProp("value", `" autofocus`)
	input.SetProp("placeholder", "Name")
	root.AddChild(text)
	root.AddChild(button)
	root.AddChild(input)
	output := RenderHTML(root)
	if strings.Contains(output, `<script>alert("x")</script>`) {
		t.Fatalf("unsafe HTML=%s", output)
	}
	if !strings.Contains(output, `&lt;script&gt;`) || !strings.Contains(output, "Save &amp; Continue") || !strings.Contains(output, `value="&#34; autofocus"`) {
		t.Fatalf("output=%s", output)
	}
	page := RenderHTMLPage("A&B", root)
	if !strings.Contains(page, "<title>A&amp;B</title>") {
		t.Fatal(page)
	}
}

func TestRenderHTMLCanonicalInputAndBadge(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	input := engine.NewWidgetNode("search", "Input")
	input.SetProp("inputType", "search")
	input.SetProp("value", "chai")
	input.SetProp("placeholder", "Search & filter")
	input.SetProp("label", `Products "all"`)
	badge := engine.NewWidgetNode("badge", "Badge")
	badge.SetProp("text", `<b>stock</b>`)
	badge.SetProp("variant", "success")
	root.AddChild(input)
	root.AddChild(badge)

	output := RenderHTML(root)
	for _, want := range []string{
		`type="search"`,
		`value="chai"`,
		`placeholder="Search &amp; filter"`,
		`aria-label="Products &#34;all&#34;"`,
		`data-variant="success"`,
		`&lt;b&gt;stock&lt;/b&gt;`,
	} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, `<b>stock</b>`) {
		t.Fatal("badge text was not escaped")
	}
}
