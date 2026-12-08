package widgets

import (
	"fmt"
	"reflect"
	"sort"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// canonicalTypes is the sorted widget set implemented by this package. It
// mirrors the canonical NilLang pkg/alap/ui widget list plus the legacy Alap
// primitives that predate the canonical builders.
var canonicalTypes = []string{
	"Badge",
	"Button",
	"Card",
	"CartLineItem",
	"CartPanel",
	"Column",
	"Dashboard",
	"DataGrid",
	"DatePicker",
	"Divider",
	"Form",
	"FormField",
	"Image",
	"Input",
	"MetricCard",
	"Modal",
	"NavItem",
	"Navigation",
	"NumberInput",
	"Page",
	"ProductCard",
	"ProductCardUI",
	"ReceiptPreview",
	"Row",
	"Spacer",
	"SplitPane",
	"Switch",
	"TabItem",
	"Table",
	"Tabs",
	"Text",
	"TextInput",
}

var canonicalTypeSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(canonicalTypes))
	for _, name := range canonicalTypes {
		set[name] = struct{}{}
	}
	return set
}()

// requiredProps lists the props a widget type must carry. Presence (not
// truthiness) is checked for numbers and booleans; empty strings, nil and
// empty slices/maps count as missing.
var requiredProps = map[string][]string{
	"Badge":          {"text"},
	"Button":         {"text"},
	"CartLineItem":   {"productID", "name", "qty", "lineTotal"},
	"CartPanel":      {"currency"},
	"Dashboard":      {"title"},
	"DataGrid":       {"columns"},
	"DatePicker":     {"value"},
	"FormField":      {"label"},
	"Image":          {"src"},
	"Input":          {"placeholder"},
	"MetricCard":     {"label", "value"},
	"Modal":          {"title"},
	"NavItem":        {"label"},
	"Navigation":     {"brand"},
	"NumberInput":    {"value"},
	"Page":           {"title"},
	"ProductCard":    {"name", "price"},
	"ProductCardUI":  {"name", "price"},
	"ReceiptPreview": {"storeName"},
	"SplitPane":      {"ratio"},
	"TabItem":        {"title"},
	"Table":          {"columns"},
	"Tabs":           {"items"},
	"Text":           {"text"},
	"TextInput":      {"placeholder"},
}

// Issue describes a tree validation problem.
type Issue struct {
	NodeID  string
	Type    string
	Message string
}

// CanonicalWidgetTypes returns the sorted, complete list of widget type strings
// known to this package.
func CanonicalWidgetTypes() []string {
	out := make([]string, len(canonicalTypes))
	copy(out, canonicalTypes)
	sort.Strings(out)
	return out
}

// IsCanonicalType reports whether t belongs to the canonical widget set.
func IsCanonicalType(t string) bool {
	_, ok := canonicalTypeSet[t]
	return ok
}

// ValidateTree walks root and reports unknown widget types, duplicate non-empty
// node IDs and missing required props. It is nil-safe and cycle-safe: a node
// visited once is never inspected again.
func ValidateTree(root *engine.WidgetNode) []Issue {
	var issues []Issue
	seenIDs := make(map[string]struct{})
	visited := make(map[*engine.WidgetNode]struct{})

	var walk func(*engine.WidgetNode)
	walk = func(node *engine.WidgetNode) {
		if node == nil {
			return
		}
		if _, ok := visited[node]; ok {
			return
		}
		visited[node] = struct{}{}

		if !IsCanonicalType(node.Type) {
			issues = append(issues, Issue{
				NodeID:  node.ID,
				Type:    node.Type,
				Message: fmt.Sprintf("unknown widget type %q", node.Type),
			})
		}

		if node.ID != "" {
			if _, exists := seenIDs[node.ID]; exists {
				issues = append(issues, Issue{
					NodeID:  node.ID,
					Type:    node.Type,
					Message: fmt.Sprintf("duplicate node id %q", node.ID),
				})
			} else {
				seenIDs[node.ID] = struct{}{}
			}
		}

		for _, prop := range requiredProps[node.Type] {
			if isMissingProp(node.Props[prop]) {
				issues = append(issues, Issue{
					NodeID:  node.ID,
					Type:    node.Type,
					Message: fmt.Sprintf("%s requires prop %q", node.Type, prop),
				})
			}
		}

		for _, child := range node.Children {
			walk(child)
		}
	}

	walk(root)
	return issues
}

func isMissingProp(value interface{}) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.String:
		return rv.Len() == 0
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() == 0
	case reflect.Ptr, reflect.Interface:
		return rv.IsNil()
	}
	return false
}
