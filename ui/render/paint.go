package render

import (
	"image/color"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// PaintOptions configures PaintTree. The zero value is valid and selects the
// same defaults as the reference theme: black text, white surfaces, and the
// standard font size.
type PaintOptions struct {
	// TextColor overrides the default text colour when a node does not set a
	// "color" prop. A nil value selects opaque black.
	TextColor color.Color
	// FontSize overrides the fallback font size when a node does not set a
	// "fontSize" prop. A non-positive value selects DefaultFontSize.
	FontSize float64
	// SurfaceColor is used for containers that do not set a "backgroundColor"
	// prop. A nil value leaves those containers transparent.
	SurfaceColor color.Color
}

// PaintTree walks a laid-out widget tree and issues draw commands to r.
//
// The caller owns the frame lifecycle: call r.BeginFrame before PaintTree and
// r.EndFrame afterwards. Bounds must already be computed (for example with
// ui/layout.ComputeLayout); PaintTree never mutates the tree.
//
// Unknown widget types are treated as transparent containers so new widgets do
// not break rendering. Invisible and zero-sized nodes are skipped. A nil tree is
// a no-op. Errors from the renderer stop the walk and are returned unchanged.
func PaintTree(r Renderer, root *engine.WidgetNode, opts PaintOptions) error {
	if r == nil {
		return ErrNilRenderer
	}
	if root == nil {
		return nil
	}
	if opts.FontSize <= 0 {
		opts.FontSize = DefaultFontSize
	}
	if opts.TextColor == nil {
		opts.TextColor = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}
	visited := make(map[*engine.WidgetNode]bool)
	return paintNode(r, root, opts, visited)
}

func paintNode(r Renderer, node *engine.WidgetNode, opts PaintOptions, visited map[*engine.WidgetNode]bool) error {
	if node == nil || visited[node] || !visibleNode(node) {
		return nil
	}
	visited[node] = true

	bounds := node.Bounds
	drawable := bounds.Width > 0 && bounds.Height > 0
	if !drawable {
		for _, child := range node.Children {
			if err := paintNode(r, child, opts, visited); err != nil {
				return err
			}
		}
		return nil
	}

	switch node.Type {
	case "Text":
		return paintText(r, node, opts)
	case "Button":
		if err := paintSurface(r, node, color.RGBA{R: 23, G: 107, B: 255, A: 255}, 8); err != nil {
			return err
		}
		return paintCenteredText(r, node, textOf(node, "text", "label"), color.RGBA{R: 255, G: 255, B: 255, A: 255}, opts)
	case "TextInput", "Input", "NumberInput", "DatePicker", "SearchInput":
		if err := paintSurface(r, node, color.RGBA{R: 255, G: 255, B: 255, A: 255}, 6); err != nil {
			return err
		}
		text := node.GetStringProp("value", "")
		textColor := opts.TextColor
		if text == "" {
			text = node.GetStringProp("placeholder", "")
			textColor = color.RGBA{R: 142, G: 142, B: 147, A: 255}
		}
		if text == "" {
			return nil
		}
		return paintTextInBounds(r, node, text, parseColor(node, "color", textColor), opts, insetTextBounds(node.Bounds, 10))
	case "Image", "Avatar":
		style := DefaultStyle()
		style.Fill = parseColor(node, "backgroundColor", color.RGBA{R: 229, G: 229, B: 234, A: 255})
		style.CornerRadius = numberProp(node, "borderRadius", 0)
		return r.DrawImagePlaceholder(bounds, style)
	case "Divider":
		style := DefaultStyle()
		style.Fill = parseColor(node, "color", color.RGBA{R: 229, G: 229, B: 234, A: 255})
		return r.DrawRect(bounds, style)
	case "Spacer":
		return nil
	case "Switch":
		return paintSurface(r, node, color.RGBA{R: 52, G: 199, B: 89, A: 255}, 12)
	case "Badge":
		if err := paintSurface(r, node, parseColor(node, "backgroundColor", color.RGBA{R: 23, G: 107, B: 255, A: 255}), 10); err != nil {
			return err
		}
		return paintCenteredText(r, node, textOf(node, "text", "label"), color.RGBA{R: 255, G: 255, B: 255, A: 255}, opts)
	}

	// Tabs and navigation render their headers from child nodes. They are
	// transparent by default unless the caller sets a background.
	if err := paintSurfaceIfSet(r, node); err != nil {
		return err
	}
	for _, child := range node.Children {
		if err := paintNode(r, child, opts, visited); err != nil {
			return err
		}
	}
	return nil
}

func paintSurfaceIfSet(r Renderer, node *engine.WidgetNode) error {
	raw := strings.TrimSpace(node.GetStringProp("backgroundColor", ""))
	if raw == "" {
		return nil
	}
	return paintSurface(r, node, ParseHexColor(raw), numberProp(node, "borderRadius", 0))
}

func paintSurface(r Renderer, node *engine.WidgetNode, fallback color.Color, radius float64) error {
	style := DefaultStyle()
	style.Fill = parseColor(node, "backgroundColor", fallback)
	style.CornerRadius = numberProp(node, "borderRadius", radius)
	if border := strings.TrimSpace(node.GetStringProp("border", "")); border != "" {
		style.Stroke = ParseHexColor(border)
		style.StrokeWidth = 1
	}
	return r.DrawRect(node.Bounds, style)
}

func paintText(r Renderer, node *engine.WidgetNode, opts PaintOptions) error {
	return paintTextNode(r, node, node.GetStringProp("text", ""), parseColor(node, "color", opts.TextColor), opts, textAlignOf(node))
}

func paintCenteredText(r Renderer, node *engine.WidgetNode, text string, fallbackColor color.Color, opts PaintOptions) error {
	if text == "" {
		return nil
	}
	bounds := centeredTextBounds(node.Bounds, numberProp(node, "fontSize", opts.FontSize))
	return paintTextInBoundsWithAlign(r, node, text, parseColor(node, "color", fallbackColor), opts, bounds, AlignCenter)
}

func paintTextNode(r Renderer, node *engine.WidgetNode, text string, fallbackColor color.Color, opts PaintOptions, fallbackAlign TextAlign) error {
	if text == "" {
		return nil
	}
	style := TextStyle{
		Color:    parseColor(node, "color", fallbackColor),
		FontSize: numberProp(node, "fontSize", opts.FontSize),
		Bold:     boolProp(node, "bold", false),
		Italic:   boolProp(node, "italic", false),
		Align:    textAlignOf(node),
	}
	if !hasProp(node, "align") {
		style.Align = fallbackAlign
	}
	return r.DrawText(text, style, node.Bounds)
}

func paintTextInBounds(r Renderer, node *engine.WidgetNode, text string, fallbackColor color.Color, opts PaintOptions, bounds engine.Rect) error {
	return paintTextInBoundsWithAlign(r, node, text, fallbackColor, opts, bounds, textAlignOf(node))
}

func paintTextInBoundsWithAlign(r Renderer, node *engine.WidgetNode, text string, fallbackColor color.Color, opts PaintOptions, bounds engine.Rect, align TextAlign) error {
	style := TextStyle{
		Color:    parseColor(node, "color", fallbackColor),
		FontSize: numberProp(node, "fontSize", opts.FontSize),
		Bold:     boolProp(node, "bold", false),
		Italic:   boolProp(node, "italic", false),
		Align:    align,
	}
	return r.DrawText(text, style, bounds)
}

// centeredTextBounds returns a vertically centered, single-line slice of
// bounds. Horizontal centering comes from TextStyle.Align.
func centeredTextBounds(bounds engine.Rect, fontSize float64) engine.Rect {
	lineHeight := fontSize * 1.4
	if lineHeight > bounds.Height {
		return bounds
	}
	bounds.Y += (bounds.Height - lineHeight) / 2
	bounds.Height = lineHeight
	return bounds
}

func insetTextBounds(bounds engine.Rect, horizontal float64) engine.Rect {
	bounds.X += horizontal
	bounds.Width -= horizontal * 2
	if bounds.Width < 0 {
		bounds.Width = 0
	}
	return centeredTextBounds(bounds, DefaultFontSize)
}

func textAlignOf(node *engine.WidgetNode) TextAlign {
	switch strings.ToLower(strings.TrimSpace(node.GetStringProp("align", ""))) {
	case "center":
		return AlignCenter
	case "right", "end":
		return AlignRight
	default:
		return AlignLeft
	}
}

func visibleNode(node *engine.WidgetNode) bool {
	if value, ok := node.Props["visible"]; ok {
		if visible, ok := value.(bool); ok && !visible {
			return false
		}
	}
	if hidden, ok := node.Props["hidden"].(bool); ok && hidden {
		return false
	}
	return true
}

func textOf(node *engine.WidgetNode, keys ...string) string {
	for _, key := range keys {
		if value := node.GetStringProp(key, ""); value != "" {
			return value
		}
	}
	return ""
}

func parseColor(node *engine.WidgetNode, key string, fallback color.Color) color.Color {
	raw := strings.TrimSpace(node.GetStringProp(key, ""))
	if raw == "" {
		return fallback
	}
	return ParseHexColor(raw)
}

func hasProp(node *engine.WidgetNode, key string) bool {
	_, ok := node.Props[key]
	return ok
}

func numberProp(node *engine.WidgetNode, key string, fallback float64) float64 {
	return node.GetFloatProp(key, fallback)
}

func boolProp(node *engine.WidgetNode, key string, fallback bool) bool {
	value, ok := node.Props[key]
	if !ok {
		return fallback
	}
	boolean, ok := value.(bool)
	if !ok {
		return fallback
	}
	return boolean
}
