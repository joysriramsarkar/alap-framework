package bridge_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/bridge"
	"github.com/joysriramsarkar/alap-framework/ui/engine"

	canonicalui "github.com/joysriramsarkar/nilLang/pkg/alap/ui"
)

func TestTagAndWidgetTypeMapping(t *testing.T) {
	tagCases := map[string]string{
		"Text":        "span",
		"Label":       "span",
		"Button":      "button",
		"TextInput":   "input",
		"Image":       "img",
		"Divider":     "hr",
		"Column":      "div",
		"Row":         "div",
		"Flex":        "div",
		"Spacer":      "span",
		"Page":        "main",
		"List":        "ul",
		"ListItem":    "li",
		"Link":        "a",
		"CustomThing": "div",
	}
	for widgetType, want := range tagCases {
		if got := bridge.TagForWidgetType(widgetType); got != want {
			t.Errorf("TagForWidgetType(%q) = %q, want %q", widgetType, got, want)
		}
	}

	reverseCases := map[string]string{
		"button":   "Button",
		"input":    "TextInput",
		"img":      "Image",
		"hr":       "Divider",
		"div":      "Div",
		"span":     "Text",
		"main":     "Page",
		"ul":       "List",
		"li":       "ListItem",
		"progress": "ProgressBar",
		"dialog":   "Dialog",
		"canvas":   "Canvas",
	}
	for tag, want := range reverseCases {
		if got := bridge.WidgetTypeForTag(tag); got != want {
			t.Errorf("WidgetTypeForTag(%q) = %q, want %q", tag, got, want)
		}
	}
	if got := bridge.WidgetTypeForTag("  BUTTON "); got != "Button" {
		t.Errorf("WidgetTypeForTag should trim and fold case, got %q", got)
	}
}

func TestToCanonicalPreservesTextIDKeyPropsAndEvents(t *testing.T) {
	node := engine.NewWidgetNode("greeting", "Text")
	node.SetProp("text", "Hello")
	node.SetProp("fontSize", 18.0)
	node.SetProp("bold", true)
	node.SetProp("key", "hero")
	node.SetEvent("onClick", func(args ...interface{}) {})

	vnode := bridge.ToCanonical(node)
	if vnode == nil {
		t.Fatal("ToCanonical returned nil")
	}
	if vnode.Type != canonicalui.VNodeElement {
		t.Fatalf("Type = %q, want ELEMENT", vnode.Type)
	}
	if vnode.Tag != "span" {
		t.Fatalf("Tag = %q, want span", vnode.Tag)
	}
	if vnode.ID != "greeting" {
		t.Fatalf("ID = %q, want greeting", vnode.ID)
	}
	if vnode.Key != "hero" {
		t.Fatalf("Key = %q, want hero", vnode.Key)
	}
	if vnode.Text != "Hello" {
		t.Fatalf("Text = %q, want Hello", vnode.Text)
	}
	if got := vnode.Attrs["text"]; got != "Hello" {
		t.Fatalf("attrs[text] = %q, want Hello", got)
	}
	if got := vnode.Attrs["fontSize"]; got != "18" {
		t.Fatalf("attrs[fontSize] = %q, want 18", got)
	}
	if got := vnode.Attrs["bold"]; got != "true" {
		t.Fatalf("attrs[bold] = %q, want true", got)
	}
	if got := vnode.Attrs[bridge.WidgetTypeAttr]; got != "Text" {
		t.Fatalf("%s = %q, want Text", bridge.WidgetTypeAttr, got)
	}
	if _, ok := vnode.Attrs[bridge.KeyProp]; ok {
		t.Fatalf("key prop should be promoted to VNode.Key, not kept as an attr")
	}
	if got := vnode.Events["onClick"]; got != "onClick" {
		t.Fatalf("events[onClick] = %q, want onClick", got)
	}

	back := bridge.FromCanonical(vnode)
	if back.Type != "Text" || back.ID != "greeting" {
		t.Fatalf("back = type %q id %q", back.Type, back.ID)
	}
	if got := back.Props["text"]; got != "Hello" {
		t.Fatalf("back text = %#v, want Hello", got)
	}
	if got := back.Props["fontSize"]; got != float64(18) {
		t.Fatalf("back fontSize = %#v, want float64(18)", got)
	}
	if got := back.Props["bold"]; got != true {
		t.Fatalf("back bold = %#v, want true", got)
	}
	if got := back.Props[bridge.KeyProp]; got != "hero" {
		t.Fatalf("back key = %#v, want hero", got)
	}
	if _, ok := back.Events["onClick"]; !ok {
		t.Fatal("back event name onClick was lost")
	}
	if back.Events["onClick"] != nil {
		t.Fatal("restored event should be a name only (nil handler)")
	}
}

func TestNestedTreeRoundTripAndParentLinks(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	row := engine.NewWidgetNode("row", "Row")
	root.AddChild(row)

	text := engine.NewWidgetNode("title", "Text")
	text.SetProp("text", "Hello")
	row.AddChild(text)

	button := engine.NewWidgetNode("go", "Button")
	button.SetProp("text", "Go")
	button.SetProp("disabled", false)
	button.SetEvent("onClick", func(args ...interface{}) {})
	row.AddChild(button)

	input := engine.NewWidgetNode("name", "TextInput")
	input.SetProp("placeholder", "Name")
	input.SetProp("fontSize", 14.0)
	root.AddChild(input)

	vnode := bridge.ToCanonical(root)
	if vnode.Tag != "div" || vnode.Attrs[bridge.WidgetTypeAttr] != "Column" {
		t.Fatalf("root canonical node = tag %q type %q", vnode.Tag, vnode.Attrs[bridge.WidgetTypeAttr])
	}
	if len(vnode.Children) != 2 {
		t.Fatalf("root children = %d, want 2", len(vnode.Children))
	}
	if got := vnode.Children[0].Attrs[bridge.WidgetTypeAttr]; got != "Row" {
		t.Fatalf("first child type = %q, want Row", got)
	}
	if got := vnode.Children[0].Children[0]; got.Tag != "span" || got.Text != "Hello" {
		t.Fatalf("text vnode = tag %q text %q", got.Tag, got.Text)
	}

	back, err := bridge.RoundTrip(root)
	if err != nil {
		t.Fatalf("RoundTrip error = %v", err)
	}
	if back.Type != "Column" || len(back.Children) != 2 {
		t.Fatalf("back root = type %q children %d", back.Type, len(back.Children))
	}
	if back.Children[0].Parent != back || back.Children[1].Parent != back {
		t.Fatal("RoundTrip did not rebuild Parent pointers")
	}
	if back.Children[0].Children[0].Parent != back.Children[0] {
		t.Fatal("nested Parent pointer was not rebuilt")
	}
	if got := back.Children[0].Children[1].Props["text"]; got != "Go" {
		t.Fatalf("button text = %#v, want Go", got)
	}
	if got := back.Children[1].Props["fontSize"]; got != float64(14) {
		t.Fatalf("input fontSize = %#v, want float64(14)", got)
	}
}

func TestNilAndEmptyInputs(t *testing.T) {
	if got := bridge.ToCanonical(nil); got != nil {
		t.Fatalf("ToCanonical(nil) = %#v, want nil", got)
	}
	if got := bridge.FromCanonical(nil); got != nil {
		t.Fatalf("FromCanonical(nil) = %#v, want nil", got)
	}

	empty := &engine.WidgetNode{}
	vnode := bridge.ToCanonical(empty)
	if vnode == nil || vnode.Tag != "div" {
		t.Fatalf("empty node canonical = %#v", vnode)
	}
	if recorded, ok := vnode.Attrs[bridge.WidgetTypeAttr]; !ok || recorded != "" {
		t.Fatalf("empty widget type attr = %q (present %v)", recorded, ok)
	}
	back := bridge.FromCanonical(vnode)
	if back == nil || back.Type != "" || len(back.Children) != 0 {
		t.Fatalf("empty round trip = %#v", back)
	}

	data, err := bridge.ToCanonicalJSON(nil)
	if err != nil {
		t.Fatalf("ToCanonicalJSON(nil) error = %v", err)
	}
	if string(data) != "null" {
		t.Fatalf("ToCanonicalJSON(nil) = %q, want null", data)
	}
	fromJSON, err := bridge.FromCanonicalJSON(data)
	if err != nil {
		t.Fatalf("FromCanonicalJSON(null) error = %v", err)
	}
	if fromJSON != nil {
		t.Fatalf("FromCanonicalJSON(null) = %#v, want nil", fromJSON)
	}
}

func TestRoundTripAllowsPropNormalization(t *testing.T) {
	node := engine.NewWidgetNode("norm", "Row")
	node.SetProp("key", "") // empty key is absorbed by VNode.Key
	node.SetProp("width", int64(120))
	node.SetProp("opacity", float32(0.75))
	node.SetProp("disabled", false)

	back, err := bridge.RoundTrip(node)
	if err != nil {
		t.Fatalf("RoundTrip error = %v", err)
	}
	if back.Type != "Row" {
		t.Fatalf("back type = %q", back.Type)
	}
	if got := back.Props["width"]; got != float64(120) {
		t.Fatalf("width = %#v, want normalized float64(120)", got)
	}
	if got := back.Props["opacity"]; got != float64(0.75) {
		t.Fatalf("opacity = %#v, want normalized float64(0.75)", got)
	}
}

func TestJSONRoundTripIsStable(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	root.SetProp("padding", 12.0)
	root.SetProp("gap", 8)
	for _, spec := range []struct {
		id, typ, text string
	}{
		{"a", "Text", "first"},
		{"b", "Button", "second"},
		{"c", "Text", "third"},
	} {
		node := engine.NewWidgetNode(spec.id, spec.typ)
		node.SetProp("text", spec.text)
		node.SetProp("key", spec.id)
		node.SetEvent("onClick", func(args ...interface{}) {})
		root.AddChild(node)
	}

	first, err := bridge.ToCanonicalJSON(root)
	if err != nil {
		t.Fatalf("ToCanonicalJSON error = %v", err)
	}
	second, err := bridge.ToCanonicalJSON(root)
	if err != nil {
		t.Fatalf("second ToCanonicalJSON error = %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("ToCanonicalJSON is not deterministic:\n%s\n%s", first, second)
	}
	if !json.Valid(first) {
		t.Fatalf("ToCanonicalJSON produced invalid JSON: %s", first)
	}

	decoded, err := bridge.FromCanonicalJSON(first)
	if err != nil {
		t.Fatalf("FromCanonicalJSON error = %v", err)
	}
	if decoded == nil || decoded.Type != "Column" || len(decoded.Children) != 3 {
		t.Fatalf("decoded tree = %#v", decoded)
	}
	if decoded.Children[1].Props["text"] != "second" {
		t.Fatalf("decoded button text = %#v", decoded.Children[1].Props["text"])
	}
	if decoded.Children[2].Props[bridge.KeyProp] != "c" {
		t.Fatalf("decoded key = %#v", decoded.Children[2].Props[bridge.KeyProp])
	}

	reencoded, err := bridge.ToCanonicalJSON(decoded)
	if err != nil {
		t.Fatalf("re-encode error = %v", err)
	}
	if !bytes.Equal(first, reencoded) {
		t.Fatalf("JSON did not survive round trip:\nwant %s\ngot  %s", first, reencoded)
	}
}

func TestDepthLimitTruncatesAndErrors(t *testing.T) {
	root := deepTree(12)
	limits := bridge.Limits{MaxDepth: 4}

	vnode, err := bridge.ToCanonicalWithLimits(root, limits)
	if !errors.Is(err, bridge.ErrDepthExceeded) {
		t.Fatalf("ToCanonicalWithLimits error = %v, want ErrDepthExceeded", err)
	}
	if vnode == nil {
		t.Fatal("depth-limited conversion should return a partial tree")
	}
	if got := canonicalDepth(vnode); got != 4 {
		t.Fatalf("partial canonical depth = %d, want 4", got)
	}

	canonical := canonicalChain(12)
	if _, err := bridge.FromCanonicalWithLimits(canonical, limits); !errors.Is(err, bridge.ErrDepthExceeded) {
		t.Fatalf("FromCanonicalWithLimits error = %v, want ErrDepthExceeded", err)
	}
	if err := bridge.ValidateWithLimits(root, limits); !errors.Is(err, bridge.ErrDepthExceeded) {
		t.Fatalf("ValidateWithLimits error = %v, want ErrDepthExceeded", err)
	}
	if _, err := bridge.ToCanonicalJSONWithLimits(root, limits); !errors.Is(err, bridge.ErrDepthExceeded) {
		t.Fatalf("ToCanonicalJSONWithLimits error = %v, want ErrDepthExceeded", err)
	}
}

func TestNodeLimitTruncatesAndErrors(t *testing.T) {
	root := deepTree(10)
	limits := bridge.Limits{MaxNodes: 3}
	vnode, err := bridge.ToCanonicalWithLimits(root, limits)
	if !errors.Is(err, bridge.ErrNodeLimitExceeded) {
		t.Fatalf("error = %v, want ErrNodeLimitExceeded", err)
	}
	if vnode == nil {
		t.Fatal("node-limited conversion should return a partial tree")
	}
	if got := canonicalDepth(vnode); got != 3 {
		t.Fatalf("partial canonical depth = %d, want 3", got)
	}

	canonical := canonicalChain(10)
	if _, err := bridge.FromCanonicalWithLimits(canonical, limits); !errors.Is(err, bridge.ErrNodeLimitExceeded) {
		t.Fatalf("FromCanonicalWithLimits error = %v, want ErrNodeLimitExceeded", err)
	}
}

func TestCycleDetectionAndSafeTruncation(t *testing.T) {
	root := engine.NewWidgetNode("root", "Column")
	child := engine.NewWidgetNode("child", "Text")
	child.SetProp("text", "hello")
	root.AddChild(child)
	child.Children = append(child.Children, root) // cycle back to the ancestor

	if _, err := bridge.ToCanonicalWithLimits(root, bridge.DefaultLimits()); !errors.Is(err, bridge.ErrCycle) {
		t.Fatalf("ToCanonicalWithLimits cycle error = %v, want ErrCycle", err)
	}
	if err := bridge.Validate(root); !errors.Is(err, bridge.ErrCycle) {
		t.Fatalf("Validate cycle error = %v, want ErrCycle", err)
	}
	safe := bridge.ToCanonical(root) // must terminate, not recurse through Parent
	if safe == nil || canonicalDepth(safe) != 2 {
		t.Fatalf("safe truncated tree depth = %d, want 2", canonicalDepth(safe))
	}

	canonical := canonicalui.NewElementVNode("div", "root", "")
	canonical.AddChild(canonicalui.NewTextVNode("hello"))
	canonical.Children = append(canonical.Children, canonical)
	if _, err := bridge.FromCanonicalWithLimits(canonical, bridge.DefaultLimits()); !errors.Is(err, bridge.ErrCycle) {
		t.Fatalf("FromCanonicalWithLimits cycle error = %v, want ErrCycle", err)
	}
	if safe := bridge.FromCanonical(canonical); safe == nil {
		t.Fatal("FromCanonical returned nil for a cyclic canonical tree")
	}
}

func TestParentIsNeverTraversed(t *testing.T) {
	parent := engine.NewWidgetNode("parent", "Column")
	child := engine.NewWidgetNode("child", "Text")
	child.SetProp("text", "only me")
	parent.AddChild(child)
	if child.Parent != parent {
		t.Fatal("test setup did not link Parent")
	}

	// Converting the child must not walk up to its parent.
	vnode := bridge.ToCanonical(child)
	if len(vnode.Children) != 0 {
		t.Fatalf("child conversion followed Parent: %d children", len(vnode.Children))
	}
	if vnode.ID != "child" {
		t.Fatalf("converted child ID = %q", vnode.ID)
	}

	root := engine.NewWidgetNode("root", "Column")
	root.AddChild(engine.NewWidgetNode("kid", "Text"))
	vnode = bridge.ToCanonical(root)
	if len(vnode.Children) != 1 {
		t.Fatalf("root conversion children = %d, want 1", len(vnode.Children))
	}
}

func TestMalformedAndOversizedJSON(t *testing.T) {
	if _, err := bridge.FromCanonicalJSON([]byte("{")); !errors.Is(err, bridge.ErrMalformedJSON) {
		t.Fatalf("malformed JSON error = %v, want ErrMalformedJSON", err)
	}
	badTypes := []byte(`{"type":"ELEMENT","tag":"div","attrs":{"x":1}}`)
	if _, err := bridge.FromCanonicalJSON(badTypes); !errors.Is(err, bridge.ErrMalformedJSON) {
		t.Fatalf("bad attr type error = %v, want ErrMalformedJSON", err)
	}
	if _, err := bridge.FromCanonicalJSON([]byte("")); !errors.Is(err, bridge.ErrMalformedJSON) {
		t.Fatalf("empty JSON error = %v, want ErrMalformedJSON", err)
	}

	valid := []byte(`{"type":"ELEMENT","tag":"div"}`)
	if _, err := bridge.FromCanonicalJSONWithLimits(valid, bridge.Limits{MaxJSONBytes: 8}); !errors.Is(err, bridge.ErrJSONTooLarge) {
		t.Fatalf("oversized input error = %v, want ErrJSONTooLarge", err)
	}

	huge := engine.NewWidgetNode("big", "Text")
	huge.SetProp("text", string(bytes.Repeat([]byte("x"), 512)))
	if _, err := bridge.ToCanonicalJSONWithLimits(huge, bridge.Limits{MaxJSONBytes: 64}); !errors.Is(err, bridge.ErrJSONTooLarge) {
		t.Fatalf("oversized output error = %v, want ErrJSONTooLarge", err)
	}
}

func TestFromCanonicalInfersTagsAndRestoresVNodes(t *testing.T) {
	cases := []struct {
		tag      string
		wantType string
	}{
		{"button", "Button"},
		{"input", "TextInput"},
		{"img", "Image"},
		{"hr", "Divider"},
		{"div", "Div"},
		{"main", "Page"},
	}
	for _, tc := range cases {
		vnode := canonicalui.NewElementVNode(tc.tag, "id-"+tc.tag, "")
		node := bridge.FromCanonical(vnode)
		if node.Type != tc.wantType {
			t.Errorf("tag %q inferred type = %q, want %q", tc.tag, node.Type, tc.wantType)
		}
		if node.ID != "id-"+tc.tag {
			t.Errorf("tag %q ID = %q", tc.tag, node.ID)
		}
	}

	span := canonicalui.NewElementVNode("span", "greeting", "")
	span.Text = "Hi"
	span.SetAttr("class", "hero")
	textNode := bridge.FromCanonical(span)
	if textNode.Type != "Text" || textNode.Props["text"] != "Hi" {
		t.Fatalf("span inference = type %q text %#v", textNode.Type, textNode.Props["text"])
	}
	if textNode.Props["class"] != "hero" {
		t.Fatalf("span class prop = %#v", textNode.Props["class"])
	}

	textVNode := canonicalui.NewTextVNode("raw text")
	raw := bridge.FromCanonical(textVNode)
	if raw.Type != "Text" || raw.Props["text"] != "raw text" {
		t.Fatalf("VNodeText conversion = type %q text %#v", raw.Type, raw.Props["text"])
	}

	element := canonicalui.NewElementVNode("div", "box", "key-1")
	element.SetEvent("onChange", "handleChange")
	withKey := bridge.FromCanonical(element)
	if withKey.Props[bridge.KeyProp] != "key-1" {
		t.Fatalf("key = %#v, want key-1", withKey.Props[bridge.KeyProp])
	}
	if _, ok := withKey.Events["onChange"]; !ok {
		t.Fatal("event name onChange was lost")
	}
}

func TestPropStringificationAndRestoration(t *testing.T) {
	node := engine.NewWidgetNode("props", "TextInput")
	node.SetProp("text", "123")          // string that looks numeric
	node.SetProp("width", 100)           // int
	node.SetProp("opacity", 0.5)         // float64
	node.SetProp("scale", float32(1.25)) // float32
	node.SetProp("disabled", true)       // bool
	node.SetProp("placeholder", "Name")  // plain string
	node.SetProp("custom", 42)           // unknown prop -> stays string
	node.SetProp("nothing", nil)         // nil -> empty
	node.SetProp("handler", func() {})   // function -> type name, not address

	vnode := bridge.ToCanonical(node)
	wantAttrs := map[string]string{
		"text":        "123",
		"width":       "100",
		"opacity":     "0.5",
		"scale":       "1.25",
		"disabled":    "true",
		"placeholder": "Name",
		"custom":      "42",
		"nothing":     "",
		"handler":     "<func()>",
	}
	for name, want := range wantAttrs {
		if got := vnode.Attrs[name]; got != want {
			t.Errorf("attrs[%q] = %q, want %q", name, got, want)
		}
	}

	back := bridge.FromCanonical(vnode)
	if got := back.Props["text"]; got != "123" {
		t.Errorf("text = %#v, want string 123", got)
	}
	if got := back.Props["width"]; got != float64(100) {
		t.Errorf("width = %#v, want float64(100)", got)
	}
	if got := back.Props["opacity"]; got != float64(0.5) {
		t.Errorf("opacity = %#v, want float64(0.5)", got)
	}
	if got := back.Props["scale"]; got != float64(1.25) {
		t.Errorf("scale = %#v, want float64(1.25)", got)
	}
	if got := back.Props["disabled"]; got != true {
		t.Errorf("disabled = %#v, want true", got)
	}
	if got := back.Props["custom"]; got != "42" {
		t.Errorf("custom = %#v, want string 42", got)
	}
	if got := back.Props["nothing"]; got != "" {
		t.Errorf("nothing = %#v, want empty string", got)
	}
}

func TestValidateHelpers(t *testing.T) {
	if err := bridge.Validate(nil); err != nil {
		t.Fatalf("Validate(nil) = %v", err)
	}
	if err := bridge.ValidateCanonical(nil); err != nil {
		t.Fatalf("ValidateCanonical(nil) = %v", err)
	}

	valid := deepTree(5)
	if err := bridge.Validate(valid); err != nil {
		t.Fatalf("Validate(valid) = %v", err)
	}
	if err := bridge.ValidateCanonical(canonicalChain(5)); err != nil {
		t.Fatalf("ValidateCanonical(valid) = %v", err)
	}

	canonical := canonicalui.NewElementVNode("div", "", "")
	canonical.Children = append(canonical.Children, canonical)
	if err := bridge.ValidateCanonical(canonical); !errors.Is(err, bridge.ErrCycle) {
		t.Fatalf("ValidateCanonical(cycle) = %v, want ErrCycle", err)
	}
}

func TestToCanonicalJSONDepthLimitOnDecode(t *testing.T) {
	payload, err := json.Marshal(canonicalChain(10))
	if err != nil {
		t.Fatalf("marshal canonical chain: %v", err)
	}
	if _, err := bridge.FromCanonicalJSONWithLimits(payload, bridge.Limits{MaxDepth: 3}); !errors.Is(err, bridge.ErrDepthExceeded) {
		t.Fatalf("decode error = %v, want ErrDepthExceeded", err)
	}
}

func deepTree(depth int) *engine.WidgetNode {
	root := engine.NewWidgetNode("node-0", "Column")
	current := root
	for index := 1; index < depth; index++ {
		child := engine.NewWidgetNode("node-"+string(rune('a'+index%26)), "Text")
		child.SetProp("text", "level")
		current.AddChild(child)
		current = child
	}
	return root
}

func canonicalChain(depth int) *canonicalui.VNode {
	root := canonicalui.NewElementVNode("div", "node-0", "")
	current := root
	for index := 1; index < depth; index++ {
		child := canonicalui.NewElementVNode("span", "node-"+string(rune('a'+index%26)), "")
		current.AddChild(child)
		current = child
	}
	return root
}

func canonicalDepth(vnode *canonicalui.VNode) int {
	if vnode == nil {
		return 0
	}
	deepest := 0
	for _, child := range vnode.Children {
		if depth := canonicalDepth(child); depth > deepest {
			deepest = depth
		}
	}
	return deepest + 1
}
