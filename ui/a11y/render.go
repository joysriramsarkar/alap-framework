package a11y

import (
	"fmt"
	"strconv"
	"strings"
)

// RenderText renders a deterministic textual dump of an accessibility tree.
//
// Each line is an indented role, an optional quoted label, and optional
// bracketed state in the form [disabled, checked, value="...", level=2].
// Labels, descriptions, hints, and values are escaped with strconv.Quote so the
// output is unambiguous even when widget text contains quotes or newlines.
func RenderText(root *Node) string {
	if root == nil {
		return "<empty accessibility tree>\n"
	}
	var output strings.Builder
	renderNodeText(&output, root, 0)
	return output.String()
}

func renderNodeText(output *strings.Builder, node *Node, depth int) {
	if node == nil {
		return
	}
	output.WriteString(strings.Repeat("  ", depth))
	role := node.Role
	if role == "" {
		role = RoleGeneric
	}
	output.WriteString(string(role))
	if node.Label != "" {
		output.WriteByte(' ')
		output.WriteString(strconv.Quote(node.Label))
	}

	attributes := make([]string, 0, 8)
	if node.Disabled {
		attributes = append(attributes, "disabled")
	}
	if node.Selected {
		attributes = append(attributes, "selected")
	}
	if node.Checked {
		attributes = append(attributes, "checked")
	}
	if node.Value != "" {
		attributes = append(attributes, "value="+strconv.Quote(node.Value))
	}
	if node.Level > 0 {
		attributes = append(attributes, fmt.Sprintf("level=%d", node.Level))
	}
	if node.Focusable {
		attributes = append(attributes, "focusable")
	}
	if node.Description != "" {
		attributes = append(attributes, "description="+strconv.Quote(node.Description))
	}
	if node.Hint != "" {
		attributes = append(attributes, "hint="+strconv.Quote(node.Hint))
	}
	if len(attributes) > 0 {
		output.WriteString(" [")
		output.WriteString(strings.Join(attributes, ", "))
		output.WriteByte(']')
	}
	output.WriteByte('\n')

	for _, child := range node.Children {
		renderNodeText(output, child, depth+1)
	}
}
