package a11y

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func makeNode(id, widgetType string, props map[string]interface{}, children ...*engine.WidgetNode) *engine.WidgetNode {
	node := engine.NewWidgetNode(id, widgetType)
	for key, value := range props {
		node.SetProp(key, value)
	}
	for _, child := range children {
		node.AddChild(child)
	}
	return node
}

func TestRoleInference(t *testing.T) {
	tests := []struct {
		widgetType string
		want       Role
	}{
		{"Text", RoleText},
		{"Label", RoleText},
		{"Heading", RoleHeading},
		{"Title", RoleHeading},
		{"Button", RoleButton},
		{"IconButton", RoleButton},
		{"TextInput", RoleTextInput},
		{"TextField", RoleTextInput},
		{"Image", RoleImage},
		{"Avatar", RoleImage},
		{"Divider", RoleSeparator},
		{"Separator", RoleSeparator},
		{"Column", RoleGroup},
		{"Row", RoleGroup},
		{"Card", RoleGroup},
		{"Switch", RoleSwitch},
		{"Toggle", RoleSwitch},
		{"Checkbox", RoleCheckbox},
		{"Link", RoleLink},
		{"Slider", RoleSlider},
		{"ProgressBar", RoleProgressBar},
		{"List", RoleList},
		{"ListItem", RoleListItem},
		{"Tab", RoleTab},
		{"Dialog", RoleDialog},
		{"Spacer", RoleNone},
		{"UnknownWidget", RoleGeneric},
	}
	for _, tt := range tests {
		t.Run(tt.widgetType, func(t *testing.T) {
			got := Extract(makeNode("id", tt.widgetType, nil)).Role
			if got != tt.want {
				t.Fatalf("role for %s = %q, want %q", tt.widgetType, got, tt.want)
			}
		})
	}
}

func TestHeadingInferenceAndLevel(t *testing.T) {
	plain := makeNode("text", "Text", map[string]interface{}{"text": "Hello"})
	if got := Extract(plain).Role; got != RoleText {
		t.Fatalf("plain Text role = %q, want text", got)
	}

	heading := makeNode("heading", "Text", map[string]interface{}{"text": "Title", "heading": true})
	extracted := Extract(heading)
	if extracted.Role != RoleHeading {
		t.Fatalf("heading role = %q, want heading", extracted.Role)
	}
	if extracted.Level != 2 {
		t.Fatalf("default heading level = %d, want 2", extracted.Level)
	}

	leveled := makeNode("h3", "Text", map[string]interface{}{"text": "Sub", "level": 3})
	if got := Extract(leveled).Level; got != 3 {
		t.Fatalf("explicit heading level = %d, want 3", got)
	}

	variant := makeNode("v", "Text", map[string]interface{}{"text": "Variant", "variant": "heading", "aria-level": 4})
	if got := Extract(variant); got.Role != RoleHeading || got.Level != 4 {
		t.Fatalf("variant heading = (%q, %d), want (heading, 4)", got.Role, got.Level)
	}

	capped := makeNode("h9", "Text", map[string]interface{}{"text": "Deep", "level": 9})
	if got := Extract(capped).Level; got != 6 {
		t.Fatalf("capped heading level = %d, want 6", got)
	}
}

func TestRoleAndStateOverrides(t *testing.T) {
	node := makeNode("custom", "Text", map[string]interface{}{
		"text":          "fallback text",
		"a11yRole":      "button",
		"a11yLabel":     "Launch",
		"description":   "Starts the rocket",
		"hint":          "Press enter",
		"disabled":      "true",
		"selected":      true,
		"checked":       1,
		"value":         42,
		"a11yLevel":     3,
		"a11yFocusable": false,
	})
	got := Extract(node)

	if got.Role != RoleButton {
		t.Fatalf("role = %q, want button", got.Role)
	}
	if got.Label != "Launch" {
		t.Fatalf("label = %q, want Launch", got.Label)
	}
	if got.Description != "Starts the rocket" || got.Hint != "Press enter" {
		t.Fatalf("description/hint = %q/%q", got.Description, got.Hint)
	}
	if !got.Disabled || !got.Selected || !got.Checked {
		t.Fatalf("state = disabled:%v selected:%v checked:%v", got.Disabled, got.Selected, got.Checked)
	}
	if got.Value != "42" {
		t.Fatalf("value = %q, want 42", got.Value)
	}
	if got.Level != 3 {
		t.Fatalf("level = %d, want 3", got.Level)
	}
	if got.Focusable {
		t.Fatal("explicit a11yFocusable=false was ignored")
	}

	presentation := makeNode("p", "Column", map[string]interface{}{"aria-role": "presentation"})
	if got := Extract(presentation).Role; got != RoleNone {
		t.Fatalf("presentation role = %q, want none", got)
	}

	aliasedImage := makeNode("alias-img", "Text", map[string]interface{}{"a11yRole": "img"})
	if got := Extract(aliasedImage).Role; got != RoleImage {
		t.Fatalf("img role alias = %q, want image", got)
	}

	image := makeNode("img", "Image", map[string]interface{}{
		"src":                "logo.png",
		"alt":                "Fallback alt",
		"accessibilityLabel": "Company logo",
	})
	if got := Extract(image).Label; got != "Company logo" {
		t.Fatalf("image label = %q, want Company logo", got)
	}

	button := makeNode("btn", "Button", map[string]interface{}{
		"text":      "Fallback",
		"ariaLabel": "Aria name",
	})
	if got := Extract(button).Label; got != "Aria name" {
		t.Fatalf("button label = %q, want Aria name", got)
	}
}

func TestAccessibleNameInference(t *testing.T) {
	tests := []struct {
		name string
		node *engine.WidgetNode
		want string
	}{
		{
			name: "text widget",
			node: makeNode("t", "Text", map[string]interface{}{"text": "Hello"}),
			want: "Hello",
		},
		{
			name: "button text prop",
			node: makeNode("b1", "Button", map[string]interface{}{"text": "Save"}),
			want: "Save",
		},
		{
			name: "button child text",
			node: makeNode("b2", "Button", nil, makeNode("inner", "Text", map[string]interface{}{"text": "Continue"})),
			want: "Continue",
		},
		{
			name: "image alt",
			node: makeNode("i", "Image", map[string]interface{}{"alt": "Chart"}),
			want: "Chart",
		},
		{
			name: "input placeholder is not a name",
			node: makeNode("in", "TextInput", map[string]interface{}{"placeholder": "Email"}),
			want: "",
		},
		{
			name: "input aria label",
			node: makeNode("in2", "TextInput", map[string]interface{}{"aria-label": "Email address"}),
			want: "Email address",
		},
		{
			name: "explicit label wins",
			node: makeNode("t2", "Text", map[string]interface{}{"text": "Fallback", "a11yLabel": "Override"}),
			want: "Override",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Extract(tt.node).Label; got != tt.want {
				t.Fatalf("label = %q, want %q", got, tt.want)
			}
		})
	}

	input := Extract(makeNode("input", "TextInput", map[string]interface{}{"placeholder": "Email"}))
	if input.Hint != "Email" {
		t.Fatalf("placeholder hint = %q, want Email", input.Hint)
	}
}

func TestExtractTreeStructure(t *testing.T) {
	text := makeNode("text", "Text", map[string]interface{}{"text": "Hello"})
	button := makeNode("button", "Button", map[string]interface{}{"text": "Go"})
	root := makeNode("root", "Column", nil, text, button)
	root.Children = append(root.Children, nil) // nil children must be ignored

	tree := Extract(root)
	if tree == nil {
		t.Fatal("Extract returned nil")
	}
	if tree.ID != "root" || tree.Role != RoleGroup {
		t.Fatalf("root = (%q, %q)", tree.ID, tree.Role)
	}
	if len(tree.Children) != 2 {
		t.Fatalf("root children = %d, want 2", len(tree.Children))
	}
	if tree.Children[0].ID != "text" || tree.Children[0].Role != RoleText {
		t.Fatalf("first child = %+v", tree.Children[0])
	}
	if tree.Children[1].ID != "button" || tree.Children[1].Role != RoleButton {
		t.Fatalf("second child = %+v", tree.Children[1])
	}
	if !tree.Children[1].Focusable {
		t.Fatal("button should be focusable by default")
	}
	if len(root.Children) != 3 {
		t.Fatal("Extract modified the source tree")
	}

	if got := Extract(nil); got != nil {
		t.Fatalf("Extract(nil) = %+v, want nil", got)
	}
}

func TestValidateReportsIssues(t *testing.T) {
	root := makeNode("root", "Column", nil,
		makeNode("bad-button", "Button", nil),
		makeNode("good-button", "Button", map[string]interface{}{"text": "Save"}),
		makeNode("bad-image", "Image", map[string]interface{}{"src": "x.png"}),
		makeNode("good-image", "Image", map[string]interface{}{"src": "x.png", "alt": "Logo"}),
		makeNode("bad-input", "TextInput", map[string]interface{}{"placeholder": "Email"}),
		makeNode("good-input", "TextInput", map[string]interface{}{"ariaLabel": "Email"}),
		makeNode("bad-link", "Link", nil),
		makeNode("bad-heading", "Heading", nil),
		makeNode("bad-checkbox", "Checkbox", nil),
		makeNode("bad-switch", "Switch", nil),
		makeNode("bad-slider", "Slider", nil),
		makeNode("bad-tab", "Tab", nil),
	)

	tree := Extract(root)
	issues := Validate(tree)
	wantCodes := []string{
		CodeButtonMissingName,
		CodeImageMissingAlt,
		CodeInputMissingLabel,
		CodeLinkMissingName,
		CodeHeadingMissingText,
		CodeCheckboxMissingName,
		CodeSwitchMissingName,
		CodeSliderMissingName,
		CodeTabMissingName,
	}
	if len(issues) != len(wantCodes) {
		t.Fatalf("got %d issues (%v), want %d", len(issues), issues, len(wantCodes))
	}
	for index, want := range wantCodes {
		if issues[index].Code != want {
			t.Fatalf("issue %d code = %q, want %q", index, issues[index].Code, want)
		}
		if issues[index].NodeID == "" || issues[index].Message == "" {
			t.Fatalf("issue %d is incomplete: %+v", index, issues[index])
		}
	}
	if issues[0].String() == "" || !strings.Contains(issues[0].String(), CodeButtonMissingName) {
		t.Fatalf("Issue.String = %q", issues[0].String())
	}
	if got := Validate(nil); got != nil {
		t.Fatalf("Validate(nil) = %v, want nil", got)
	}
}

func TestValidateAcceptsCompleteTree(t *testing.T) {
	root := makeNode("root", "Column", nil,
		makeNode("heading", "Heading", map[string]interface{}{"text": "Welcome"}),
		makeNode("text", "Text", map[string]interface{}{"text": "Body"}),
		makeNode("button", "Button", map[string]interface{}{"text": "Continue"}),
		makeNode("input", "TextInput", map[string]interface{}{"ariaLabel": "Name"}),
		makeNode("image", "Image", map[string]interface{}{"alt": "Logo"}),
		makeNode("divider", "Divider", nil),
	)
	if issues := Validate(Extract(root)); len(issues) != 0 {
		t.Fatalf("unexpected issues: %v", issues)
	}
}

func TestRenderTextEscapingAndStructure(t *testing.T) {
	label := "say \"hi\"\nnext\tend\\done"
	root := makeNode("root", "Column", nil,
		makeNode("text", "Text", map[string]interface{}{
			"text":        label,
			"description": "desc with \"quotes\"",
		}),
		makeNode("button", "Button", map[string]interface{}{
			"text":      "Go",
			"a11yLabel": "Go now",
			"disabled":  true,
			"checked":   true,
			"value":     "v\"1",
			"level":     2,
		}),
	)
	tree := Extract(root)
	output := RenderText(tree)

	if !strings.Contains(output, `"say \"hi\"\nnext\tend\\done"`) {
		t.Fatalf("escaped label missing from output:\n%s", output)
	}
	if strings.Contains(output, "\nnext") {
		t.Fatalf("raw newline leaked into output:\n%s", output)
	}
	if !strings.Contains(output, `[disabled, checked, value="v\"1", level=2, focusable]`) {
		t.Fatalf("state attributes missing from output:\n%s", output)
	}
	if !strings.Contains(output, `description="desc with \"quotes\""`) {
		t.Fatalf("description escaping missing from output:\n%s", output)
	}

	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3:\n%s", len(lines), output)
	}
	if !strings.HasPrefix(lines[0], "group") {
		t.Fatalf("root line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "  text ") {
		t.Fatalf("child indentation/role = %q", lines[1])
	}
	if !strings.HasPrefix(lines[2], "  button ") {
		t.Fatalf("button line = %q", lines[2])
	}

	if again := RenderText(tree); again != output {
		t.Fatal("RenderText is not deterministic")
	}
	if got := RenderText(nil); got != "<empty accessibility tree>\n" {
		t.Fatalf("RenderText(nil) = %q", got)
	}
}

func TestCheckedFromSwitchValue(t *testing.T) {
	on := Extract(makeNode("switch-on", "Switch", map[string]interface{}{"value": true, "label": "Notifications"}))
	if !on.Checked || on.Label != "Notifications" {
		t.Fatalf("switch-on = checked:%v label:%q", on.Checked, on.Label)
	}
	off := Extract(makeNode("switch-off", "Switch", map[string]interface{}{"value": false, "label": "Notifications"}))
	if off.Checked {
		t.Fatal("switch-off should not be checked")
	}
	if off.Value != "" {
		t.Fatalf("boolean value leaked into Value: %q", off.Value)
	}
	mixed := Extract(makeNode("switch-mixed", "Switch", map[string]interface{}{"value": "mixed", "label": "Partial"}))
	if !mixed.Checked {
		t.Fatal("mixed checked state should be represented as checked in this groundwork")
	}
}

func TestFocusability(t *testing.T) {
	if !Extract(makeNode("b", "Button", nil)).Focusable {
		t.Fatal("button should be focusable")
	}
	if Extract(makeNode("t", "Text", nil)).Focusable {
		t.Fatal("text should not be focusable")
	}
	if !Extract(makeNode("tab", "Text", map[string]interface{}{"tabIndex": 0})).Focusable {
		t.Fatal("tabIndex=0 should be focusable")
	}
	if Extract(makeNode("notab", "Button", map[string]interface{}{"tabIndex": -1})).Focusable {
		t.Fatal("tabIndex=-1 should not be focusable")
	}
	if Extract(makeNode("hidden", "Button", map[string]interface{}{"a11yFocusable": false})).Focusable {
		t.Fatal("explicit a11yFocusable=false was ignored")
	}
}

func TestExtractIsReflectivelyStable(t *testing.T) {
	first := Extract(makeNode("r", "Column", nil, makeNode("t", "Text", map[string]interface{}{"text": "x"})))
	second := Extract(makeNode("r", "Column", nil, makeNode("t", "Text", map[string]interface{}{"text": "x"})))
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Extract is not stable:\n%#v\n%#v", first, second)
	}
}
