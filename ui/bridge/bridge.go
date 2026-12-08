// Package bridge converts between Alap's engine.WidgetNode render tree and the
// canonical NilLang virtual DOM (pkg/alap/ui.VNode).
//
// This is a bounded render-tree bridge. It does not parse the legacy
// component/build syntax and it cannot restore live event callbacks: canonical
// VNode events carry handler names, so FromCanonical reinstates the event names
// with nil handlers that callers may rebind. Layout state (Bounds) is not part
// of the canonical VNode and is not preserved.
//
// The reserved attribute bridge.WidgetTypeAttr records the original Alap widget
// type on a canonical element. It is what lets visually-similar widgets such as
// Column, Row and Flex all map to <div> while still round-tripping exactly.
package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"

	canonicalui "github.com/joysriramsarkar/nilLang/pkg/alap/ui"
)

const (
	// WidgetTypeAttr is the reserved canonical attribute that stores the
	// original Alap widget type. The bridge owns this attribute; an input prop
	// with the same name is replaced by the widget type.
	WidgetTypeAttr = "data-alap-type"

	// KeyProp is the Alap prop used for a stable keyed-diff identity.
	KeyProp = "key"

	// DefaultMaxDepth is the maximum number of nodes on a root-to-leaf path.
	DefaultMaxDepth = 256

	// DefaultMaxNodes is the maximum number of non-nil nodes converted.
	DefaultMaxNodes = 100_000

	// DefaultMaxJSONBytes is the maximum accepted or produced JSON payload.
	DefaultMaxJSONBytes = 8 << 20 // 8 MiB
)

// Sentinel errors returned by the conversion helpers.
var (
	// ErrDepthExceeded means a tree is deeper than Limits.MaxDepth.
	ErrDepthExceeded = errors.New("bridge: maximum depth exceeded")
	// ErrNodeLimitExceeded means a tree has more nodes than Limits.MaxNodes.
	ErrNodeLimitExceeded = errors.New("bridge: maximum node count exceeded")
	// ErrCycle means a node appears on its own ancestor path.
	ErrCycle = errors.New("bridge: cycle detected")
	// ErrJSONTooLarge means a JSON payload exceeds Limits.MaxJSONBytes.
	ErrJSONTooLarge = errors.New("bridge: JSON payload too large")
	// ErrMalformedJSON means the input was not a decodable canonical VNode.
	ErrMalformedJSON = errors.New("bridge: malformed JSON")
	// ErrRoundTripMismatch means ToCanonical followed by FromCanonical changed
	// the observable tree.
	ErrRoundTripMismatch = errors.New("bridge: round trip changed the tree")
)

// Limits bounds tree conversion and JSON transport. Zero or negative fields
// fall back to the corresponding Default* constant.
type Limits struct {
	MaxDepth     int
	MaxNodes     int
	MaxJSONBytes int
}

// DefaultLimits returns the default conversion and transport bounds.
func DefaultLimits() Limits {
	return Limits{
		MaxDepth:     DefaultMaxDepth,
		MaxNodes:     DefaultMaxNodes,
		MaxJSONBytes: DefaultMaxJSONBytes,
	}
}

func (l Limits) normalized() Limits {
	if l.MaxDepth <= 0 {
		l.MaxDepth = DefaultMaxDepth
	}
	if l.MaxNodes <= 0 {
		l.MaxNodes = DefaultMaxNodes
	}
	if l.MaxJSONBytes <= 0 {
		l.MaxJSONBytes = DefaultMaxJSONBytes
	}
	return l
}

// ToCanonical converts an Alap render tree to a canonical VNode tree.
//
// It never walks Parent pointers. Nil input yields nil. Cycles and depth or
// node-count overflows are truncated safely; use ToCanonicalWithLimits when
// the error matters.
func ToCanonical(node *engine.WidgetNode) *canonicalui.VNode {
	vnode, _ := ToCanonicalWithLimits(node, DefaultLimits())
	return vnode
}

// ToCanonicalWithLimits is ToCanonical with explicit bounds. On a limit or
// cycle violation it returns the safely truncated partial tree together with
// the first error.
func ToCanonicalWithLimits(node *engine.WidgetNode, limits Limits) (*canonicalui.VNode, error) {
	limits = limits.normalized()
	state := &toCanonicalState{
		limits: limits,
		stack:  make(map[*engine.WidgetNode]bool),
	}
	vnode := state.convert(node, 1)
	return vnode, state.err
}

// FromCanonical converts a canonical VNode tree to an Alap render tree.
//
// Text VNodes become Text widgets; elements use the recorded Alap widget type
// when present and otherwise infer a type from the HTML tag. Child Parent
// pointers are rebuilt. Nil input yields nil.
func FromCanonical(vnode *canonicalui.VNode) *engine.WidgetNode {
	node, _ := FromCanonicalWithLimits(vnode, DefaultLimits())
	return node
}

// FromCanonicalWithLimits is FromCanonical with explicit bounds. On a limit or
// cycle violation it returns the safely truncated partial tree together with
// the first error.
func FromCanonicalWithLimits(vnode *canonicalui.VNode, limits Limits) (*engine.WidgetNode, error) {
	limits = limits.normalized()
	state := &fromCanonicalState{
		limits: limits,
		stack:  make(map[*canonicalui.VNode]bool),
	}
	node := state.convert(vnode, 1)
	return node, state.err
}

// ToCanonicalJSON converts Alap's render tree into stable canonical JSON.
//
// Map keys are emitted in sorted order by encoding/json, so repeated calls for
// the same tree produce identical bytes. Invalid, oversized or over-deep input
// produces an error rather than a panic.
func ToCanonicalJSON(node *engine.WidgetNode) ([]byte, error) {
	return ToCanonicalJSONWithLimits(node, DefaultLimits())
}

// ToCanonicalJSONWithLimits is ToCanonicalJSON with explicit bounds.
func ToCanonicalJSONWithLimits(node *engine.WidgetNode, limits Limits) ([]byte, error) {
	limits = limits.normalized()
	vnode, err := ToCanonicalWithLimits(node, limits)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(vnode)
	if err != nil {
		return nil, fmt.Errorf("bridge: encode canonical JSON: %w", err)
	}
	if len(data) > limits.MaxJSONBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrJSONTooLarge, len(data), limits.MaxJSONBytes)
	}
	return data, nil
}

// FromCanonicalJSON decodes stable canonical JSON into an Alap render tree.
//
// Malformed, oversized and over-deep inputs return errors instead of panicking.
// The JSON literal null decodes to a nil tree.
func FromCanonicalJSON(data []byte) (*engine.WidgetNode, error) {
	return FromCanonicalJSONWithLimits(data, DefaultLimits())
}

// FromCanonicalJSONWithLimits is FromCanonicalJSON with explicit bounds.
func FromCanonicalJSONWithLimits(data []byte, limits Limits) (*engine.WidgetNode, error) {
	limits = limits.normalized()
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrMalformedJSON)
	}
	if len(data) > limits.MaxJSONBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrJSONTooLarge, len(data), limits.MaxJSONBytes)
	}
	var vnode *canonicalui.VNode
	if err := json.Unmarshal(data, &vnode); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedJSON, err)
	}
	return FromCanonicalWithLimits(vnode, limits)
}

// Validate checks an Alap render tree for cycles and for the default depth and
// node-count bounds.
func Validate(node *engine.WidgetNode) error {
	return ValidateWithLimits(node, DefaultLimits())
}

// ValidateWithLimits is Validate with explicit bounds.
func ValidateWithLimits(node *engine.WidgetNode, limits Limits) error {
	_, err := ToCanonicalWithLimits(node, limits)
	return err
}

// ValidateCanonical checks a canonical VNode tree for cycles and for the
// default depth and node-count bounds.
func ValidateCanonical(vnode *canonicalui.VNode) error {
	return ValidateCanonicalWithLimits(vnode, DefaultLimits())
}

// ValidateCanonicalWithLimits is ValidateCanonical with explicit bounds.
func ValidateCanonicalWithLimits(vnode *canonicalui.VNode, limits Limits) error {
	_, err := FromCanonicalWithLimits(vnode, limits)
	return err
}

// RoundTrip converts an Alap tree to canonical form and back, then verifies
// that the observable tree survived the conversion.
//
// Bounds and Parent pointers are intentionally excluded from the comparison;
// numeric and bool prop types may normalize while their printed values stay
// equivalent. A cycle, depth overflow or structural mismatch is an error.
func RoundTrip(node *engine.WidgetNode) (*engine.WidgetNode, error) {
	return RoundTripWithLimits(node, DefaultLimits())
}

// RoundTripWithLimits is RoundTrip with explicit bounds.
func RoundTripWithLimits(node *engine.WidgetNode, limits Limits) (*engine.WidgetNode, error) {
	limits = limits.normalized()
	canonical, err := ToCanonicalWithLimits(node, limits)
	if err != nil {
		return nil, err
	}
	back, err := FromCanonicalWithLimits(canonical, limits)
	if err != nil {
		return nil, err
	}
	// Compare canonical forms rather than raw Go values: numeric props are
	// allowed to normalize to float64, and empty/nil child slices are
	// equivalent. A real loss still changes the canonical tree.
	reencoded, err := ToCanonicalWithLimits(back, limits)
	if err != nil {
		return nil, err
	}
	if !equalCanonical(canonical, reencoded) {
		return back, ErrRoundTripMismatch
	}
	return back, nil
}

// TagForWidgetType maps an Alap widget type to a sane HTML tag. Unknown types
// map to div.
func TagForWidgetType(widgetType string) string {
	if tag, ok := widgetToTag[widgetType]; ok {
		return tag
	}
	return "div"
}

// WidgetTypeForTag maps an HTML tag to a reasonable Alap widget type. It is
// used only when a canonical element has no WidgetTypeAttr; ambiguous
// containers default to Div.
func WidgetTypeForTag(tag string) string {
	if widgetType, ok := tagToWidget[strings.ToLower(strings.TrimSpace(tag))]; ok {
		return widgetType
	}
	return "Div"
}

// widgetToTag is intentionally explicit: adding a widget type must choose an
// HTML tag deliberately rather than falling through to a silently wrong one.
var widgetToTag = map[string]string{
	"Text":        "span",
	"Label":       "span",
	"Badge":       "span",
	"Tooltip":     "span",
	"Paragraph":   "p",
	"Heading":     "h1",
	"Title":       "h1",
	"Code":        "code",
	"Button":      "button",
	"IconButton":  "button",
	"ImageButton": "button",
	"Tab":         "button",
	"Switch":      "button",
	"Toggle":      "button",
	"TextInput":   "input",
	"Input":       "input",
	"TextField":   "input",
	"SearchField": "input",
	"Checkbox":    "input",
	"CheckBox":    "input",
	"Slider":      "input",
	"Range":       "input",
	"TextArea":    "textarea",
	"Image":       "img",
	"Avatar":      "img",
	"Icon":        "img",
	"Divider":     "hr",
	"Separator":   "hr",
	"Spacer":      "span",
	"Column":      "div",
	"Row":         "div",
	"Flex":        "div",
	"Stack":       "div",
	"VStack":      "div",
	"HStack":      "div",
	"ZStack":      "div",
	"Container":   "div",
	"Card":        "div",
	"ScrollView":  "div",
	"GridView":    "div",
	"Group":       "div",
	"Overlay":     "div",
	"Page":        "main",
	"Main":        "main",
	"Section":     "section",
	"Header":      "header",
	"Footer":      "footer",
	"Navigation":  "nav",
	"Nav":         "nav",
	"Breadcrumb":  "nav",
	"Menu":        "nav",
	"MenuItem":    "li",
	"Form":        "form",
	"List":        "ul",
	"ListItem":    "li",
	"Link":        "a",
	"Hyperlink":   "a",
	"ProgressBar": "progress",
	"Progress":    "progress",
	"Dialog":      "dialog",
	"Modal":       "dialog",
	"Table":       "table",
	"TableRow":    "tr",
	"TableCell":   "td",
	"TableHeader": "th",
	"TableBody":   "tbody",
	"TableFoot":   "tfoot",
	"Select":      "select",
	"Option":      "option",
	"Canvas":      "canvas",
	"Video":       "video",
	"Audio":       "audio",
	"Frame":       "iframe",
}

// tagToWidget is the inverse used for canonical trees produced elsewhere. Only
// unambiguous tags are listed; div deliberately defaults to the neutral Div
// widget because Column/Row/Flex/Card all share it.
var tagToWidget = map[string]string{
	"span":     "Text",
	"p":        "Text",
	"h1":       "Heading",
	"h2":       "Heading",
	"h3":       "Heading",
	"h4":       "Heading",
	"h5":       "Heading",
	"h6":       "Heading",
	"code":     "Code",
	"button":   "Button",
	"input":    "TextInput",
	"textarea": "TextArea",
	"img":      "Image",
	"hr":       "Divider",
	"div":      "Div",
	"main":     "Page",
	"section":  "Section",
	"header":   "Header",
	"footer":   "Footer",
	"nav":      "Navigation",
	"form":     "Form",
	"ul":       "List",
	"ol":       "List",
	"li":       "ListItem",
	"a":        "Link",
	"progress": "ProgressBar",
	"dialog":   "Dialog",
	"table":    "Table",
	"tr":       "TableRow",
	"td":       "TableCell",
	"th":       "TableHeader",
	"tbody":    "TableBody",
	"tfoot":    "TableFoot",
	"select":   "Select",
	"option":   "Option",
	"canvas":   "Canvas",
	"video":    "Video",
	"audio":    "Audio",
	"iframe":   "Frame",
}

var textLikeWidgets = map[string]bool{
	"Text":      true,
	"Label":     true,
	"Paragraph": true,
	"Heading":   true,
	"Title":     true,
	"Badge":     true,
	"Code":      true,
}

var boolProps = map[string]bool{
	"disabled":  true,
	"enabled":   true,
	"checked":   true,
	"selected":  true,
	"hidden":    true,
	"visible":   true,
	"readonly":  true,
	"required":  true,
	"open":      true,
	"bold":      true,
	"italic":    true,
	"underline": true,
	"wrap":      true,
	"grow":      true,
	"multiline": true,
	"focused":   true,
	"invalid":   true,
	"loading":   true,
	"draggable": true,
}

var numericProps = map[string]bool{
	"fontsize":      true,
	"fontweight":    true,
	"width":         true,
	"height":        true,
	"minwidth":      true,
	"maxwidth":      true,
	"minheight":     true,
	"maxheight":     true,
	"flex":          true,
	"flexgrow":      true,
	"flexshrink":    true,
	"borderradius":  true,
	"borderwidth":   true,
	"padding":       true,
	"paddingtop":    true,
	"paddingright":  true,
	"paddingbottom": true,
	"paddingleft":   true,
	"margin":        true,
	"margintop":     true,
	"marginright":   true,
	"marginbottom":  true,
	"marginleft":    true,
	"gap":           true,
	"lineheight":    true,
	"opacity":       true,
	"elevation":     true,
	"zindex":        true,
	"rotation":      true,
	"scale":         true,
	"top":           true,
	"right":         true,
	"bottom":        true,
	"left":          true,
	"spacing":       true,
	"aspectratio":   true,
	"duration":      true,
	"delay":         true,
	"columns":       true,
	"rows":          true,
	"maxlines":      true,
	"minlines":      true,
	"blurradius":    true,
	"shadowradius":  true,
	"shadowoffsetx": true,
	"shadowoffsety": true,
	"strokewidth":   true,
	"itemwidth":     true,
	"itemheight":    true,
}

type toCanonicalState struct {
	limits Limits
	stack  map[*engine.WidgetNode]bool
	nodes  int
	err    error
}

func (s *toCanonicalState) fail(err error) *canonicalui.VNode {
	if s.err == nil {
		s.err = err
	}
	return nil
}

func (s *toCanonicalState) convert(node *engine.WidgetNode, depth int) *canonicalui.VNode {
	if node == nil {
		return nil
	}
	if depth > s.limits.MaxDepth {
		return s.fail(fmt.Errorf("%w: depth %d exceeds limit %d at widget %q",
			ErrDepthExceeded, depth, s.limits.MaxDepth, node.Type))
	}
	if s.stack[node] {
		return s.fail(fmt.Errorf("%w: widget %q at depth %d is its own ancestor",
			ErrCycle, node.Type, depth))
	}
	if s.nodes >= s.limits.MaxNodes {
		return s.fail(fmt.Errorf("%w: limit %d", ErrNodeLimitExceeded, s.limits.MaxNodes))
	}
	s.nodes++
	s.stack[node] = true
	defer delete(s.stack, node)

	key := ""
	attrs := make(map[string]string, len(node.Props)+1)
	for name, value := range node.Props {
		if name == KeyProp {
			key = stringifyProp(value)
			continue
		}
		attrs[name] = stringifyProp(value)
	}
	attrs[WidgetTypeAttr] = node.Type

	events := make(map[string]string, len(node.Events))
	for name := range node.Events {
		// Canonical VNodes carry handler names, not functions. The event name
		// is the only stable identifier available.
		events[name] = name
	}

	vnode := &canonicalui.VNode{
		Type:   canonicalui.VNodeElement,
		Tag:    TagForWidgetType(node.Type),
		Key:    key,
		ID:     node.ID,
		Attrs:  attrs,
		Events: events,
	}
	if textLikeWidgets[node.Type] {
		if text, ok := node.Props["text"]; ok {
			vnode.Text = stringifyProp(text)
		} else if label, ok := node.Props["label"]; ok {
			vnode.Text = stringifyProp(label)
		}
	}

	for _, child := range node.Children {
		if child == nil {
			continue
		}
		converted := s.convert(child, depth+1)
		if converted != nil {
			vnode.Children = append(vnode.Children, converted)
		}
	}
	return vnode
}

type fromCanonicalState struct {
	limits Limits
	stack  map[*canonicalui.VNode]bool
	nodes  int
	err    error
}

func (s *fromCanonicalState) fail(err error) *engine.WidgetNode {
	if s.err == nil {
		s.err = err
	}
	return nil
}

func (s *fromCanonicalState) convert(vnode *canonicalui.VNode, depth int) *engine.WidgetNode {
	if vnode == nil {
		return nil
	}
	if depth > s.limits.MaxDepth {
		return s.fail(fmt.Errorf("%w: depth %d exceeds limit %d at tag %q",
			ErrDepthExceeded, depth, s.limits.MaxDepth, vnode.Tag))
	}
	if s.stack[vnode] {
		return s.fail(fmt.Errorf("%w: tag %q at depth %d is its own ancestor",
			ErrCycle, vnode.Tag, depth))
	}
	if s.nodes >= s.limits.MaxNodes {
		return s.fail(fmt.Errorf("%w: limit %d", ErrNodeLimitExceeded, s.limits.MaxNodes))
	}
	s.nodes++
	s.stack[vnode] = true
	defer delete(s.stack, vnode)

	widgetType := ""
	if vnode.Type == canonicalui.VNodeText {
		widgetType = "Text"
	} else if recorded, ok := vnode.Attrs[WidgetTypeAttr]; ok {
		widgetType = recorded
	} else {
		widgetType = WidgetTypeForTag(vnode.Tag)
	}

	node := &engine.WidgetNode{
		ID:       vnode.ID,
		Type:     widgetType,
		Props:    make(map[string]interface{}, len(vnode.Attrs)+1),
		Children: nil,
		Events:   make(map[string]engine.EventHandler, len(vnode.Events)),
	}
	for name, raw := range vnode.Attrs {
		if name == WidgetTypeAttr {
			continue
		}
		node.Props[name] = restoreProp(name, raw)
	}
	if vnode.Key != "" {
		node.Props[KeyProp] = vnode.Key
	}
	if vnode.Type == canonicalui.VNodeText {
		if _, ok := node.Props["text"]; !ok {
			node.Props["text"] = vnode.Text
		}
	} else if textLikeWidgets[widgetType] {
		if _, ok := node.Props["text"]; !ok && vnode.Text != "" {
			node.Props["text"] = vnode.Text
		}
	}
	for name := range vnode.Events {
		// Handler names are preserved; a live callback cannot cross this
		// boundary, so callers rebind the names after conversion.
		node.Events[name] = nil
	}
	for _, child := range vnode.Children {
		if child == nil {
			continue
		}
		converted := s.convert(child, depth+1)
		if converted != nil {
			node.AddChild(converted)
		}
	}
	return node
}

func stringifyProp(value interface{}) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case int:
		return strconv.FormatInt(int64(typed), 10)
	case int8:
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint:
		return strconv.FormatUint(uint64(typed), 10)
	case uint8:
		return strconv.FormatUint(uint64(typed), 10)
	case uint16:
		return strconv.FormatUint(uint64(typed), 10)
	case uint32:
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case float32:
		return strconv.FormatFloat(float64(typed), 'g', -1, 32)
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case json.Number:
		return typed.String()
	case []byte:
		return string(typed)
	}

	// Functions, channels and pointers do not have a stable value. Name their
	// type instead of printing an address that changes between runs.
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Ptr, reflect.UnsafePointer:
		return "<" + rv.Type().String() + ">"
	}
	return fmt.Sprint(value)
}

func restoreProp(name, raw string) interface{} {
	if raw == "" {
		return raw
	}
	lower := strings.ToLower(name)
	if boolProps[lower] {
		switch strings.ToLower(raw) {
		case "true", "1":
			return true
		case "false", "0":
			return false
		}
		return raw
	}
	if numericProps[lower] {
		if number, err := strconv.ParseFloat(raw, 64); err == nil {
			if !math.IsNaN(number) && !math.IsInf(number, 0) {
				return number
			}
		}
	}
	return raw
}

func equalCanonical(left, right *canonicalui.VNode) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left.Type != right.Type || left.Tag != right.Tag || left.Key != right.Key ||
		left.ID != right.ID || left.Text != right.Text {
		return false
	}
	if !equalStringMaps(left.Attrs, right.Attrs) || !equalStringMaps(left.Events, right.Events) {
		return false
	}
	if len(left.Children) != len(right.Children) {
		return false
	}
	for index := range left.Children {
		if !equalCanonical(left.Children[index], right.Children[index]) {
			return false
		}
	}
	return true
}

func equalStringMaps(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for name, leftValue := range left {
		rightValue, ok := right[name]
		if !ok || leftValue != rightValue {
			return false
		}
	}
	return true
}
