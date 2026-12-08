// Package a11y maps Alap widget trees to backend-independent accessibility
// semantics. It extracts roles, names, states, and structure; validates common
// defects; renders a deterministic textual tree; and provides sequential focus
// traversal, action dispatch, a bounded live-region announcement queue, and a
// keyboard event loop (Bridge) that composes them with a caller-supplied
// announcement Sink.
//
// The package is deliberately platform agnostic. Bridge is the glue a platform
// adapter drives: the adapter translates native key and focus events into
// KeyEvent values, calls HandleKey or HandleAction, and implements Sink to
// deliver announcements to the platform's accessibility API. A real
// screen-reader bridge still requires such a native adapter; this package does
// not itself call a platform accessibility API.
package a11y

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// Role is a backend-independent accessibility role. The values intentionally
// resemble ARIA role names so platform bridges can map them directly.
type Role string

const (
	RoleNone        Role = "none"
	RoleGeneric     Role = "generic"
	RoleText        Role = "text"
	RoleHeading     Role = "heading"
	RoleButton      Role = "button"
	RoleTextInput   Role = "textbox"
	RoleImage       Role = "image"
	RoleSeparator   Role = "separator"
	RoleGroup       Role = "group"
	RoleCheckbox    Role = "checkbox"
	RoleSwitch      Role = "switch"
	RoleLink        Role = "link"
	RoleSlider      Role = "slider"
	RoleProgressBar Role = "progressbar"
	RoleList        Role = "list"
	RoleListItem    Role = "listitem"
	RoleTab         Role = "tab"
	RoleDialog      Role = "dialog"
)

// Node is a semantic accessibility node derived from an engine.WidgetNode.
type Node struct {
	ID          string
	Role        Role
	Label       string
	Description string
	Hint        string
	Disabled    bool
	Selected    bool
	Checked     bool
	Value       string
	Level       int
	Focusable   bool

	// Hidden marks a node that is not rendered or announced. Hidden nodes are
	// never part of sequential focus traversal.
	Hidden bool
	// TabIndex is the explicit tab index. HasTabIndex distinguishes an
	// explicit 0 from an unset value.
	TabIndex    int
	HasTabIndex bool
	// FocusOrder is an explicit, absolute sequential-focus rank. Nodes with a
	// focus order are visited before nodes that only use tabIndex or document
	// order. HasFocusOrder distinguishes an explicit 0.
	FocusOrder    int
	HasFocusOrder bool
	// Live is the politeness of the live region, or LiveOff when the node is
	// not a live region.
	Live LivePoliteness
	// NextFocus and PreviousFocus are optional explicit focus links to other
	// node IDs. They are used by validation; FocusManager derives its order
	// from the tree and tab/focus order metadata.
	NextFocus     string
	PreviousFocus string

	Children []*Node
}

// Extract converts a widget tree into a semantic accessibility tree.
//
// Nil children are ignored. The original engine tree is never modified.
func Extract(root *engine.WidgetNode) *Node {
	if root == nil {
		return nil
	}
	role := inferRole(root)
	node := &Node{
		ID:          root.ID,
		Role:        role,
		Label:       accessibleName(root),
		Description: firstNonEmptyProp(root, descriptionPropKeys...),
		Hint:        inferHint(root),
		Disabled:    inferBoolDefault(root, false, disabledPropKeys...),
		Selected:    inferBoolDefault(root, false, selectedPropKeys...),
		Checked:     inferChecked(root),
		Value:       inferValue(root),
		Level:       inferLevel(root, role),
		Focusable:   inferFocusable(root, role),
	}
	node.Hidden = inferHidden(root)
	node.TabIndex, node.HasTabIndex = inferTabIndex(root)
	node.FocusOrder, node.HasFocusOrder = inferFocusOrder(root)
	node.Live = inferLive(root)
	node.NextFocus = firstNonEmptyProp(root, nextFocusPropKeys...)
	node.PreviousFocus = firstNonEmptyProp(root, prevFocusPropKeys...)
	for _, child := range root.Children {
		if child == nil {
			continue
		}
		node.Children = append(node.Children, Extract(child))
	}
	return node
}

var (
	rolePropKeys = []string{
		"a11yRole", "accessibilityRole", "ariaRole", "aria-role", "role",
	}
	labelPropKeys = []string{
		"a11yLabel", "accessibilityLabel", "ariaLabel", "aria-label", "label",
	}
	descriptionPropKeys = []string{
		"a11yDescription", "accessibilityDescription", "ariaDescription", "aria-description", "description",
	}
	hintPropKeys = []string{
		"a11yHint", "accessibilityHint", "hint", "helpText",
	}
	disabledPropKeys = []string{
		"a11yDisabled", "accessibilityDisabled", "ariaDisabled", "aria-disabled", "disabled",
	}
	selectedPropKeys = []string{
		"a11ySelected", "accessibilitySelected", "ariaSelected", "aria-selected", "selected",
	}
	checkedPropKeys = []string{
		"a11yChecked", "accessibilityChecked", "ariaChecked", "aria-checked", "checked",
	}
	valuePropKeys = []string{
		"a11yValue", "accessibilityValue", "ariaValue", "aria-valuetext", "valueText", "value",
	}
	levelPropKeys = []string{
		"a11yLevel", "accessibilityLevel", "ariaLevel", "aria-level", "headingLevel", "level",
	}
	focusablePropKeys = []string{
		"a11yFocusable", "accessibilityFocusable", "focusable",
	}
	tabIndexPropKeys = []string{"tabIndex", "tabindex"}
	hiddenPropKeys   = []string{
		"hidden", "a11yHidden", "accessibilityHidden", "ariaHidden", "aria-hidden", "invisible",
	}
	visiblePropKeys    = []string{"visible", "a11yVisible"}
	focusOrderPropKeys = []string{
		"focusOrder", "a11yFocusOrder", "accessibilityFocusOrder", "tabOrder",
	}
	nextFocusPropKeys = []string{"nextFocus", "nextFocusID", "focusNext"}
	prevFocusPropKeys = []string{
		"previousFocus", "prevFocus", "previousFocusID", "focusPrevious",
	}
	livePropKeys = []string{"aria-live", "ariaLive", "liveRegion", "a11yLive", "live"}
)

// inferRole applies explicit role overrides first, then widget-type inference.
func inferRole(w *engine.WidgetNode) Role {
	if w == nil {
		return RoleNone
	}
	if explicit, ok := explicitRole(w); ok {
		return explicit
	}
	switch w.Type {
	case "Text", "Label":
		if isHeading(w) {
			return RoleHeading
		}
		return RoleText
	case "Heading", "Title":
		return RoleHeading
	case "Button", "IconButton", "ImageButton":
		return RoleButton
	case "TextInput", "Input", "TextField", "TextArea", "SearchField":
		return RoleTextInput
	case "Image", "Avatar", "Icon":
		return RoleImage
	case "Divider", "Separator":
		return RoleSeparator
	case "Switch", "Toggle":
		return RoleSwitch
	case "Checkbox", "CheckBox":
		return RoleCheckbox
	case "Link", "Hyperlink":
		return RoleLink
	case "Slider", "Range":
		return RoleSlider
	case "ProgressBar", "Progress":
		return RoleProgressBar
	case "List":
		return RoleList
	case "ListItem":
		return RoleListItem
	case "Tab":
		return RoleTab
	case "Dialog", "Modal":
		return RoleDialog
	case "Spacer":
		return RoleNone
	case "Column", "Row", "Flex", "Stack", "Card", "Container", "ScrollView", "GridView", "Form", "Section", "Group":
		return RoleGroup
	default:
		return RoleGeneric
	}
}

func explicitRole(w *engine.WidgetNode) (Role, bool) {
	value, ok := firstNonEmptyPropOK(w, rolePropKeys...)
	if !ok {
		return "", false
	}
	role := strings.ToLower(strings.TrimSpace(value))
	if role == "" {
		return "", false
	}
	switch role {
	case "none", "presentation":
		return RoleNone, true
	case "img":
		return RoleImage, true
	case "textfield", "input":
		return RoleTextInput, true
	case "hr":
		return RoleSeparator, true
	}
	return Role(role), true
}

// accessibleName finds the best available accessible name. Placeholder text and
// input values are deliberately not treated as names.
func accessibleName(w *engine.WidgetNode) string {
	if w == nil {
		return ""
	}
	if label, ok := firstNonEmptyPropOK(w, labelPropKeys...); ok {
		return label
	}
	switch w.Type {
	case "Text", "Label", "Heading", "Title":
		return textContent(w)
	case "Button", "IconButton", "ImageButton", "Link", "Hyperlink", "Tab", "Switch", "Toggle", "Checkbox", "CheckBox":
		return textContent(w)
	case "Image", "Avatar", "Icon":
		if alt, ok := firstNonEmptyPropOK(w, "alt", "a11yAlt"); ok {
			return alt
		}
	}
	return ""
}

// textContent returns directly supplied text, then descendant text joined by
// single spaces. It is used only for inferring names of intrinsically textual
// or interactive widgets.
func textContent(w *engine.WidgetNode) string {
	if w == nil {
		return ""
	}
	if text, ok := firstNonEmptyPropOK(w, "text"); ok {
		return text
	}
	parts := make([]string, 0, len(w.Children))
	for _, child := range w.Children {
		if text := textContent(child); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

func isHeading(w *engine.WidgetNode) bool {
	if value, ok := inferBool(w, false, "heading", "isHeading", "a11yHeading"); ok && value {
		return true
	}
	for _, key := range []string{"variant", "semantic", "kind"} {
		if value, ok := firstNonEmptyPropOK(w, key); ok && strings.EqualFold(value, "heading") {
			return true
		}
	}
	_, ok := propInt(w, levelPropKeys...)
	return ok
}

func inferHint(w *engine.WidgetNode) string {
	if hint, ok := firstNonEmptyPropOK(w, hintPropKeys...); ok {
		return hint
	}
	if w != nil && (w.Type == "TextInput" || w.Type == "Input" || w.Type == "TextField" || w.Type == "TextArea") {
		if placeholder, ok := firstNonEmptyPropOK(w, "placeholder"); ok {
			return placeholder
		}
	}
	return ""
}

func inferChecked(w *engine.WidgetNode) bool {
	if value, ok := inferBool(w, false, checkedPropKeys...); ok {
		return value
	}
	if w == nil {
		return false
	}
	switch w.Type {
	case "Switch", "Toggle", "Checkbox", "CheckBox":
		if raw, ok := rawProp(w, "value"); ok {
			if value, ok := toBool(raw); ok {
				return value
			}
			if text, ok := raw.(string); ok && strings.EqualFold(strings.TrimSpace(text), "mixed") {
				return true
			}
		}
	}
	return false
}

func inferValue(w *engine.WidgetNode) string {
	if value, ok := propValueString(w, valuePropKeys...); ok {
		return value
	}
	return ""
}

func inferLevel(w *engine.WidgetNode, role Role) int {
	if level, ok := propInt(w, levelPropKeys...); ok {
		if level < 1 {
			return 1
		}
		if level > 6 {
			return 6
		}
		return level
	}
	if role == RoleHeading {
		return 2
	}
	return 0
}

func inferFocusable(w *engine.WidgetNode, role Role) bool {
	if value, ok := inferBool(w, false, focusablePropKeys...); ok {
		return value
	}
	if index, ok := propInt(w, tabIndexPropKeys...); ok {
		return index >= 0
	}
	switch role {
	case RoleButton, RoleTextInput, RoleCheckbox, RoleSwitch, RoleLink, RoleSlider, RoleTab:
		return true
	default:
		return false
	}
}

func inferHidden(w *engine.WidgetNode) bool {
	if value, ok := inferBool(w, false, hiddenPropKeys...); ok {
		return value
	}
	if value, ok := inferBool(w, true, visiblePropKeys...); ok {
		return !value
	}
	if display, ok := firstNonEmptyPropOK(w, "display"); ok && strings.EqualFold(display, "none") {
		return true
	}
	return false
}

func inferTabIndex(w *engine.WidgetNode) (int, bool) {
	return propInt(w, tabIndexPropKeys...)
}

func inferFocusOrder(w *engine.WidgetNode) (int, bool) {
	return propInt(w, focusOrderPropKeys...)
}

// inferLive normalises live-region politeness. Unknown values are treated as
// polite, which is the safe default: the text is still announced, just without
// interrupting.
func inferLive(w *engine.WidgetNode) LivePoliteness {
	value, ok := firstNonEmptyPropOK(w, livePropKeys...)
	if !ok {
		return LiveOff
	}
	switch strings.ToLower(value) {
	case "assertive", "urgent", "high":
		return LiveAssertive
	case "polite", "low", "true":
		return LivePolite
	case "off", "none", "false":
		return LiveOff
	default:
		return LivePolite
	}
}

// --- property helpers -------------------------------------------------------

func rawProp(w *engine.WidgetNode, keys ...string) (interface{}, bool) {
	if w == nil {
		return nil, false
	}
	for _, key := range keys {
		if value, ok := w.Props[key]; ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

func firstNonEmptyProp(w *engine.WidgetNode, keys ...string) string {
	value, _ := firstNonEmptyPropOK(w, keys...)
	return value
}

func firstNonEmptyPropOK(w *engine.WidgetNode, keys ...string) (string, bool) {
	for _, key := range keys {
		value, ok := propString(w, key)
		if ok && value != "" {
			return value, true
		}
	}
	return "", false
}

func propString(w *engine.WidgetNode, key string) (string, bool) {
	raw, ok := rawProp(w, key)
	if !ok {
		return "", false
	}
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value), true
	case bool:
		return strconv.FormatBool(value), true
	case int:
		return strconv.Itoa(value), true
	case int8, int16, int32, int64:
		return fmt.Sprintf("%d", value), true
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", value), true
	case float32:
		return strconv.FormatFloat(float64(value), 'g', -1, 32), true
	case float64:
		return strconv.FormatFloat(value, 'g', -1, 64), true
	case fmt.Stringer:
		return strings.TrimSpace(value.String()), true
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", value)), true
	}
}

func propValueString(w *engine.WidgetNode, keys ...string) (string, bool) {
	for _, key := range keys {
		raw, ok := rawProp(w, key)
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case bool:
			// Booleans are state (checked/selected), not textual values.
			continue
		case string:
			return value, true
		case int:
			return strconv.Itoa(value), true
		case int8, int16, int32, int64:
			return fmt.Sprintf("%d", value), true
		case uint, uint8, uint16, uint32, uint64:
			return fmt.Sprintf("%d", value), true
		case float32:
			return strconv.FormatFloat(float64(value), 'g', -1, 32), true
		case float64:
			return strconv.FormatFloat(value, 'g', -1, 64), true
		case fmt.Stringer:
			return value.String(), true
		default:
			return fmt.Sprintf("%v", value), true
		}
	}
	return "", false
}

func inferBoolDefault(w *engine.WidgetNode, fallback bool, keys ...string) bool {
	value, _ := inferBool(w, fallback, keys...)
	return value
}

func inferBool(w *engine.WidgetNode, fallback bool, keys ...string) (bool, bool) {
	for _, key := range keys {
		raw, ok := rawProp(w, key)
		if !ok {
			continue
		}
		value, ok := toBool(raw)
		if ok {
			return value, true
		}
	}
	return fallback, false
}

func toBool(raw interface{}) (bool, bool) {
	switch value := raw.(type) {
	case bool:
		return value, true
	case int:
		return value != 0, true
	case int8:
		return value != 0, true
	case int16:
		return value != 0, true
	case int32:
		return value != 0, true
	case int64:
		return value != 0, true
	case uint:
		return value != 0, true
	case uint8:
		return value != 0, true
	case uint16:
		return value != 0, true
	case uint32:
		return value != 0, true
	case uint64:
		return value != 0, true
	case float32:
		return value != 0, true
	case float64:
		return value != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off", "":
			return false, true
		}
	}
	return false, false
}

func propInt(w *engine.WidgetNode, keys ...string) (int, bool) {
	for _, key := range keys {
		raw, ok := rawProp(w, key)
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case int:
			return value, true
		case int8:
			return int(value), true
		case int16:
			return int(value), true
		case int32:
			return int(value), true
		case int64:
			return int(value), true
		case uint:
			return int(value), true
		case uint8:
			return int(value), true
		case uint16:
			return int(value), true
		case uint32:
			return int(value), true
		case uint64:
			return int(value), true
		case float32:
			return int(value), true
		case float64:
			return int(value), true
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}
