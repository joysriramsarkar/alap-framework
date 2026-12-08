package layout

import (
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func layoutFloat(node *engine.WidgetNode, fallback float64, names ...string) float64 {
	if node == nil {
		return fallback
	}
	for _, name := range names {
		if value, ok := node.Props[name]; ok {
			switch v := value.(type) {
			case float64:
				return v
			case float32:
				return float64(v)
			case int:
				return float64(v)
			case int32:
				return float64(v)
			case int64:
				return float64(v)
			}
		}
	}
	return fallback
}
func layoutString(node *engine.WidgetNode, names ...string) string {
	if node == nil {
		return ""
	}
	for _, name := range names {
		if value, ok := node.Props[name].(string); ok {
			return value
		}
	}
	return ""
}
func layoutClamp(value, min, max float64) float64 {
	if value < 0 {
		value = 0
	}
	if min > 0 && value < min {
		value = min
	}
	if max > 0 && value > max {
		value = max
	}
	return value
}
func nodeFlexDirection(node *engine.WidgetNode, fallback FlexDirection) FlexDirection {
	value := strings.ToLower(strings.ReplaceAll(layoutString(node, "flexDirection", "flex-direction", "direction"), "_", "-"))
	switch value {
	case "row":
		return FlexDirectionRow
	case "row-reverse":
		return FlexDirectionRowReverse
	case "column":
		return FlexDirectionColumn
	case "column-reverse":
		return FlexDirectionColumnReverse
	}
	return fallback
}
func reverseWidgetChildren(children []*engine.WidgetNode) {
	for left, right := 0, len(children)-1; left < right; left, right = left+1, right-1 {
		children[left], children[right] = children[right], children[left]
	}
}
func flexRow(dir FlexDirection) bool {
	return dir == FlexDirectionRow || dir == FlexDirectionRowReverse
}
func childMinMain(child *engine.WidgetNode, dir FlexDirection) float64 {
	if flexRow(dir) {
		return layoutFloat(child, 0, "minMain", "minWidth", "min-width")
	}
	return layoutFloat(child, 0, "minMain", "minHeight", "min-height")
}
func childMaxMain(child *engine.WidgetNode, dir FlexDirection) float64 {
	if flexRow(dir) {
		return layoutFloat(child, 0, "maxMain", "maxWidth", "max-width")
	}
	return layoutFloat(child, 0, "maxMain", "maxHeight", "max-height")
}
func childMinCross(child *engine.WidgetNode, dir FlexDirection) float64 {
	if flexRow(dir) {
		return layoutFloat(child, 0, "minCross", "minHeight", "min-height")
	}
	return layoutFloat(child, 0, "minCross", "minWidth", "min-width")
}
func childMaxCross(child *engine.WidgetNode, dir FlexDirection) float64 {
	if flexRow(dir) {
		return layoutFloat(child, 0, "maxCross", "maxHeight", "max-height")
	}
	return layoutFloat(child, 0, "maxCross", "maxWidth", "max-width")
}
func flexWrapEnabled(node *engine.WidgetNode) bool {
	if value, ok := node.Props["wrap"].(bool); ok {
		return value
	}
	value := strings.ToLower(strings.TrimSpace(layoutString(node, "flexWrap", "flex-wrap", "wrap")))
	return value == "wrap" || value == "wrap-reverse" || value == "true"
}
func flexWrapReverseEnabled(node *engine.WidgetNode) bool {
	return strings.ToLower(strings.TrimSpace(layoutString(node, "flexWrap", "flex-wrap", "wrap"))) == "wrap-reverse"
}

func flexShrink(child *engine.WidgetNode) float64 {
	value := layoutFloat(child, 1, "flexShrink", "flex-shrink")
	if value < 0 {
		return 0
	}
	return value
}

func shrinkMainAxis(children []*engine.WidgetNode, sizes []engine.Rect, overflow float64, dir FlexDirection) {
	if overflow <= 0 {
		return
	}
	active := make([]bool, len(children))
	for i, child := range children {
		main := sizes[i].Height
		if flexRow(dir) {
			main = sizes[i].Width
		}
		active[i] = flexShrink(child) > 0 && main > childMinMain(child, dir)
	}
	for overflow > 0.0001 {
		activeScaled := 0.0
		for i, child := range children {
			if !active[i] {
				continue
			}
			main := sizes[i].Height
			if flexRow(dir) {
				main = sizes[i].Width
			}
			activeScaled += flexShrink(child) * main
		}
		if activeScaled <= 0 {
			return
		}
		applied := 0.0
		for i, child := range children {
			if !active[i] {
				continue
			}
			main := sizes[i].Height
			if flexRow(dir) {
				main = sizes[i].Width
			}
			reduction := overflow * (flexShrink(child) * main / activeScaled)
			allowed := main - childMinMain(child, dir)
			if reduction > allowed {
				reduction = allowed
			}
			if reduction > 0 {
				if flexRow(dir) {
					sizes[i].Width -= reduction
				} else {
					sizes[i].Height -= reduction
				}
				applied += reduction
			}
			after := sizes[i].Height
			if flexRow(dir) {
				after = sizes[i].Width
			}
			if after <= childMinMain(child, dir)+0.0001 {
				active[i] = false
			}
		}
		if applied <= 0 {
			return
		}
		overflow -= applied
	}
}

func baselineOf(node *engine.WidgetNode, height float64) float64 {
	if value := layoutFloat(node, -1, "baseline"); value >= 0 {
		return value
	}
	if node.Type == "Text" {
		return layoutFloat(node, 14, "fontSize")
	}
	if node.Type == "Button" || node.Type == "TextInput" {
		return height * 0.7
	}
	return height
}
func itemAlign(node *engine.WidgetNode, inherited AlignItems) AlignItems {
	if value := layoutString(node, "alignSelf", "align-self"); value != "" {
		value = strings.TrimPrefix(strings.ToLower(value), "flex-")
		switch value {
		case "start":
			return AlignFlexStart
		case "end":
			return AlignFlexEnd
		}
		return parseAlignItems(value)
	}
	return inherited
}

// Full wrapping is implemented in flex_wrapped.go.
