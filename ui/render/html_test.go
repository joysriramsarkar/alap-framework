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
