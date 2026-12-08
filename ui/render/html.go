package render

import (
	"html"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// RenderHTML renders a safe static HTML projection of a WidgetNode tree. It is
// complementary to SSR; interactive event handlers are serialized by a browser
// runtime, not embedded into HTML. Text and attributes are escaped.
func RenderHTML(node *engine.WidgetNode) string {
	var output strings.Builder
	renderHTMLNode(&output, node)
	return output.String()
}

func renderHTMLNode(output *strings.Builder, node *engine.WidgetNode) {
	if node == nil {
		return
	}
	typeName := node.Type
	class := "alap-" + strings.ToLower(strings.ReplaceAll(typeName, "_", "-"))
	id := node.ID
	switch node.Type {
	case "Text":
		output.WriteString(`<span class="alap-text"`)
		writeIDClass(output, id, class)
		output.WriteByte('>')
		output.WriteString(html.EscapeString(node.GetStringProp("text", "")))
		output.WriteString(`</span>`)
		return
	case "Button":
		output.WriteString(`<button type="button"`)
		writeIDClass(output, id, class)
		output.WriteByte('>')
		if len(node.Children) == 0 {
			output.WriteString(html.EscapeString(node.GetStringProp("label", node.GetStringProp("text", ""))))
		} else {
			renderChildren(output, node)
		}
		output.WriteString(`</button>`)
		return
	case "TextInput", "Input", "SearchInput":
		inputType := node.GetStringProp("inputType", node.GetStringProp("type", "text"))
		if node.Type == "SearchInput" {
			inputType = "search"
		}
		output.WriteString(`<input type="`)
		output.WriteString(html.EscapeString(inputType))
		output.WriteByte('"')
		writeIDClass(output, id, class)
		if value := node.GetStringProp("value", ""); value != "" {
			output.WriteString(` value="`)
			output.WriteString(html.EscapeString(value))
			output.WriteByte('"')
		}
		if placeholder := node.GetStringProp("placeholder", ""); placeholder != "" {
			output.WriteString(` placeholder="`)
			output.WriteString(html.EscapeString(placeholder))
			output.WriteByte('"')
		}
		if label := node.GetStringProp("label", ""); label != "" {
			output.WriteString(` aria-label="`)
			output.WriteString(html.EscapeString(label))
			output.WriteByte('"')
		}
		output.WriteByte('>')
		return
	case "Badge":
		output.WriteString(`<span`)
		writeIDClass(output, id, class)
		if variant := node.GetStringProp("variant", ""); variant != "" {
			output.WriteString(` data-variant="`)
			output.WriteString(html.EscapeString(variant))
			output.WriteByte('"')
		}
		output.WriteByte('>')
		output.WriteString(html.EscapeString(node.GetStringProp("text", node.GetStringProp("label", ""))))
		output.WriteString(`</span>`)
		return
	case "Image":
		output.WriteString(`<img`)
		writeIDClass(output, id, class)
		if source := node.GetStringProp("src", node.GetStringProp("source", "")); source != "" {
			output.WriteString(` src="`)
			output.WriteString(html.EscapeString(source))
			output.WriteByte('"')
		}
		output.WriteString(` alt="`)
		output.WriteString(html.EscapeString(node.GetStringProp("alt", "")))
		output.WriteString(`">`)
		return
	case "Divider":
		output.WriteString(`<hr`)
		writeIDClass(output, id, class)
		output.WriteByte('>')
		return
	case "Spacer":
		output.WriteString(`<span class="alap-spacer"`)
		writeIDClass(output, id, class)
		output.WriteString(` aria-hidden="true"></span>`)
		return
	}
	tag := "div"
	if typeName == "Column" || typeName == "Row" || typeName == "Flex" {
		tag = "div"
	}
	output.WriteByte('<')
	output.WriteString(tag)
	writeIDClass(output, id, class)
	output.WriteString(` data-alap-type="`)
	output.WriteString(html.EscapeString(typeName))
	output.WriteByte('"')
	output.WriteByte('>')
	renderChildren(output, node)
	output.WriteString(`</`)
	output.WriteString(tag)
	output.WriteByte('>')
}
func renderChildren(output *strings.Builder, node *engine.WidgetNode) {
	for _, child := range node.Children {
		renderHTMLNode(output, child)
	}
}
func writeIDClass(output *strings.Builder, id, class string) {
	if id != "" {
		output.WriteString(` id="`)
		output.WriteString(html.EscapeString(id))
		output.WriteByte('"')
	}
	output.WriteString(` class="`)
	output.WriteString(html.EscapeString(class))
	output.WriteByte('"')
}

func RenderHTMLPage(title string, node *engine.WidgetNode) string {
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + html.EscapeString(title) + `</title></head><body>` + RenderHTML(node) + `</body></html>`
}
