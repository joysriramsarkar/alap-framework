package widgets

import (
	"fmt"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// This file adds the canonical NilLang widget set (Page, Card, Navigation,
// Table/DataGrid, Form, MetricCard, Dashboard, Modal, SplitPane, ProductCard,
// NumberInput, Badge, Tabs, DatePicker, CartLineItem, CartPanel,
// ReceiptPreview, ...) as deterministic engine.WidgetNode builders.
//
// The original helpers in widgets.go are intentionally left untouched. Where a
// canonical name would collide with an existing helper (Button, Card) the
// canonical variant is exposed under a distinct Go name while still emitting
// the canonical widget type string.

// TableColumn describes one column of a Table or DataGrid.
type TableColumn struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Sortable bool   `json:"sortable,omitempty"`
	Align    string `json:"align,omitempty"`
}

// FormatMoney renders integer minor units (for example paisa or cents) without
// using floating point arithmetic for the conversion.
func FormatMoney(amount int64, currency string) string {
	sign := ""
	if amount < 0 {
		sign = "-"
		amount = -amount
	}
	units := amount / 100
	cents := amount % 100
	if currency == "" {
		return fmt.Sprintf("%s%d.%02d", sign, units, cents)
	}
	return fmt.Sprintf("%s%s %d.%02d", sign, currency, units, cents)
}

func childID(id, suffix string) string {
	if id == "" {
		return ""
	}
	return id + "-" + suffix
}

func textNode(id, text string, fontSize float64, color string) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Text")
	n.SetProp("text", text)
	n.SetProp("fontSize", fontSize)
	if color != "" {
		n.SetProp("color", color)
	}
	return n
}

func setEventIf(n *engine.WidgetNode, name string, handler engine.EventHandler) {
	if handler != nil {
		n.SetEvent(name, handler)
	}
}

// Page creates a canonical Page with a title header and vertically stacked
// content. The generated root is a Page node whose single child is a Column so
// the flex layout engine can stack the header and content.
func Page(id, title string, children ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Page")
	n.SetProp("title", title)
	n.SetProp("backgroundColor", "#0F172A")

	body := engine.NewWidgetNode(childID(id, "body"), "Column")
	body.SetProp("spacing", 16.0)
	body.SetProp("padding", 20.0)

	if title != "" {
		header := textNode(childID(id, "title"), title, 24.0, "#F8FAFC")
		header.SetProp("bold", true)
		body.AddChild(header)
	}
	for _, child := range children {
		body.AddChild(child)
	}
	n.AddChild(body)
	return n
}

// ContentCard creates a canonical Card with an optional title and a stacked
// body. The existing Card helper in widgets.go remains unchanged.
func ContentCard(id, title string, children ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Card")
	n.SetProp("title", title)
	n.SetProp("backgroundColor", "#1E293B")
	n.SetProp("borderRadius", 12.0)
	n.SetProp("padding", 16.0)

	body := engine.NewWidgetNode(childID(id, "body"), "Column")
	body.SetProp("spacing", 8.0)
	if title != "" {
		heading := textNode(childID(id, "title"), title, 18.0, "#E2E8F0")
		heading.SetProp("bold", true)
		body.AddChild(heading)
	}
	for _, child := range children {
		body.AddChild(child)
	}
	n.AddChild(body)
	return n
}

// ActionButton creates a canonical Button with a variant. The existing Button
// helper remains the minimal two-argument form.
func ActionButton(id, label, variant string, onClick engine.EventHandler) *engine.WidgetNode {
	if variant == "" {
		variant = "primary"
	}
	n := engine.NewWidgetNode(id, "Button")
	n.SetProp("text", label)
	n.SetProp("label", label)
	n.SetProp("variant", variant)
	n.SetProp("borderRadius", 8.0)
	switch variant {
	case "danger":
		n.SetProp("backgroundColor", "#DC2626")
		n.SetProp("color", "#FFFFFF")
	case "secondary":
		n.SetProp("backgroundColor", "#334155")
		n.SetProp("color", "#F8FAFC")
	case "ghost":
		n.SetProp("backgroundColor", "#00000000")
		n.SetProp("color", "#38BDF8")
	default:
		n.SetProp("backgroundColor", "#176BFF")
		n.SetProp("color", "#FFFFFF")
	}
	setEventIf(n, "onClick", onClick)
	return n
}

// Input creates a canonical Input field.
func Input(id, label, placeholder, value, variant string, onChange engine.EventHandler) *engine.WidgetNode {
	if variant == "" {
		variant = "text"
	}
	n := engine.NewWidgetNode(id, "Input")
	n.SetProp("label", label)
	n.SetProp("placeholder", placeholder)
	n.SetProp("value", value)
	n.SetProp("inputType", variant)
	n.SetProp("variant", variant)
	n.SetProp("height", 44.0)
	n.SetProp("borderRadius", 8.0)
	setEventIf(n, "onChange", onChange)
	return n
}

// NavItem creates a canonical NavItem. It also exposes onClick for pointer
// driven surfaces; onSelect is the semantic canonical hook.
func NavItem(id, label, path string, selected bool, onSelect engine.EventHandler) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "NavItem")
	n.SetProp("label", label)
	n.SetProp("text", label)
	n.SetProp("path", path)
	n.SetProp("selected", selected)
	n.SetProp("width", 112.0)
	n.SetProp("height", 40.0)

	textColor := "#94A3B8"
	if selected {
		textColor = "#38BDF8"
	}
	n.AddChild(textNode(childID(id, "label"), label, 14.0, textColor))

	setEventIf(n, "onSelect", onSelect)
	setEventIf(n, "onClick", onSelect)
	return n
}

// Navigation creates a canonical Navigation bar. items must be NavItem nodes
// (any node is accepted, but NavItem supplies the canonical metadata).
func Navigation(id, brand, selected string, items ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Navigation")
	n.SetProp("brand", brand)
	n.SetProp("selected", selected)
	n.SetProp("height", 56.0)

	row := engine.NewWidgetNode(childID(id, "row"), "Row")
	row.SetProp("spacing", 12.0)
	row.SetProp("alignItems", "center")
	row.SetProp("height", 56.0)

	row.AddChild(textNode(childID(id, "brand"), brand, 18.0, "#38BDF8"))

	meta := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		row.AddChild(item)
		meta = append(meta, map[string]interface{}{
			"id":       item.ID,
			"label":    item.GetStringProp("label", item.GetStringProp("text", "")),
			"path":     item.GetStringProp("path", ""),
			"selected": item.GetProp("selected", false),
		})
	}
	n.SetProp("items", meta)
	n.AddChild(row)
	return n
}

// Table creates a canonical Table. Header and body rows are also materialised
// as Text children so HTML and software backends have something to paint.
func Table(id string, columns []string, rows [][]string) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Table")
	n.SetProp("columns", columns)
	n.SetProp("rows", rows)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 4.0)

	if len(columns) > 0 {
		header := engine.NewWidgetNode(childID(id, "header"), "Row")
		header.SetProp("spacing", 8.0)
		header.SetProp("height", 28.0)
		for index, column := range columns {
			header.AddChild(textNode(fmt.Sprintf("%s-head-%d", childID(id, "header"), index), column, 13.0, "#94A3B8"))
		}
		body.AddChild(header)
	}
	for rowIndex, row := range rows {
		rowNode := engine.NewWidgetNode(fmt.Sprintf("%s-row-%d", childID(id, "body"), rowIndex), "Row")
		rowNode.SetProp("spacing", 8.0)
		rowNode.SetProp("height", 26.0)
		for columnIndex, cell := range row {
			rowNode.AddChild(textNode(fmt.Sprintf("%s-cell-%d-%d", childID(id, "body"), rowIndex, columnIndex), cell, 13.0, "#E2E8F0"))
		}
		body.AddChild(rowNode)
	}
	n.AddChild(body)
	return n
}

// DataGrid creates a canonical DataGrid. Columns and rows are stored as
// JSON-safe props in addition to rendered child rows.
func DataGrid(id string, columns []TableColumn, rows []map[string]string) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "DataGrid")
	n.SetProp("columns", columns)
	n.SetProp("rows", rows)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 4.0)
	if len(columns) > 0 {
		header := engine.NewWidgetNode(childID(id, "header"), "Row")
		header.SetProp("spacing", 8.0)
		header.SetProp("height", 28.0)
		for index, column := range columns {
			header.AddChild(textNode(fmt.Sprintf("%s-head-%d", childID(id, "header"), index), column.Title, 13.0, "#94A3B8"))
		}
		body.AddChild(header)
	}
	for rowIndex, row := range rows {
		rowNode := engine.NewWidgetNode(fmt.Sprintf("%s-row-%d", childID(id, "body"), rowIndex), "Row")
		rowNode.SetProp("spacing", 8.0)
		rowNode.SetProp("height", 26.0)
		for columnIndex, column := range columns {
			rowNode.AddChild(textNode(fmt.Sprintf("%s-cell-%d-%d", childID(id, "body"), rowIndex, columnIndex), row[column.Key], 13.0, "#E2E8F0"))
		}
		body.AddChild(rowNode)
	}
	n.AddChild(body)
	return n
}

// FormField creates a canonical FormField consisting of a label and an Input.
func FormField(id, label, name, placeholder, value string, onChange engine.EventHandler) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "FormField")
	n.SetProp("label", label)
	n.SetProp("name", name)
	n.SetProp("placeholder", placeholder)
	n.SetProp("value", value)
	n.SetProp("height", 64.0)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 2.0)
	body.AddChild(textNode(childID(id, "label"), label, 12.0, "#94A3B8"))
	input := Input(childID(id, "input"), label, placeholder, value, "text", onChange)
	body.AddChild(input)
	n.AddChild(body)
	return n
}

// Form creates a canonical Form with fields and a submit Button.
func Form(id, title, submitLabel string, onSubmit engine.EventHandler, fields ...*engine.WidgetNode) *engine.WidgetNode {
	if submitLabel == "" {
		submitLabel = "Submit"
	}
	n := engine.NewWidgetNode(id, "Form")
	n.SetProp("title", title)
	n.SetProp("submitLabel", submitLabel)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 8.0)
	if title != "" {
		heading := textNode(childID(id, "title"), title, 18.0, "#E2E8F0")
		heading.SetProp("bold", true)
		body.AddChild(heading)
	}
	meta := make([]map[string]interface{}, 0, len(fields))
	for _, field := range fields {
		if field == nil {
			continue
		}
		body.AddChild(field)
		meta = append(meta, map[string]interface{}{
			"id":          field.ID,
			"label":       field.GetStringProp("label", ""),
			"name":        field.GetStringProp("name", ""),
			"placeholder": field.GetStringProp("placeholder", ""),
			"value":       field.GetStringProp("value", ""),
		})
	}
	n.SetProp("items", meta)
	body.AddChild(ActionButton(childID(id, "submit"), submitLabel, "primary", onSubmit))
	n.AddChild(body)
	return n
}

// MetricCard creates a canonical MetricCard.
func MetricCard(id, label, value, delta string) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "MetricCard")
	n.SetProp("label", label)
	n.SetProp("value", value)
	n.SetProp("delta", delta)
	n.SetProp("height", 96.0)
	n.SetProp("backgroundColor", "#1E293B")
	n.SetProp("borderRadius", 10.0)
	n.SetProp("padding", 12.0)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 4.0)
	body.AddChild(textNode(childID(id, "label"), label, 12.0, "#94A3B8"))
	body.AddChild(textNode(childID(id, "value"), value, 22.0, "#F8FAFC"))
	if delta != "" {
		body.AddChild(textNode(childID(id, "delta"), delta, 12.0, "#4ADE80"))
	}
	n.AddChild(body)
	return n
}

// Dashboard creates a canonical Dashboard of MetricCards.
func Dashboard(id, title string, metrics ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Dashboard")
	n.SetProp("title", title)
	n.SetProp("height", 220.0)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 12.0)
	if title != "" {
		heading := textNode(childID(id, "title"), title, 18.0, "#E2E8F0")
		heading.SetProp("bold", true)
		body.AddChild(heading)
	}
	row := engine.NewWidgetNode(childID(id, "metrics"), "Row")
	row.SetProp("spacing", 12.0)
	row.SetProp("height", 140.0)
	for _, metric := range metrics {
		if metric == nil {
			continue
		}
		metric.SetProp("flexGrow", 1.0)
		row.AddChild(metric)
	}
	body.AddChild(row)
	n.AddChild(body)
	return n
}

// Modal creates a canonical Modal. Hidden modals carry a zero height so they do
// not reserve layout space while remaining present in the tree for state
// driven show/hide.
func Modal(id, title string, visible bool, onDismiss engine.EventHandler, children ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Modal")
	n.SetProp("title", title)
	n.SetProp("visible", visible)
	if visible {
		n.SetProp("height", 560.0)
	} else {
		n.SetProp("height", 0.0)
	}
	n.SetProp("backgroundColor", "#111827")
	n.SetProp("borderRadius", 14.0)
	n.SetProp("padding", 16.0)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 10.0)
	if title != "" {
		heading := textNode(childID(id, "title"), title, 18.0, "#F8FAFC")
		heading.SetProp("bold", true)
		body.AddChild(heading)
	}
	for _, child := range children {
		body.AddChild(child)
	}
	n.AddChild(body)
	setEventIf(n, "onDismiss", onDismiss)
	return n
}

// SplitPane creates a canonical SplitPane. ratio is the left pane share and is
// clamped to the (0, 1) range.
func SplitPane(id string, ratio float64, left, right *engine.WidgetNode) *engine.WidgetNode {
	if !(ratio > 0 && ratio < 1) {
		ratio = 0.5
	}
	n := engine.NewWidgetNode(id, "SplitPane")
	n.SetProp("ratio", ratio)
	n.SetProp("leftRatio", ratio)
	n.SetProp("rightRatio", 1-ratio)

	row := engine.NewWidgetNode(childID(id, "row"), "Row")
	row.SetProp("spacing", 16.0)
	if left != nil {
		wrapper := engine.NewWidgetNode(childID(id, "left"), "Column")
		wrapper.SetProp("flexGrow", ratio)
		wrapper.AddChild(left)
		row.AddChild(wrapper)
	}
	if right != nil {
		wrapper := engine.NewWidgetNode(childID(id, "right"), "Column")
		wrapper.SetProp("flexGrow", 1-ratio)
		wrapper.AddChild(right)
		row.AddChild(wrapper)
	}
	n.AddChild(row)
	return n
}

func buildProductCard(id, widgetType, name, sku, category string, price int64, currency string, stock int, onClick engine.EventHandler) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, widgetType)
	n.SetProp("name", name)
	n.SetProp("sku", sku)
	n.SetProp("category", category)
	n.SetProp("price", price)
	n.SetProp("currency", currency)
	n.SetProp("stock", stock)
	n.SetProp("priceText", FormatMoney(price, currency))
	n.SetProp("height", 96.0)
	n.SetProp("backgroundColor", "#1E293B")
	n.SetProp("borderRadius", 10.0)
	n.SetProp("padding", 10.0)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 2.0)
	nameText := textNode(childID(id, "name"), name, 15.0, "#F8FAFC")
	nameText.SetProp("bold", true)
	body.AddChild(nameText)
	meta := sku
	if category != "" {
		meta = sku + " • " + category
	}
	body.AddChild(textNode(childID(id, "meta"), meta, 11.0, "#94A3B8"))

	footer := engine.NewWidgetNode(childID(id, "footer"), "Row")
	footer.SetProp("spacing", 8.0)
	footer.SetProp("height", 26.0)
	footer.SetProp("alignItems", "center")
	priceText := textNode(childID(id, "price"), FormatMoney(price, currency), 15.0, "#38BDF8")
	priceText.SetProp("flexGrow", 1.0)
	footer.AddChild(priceText)
	variant := "success"
	if stock <= 0 {
		variant = "danger"
	}
	footer.AddChild(Badge(childID(id, "stock"), fmt.Sprintf("Stock: %d", stock), variant))
	body.AddChild(footer)

	n.AddChild(body)
	setEventIf(n, "onClick", onClick)
	setEventIf(n, "onAdd", onClick)
	return n
}

// ProductCard creates a canonical ProductCard.
func ProductCard(id, name, sku, category string, price int64, currency string, stock int, onClick engine.EventHandler) *engine.WidgetNode {
	return buildProductCard(id, "ProductCard", name, sku, category, price, currency, stock, onClick)
}

// ProductCardUI is the NilLang UI-suffixed spelling of ProductCard.
func ProductCardUI(id, name, sku, category string, price int64, currency string, stock int, onClick engine.EventHandler) *engine.WidgetNode {
	return buildProductCard(id, "ProductCardUI", name, sku, category, price, currency, stock, onClick)
}

// NumberInput creates a canonical stepper NumberInput.
func NumberInput(id, label string, value, min, max, step float64, onChange engine.EventHandler) *engine.WidgetNode {
	if step == 0 {
		step = 1
	}
	n := engine.NewWidgetNode(id, "NumberInput")
	n.SetProp("label", label)
	n.SetProp("value", value)
	n.SetProp("min", min)
	n.SetProp("max", max)
	n.SetProp("step", step)
	n.SetProp("height", 40.0)

	text := fmt.Sprintf("%s: %g", label, value)
	if label == "" {
		text = fmt.Sprintf("%g", value)
	}
	n.AddChild(textNode(childID(id, "value"), text, 14.0, "#E2E8F0"))
	setEventIf(n, "onChange", onChange)
	return n
}

// Badge creates a canonical Badge.
func Badge(id, text, variant string) *engine.WidgetNode {
	if variant == "" {
		variant = "neutral"
	}
	n := engine.NewWidgetNode(id, "Badge")
	n.SetProp("text", text)
	n.SetProp("label", text)
	n.SetProp("variant", variant)
	n.SetProp("height", 22.0)
	n.SetProp("borderRadius", 11.0)

	color := "#38BDF8"
	switch variant {
	case "success":
		color = "#4ADE80"
	case "warning":
		color = "#FACC15"
	case "danger":
		color = "#F87171"
	}
	n.AddChild(textNode(childID(id, "label"), text, 11.0, color))
	return n
}

// TabItem creates a canonical TabItem. onSelect is invoked when the tab header
// is activated.
func TabItem(id, title string, onSelect engine.EventHandler, children ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "TabItem")
	n.SetProp("title", title)
	n.SetProp("label", title)
	n.SetProp("width", 120.0)
	n.SetProp("height", 40.0)
	n.SetProp("selected", false)

	content := engine.NewWidgetNode(childID(id, "content"), "Column")
	content.SetProp("spacing", 4.0)
	content.AddChild(textNode(childID(id, "label"), title, 14.0, "#94A3B8"))
	for _, child := range children {
		content.AddChild(child)
	}
	n.AddChild(content)
	setEventIf(n, "onSelect", onSelect)
	setEventIf(n, "onClick", onSelect)
	return n
}

// Tabs creates a canonical Tabs header. items must be TabItem nodes; selected
// is the canonical tab identifier. The selected item is marked so renderers
// can highlight it.
func Tabs(id, selected string, items ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "Tabs")
	n.SetProp("selected", selected)
	n.SetProp("height", 52.0)

	row := engine.NewWidgetNode(childID(id, "row"), "Row")
	row.SetProp("spacing", 8.0)
	row.SetProp("alignItems", "center")
	row.SetProp("height", 52.0)

	meta := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		isSelected := item.ID == selected
		item.SetProp("selected", isSelected)
		if isSelected {
			item.SetProp("backgroundColor", "#1E293B")
			item.SetProp("color", "#38BDF8")
		}
		row.AddChild(item)
		meta = append(meta, map[string]interface{}{
			"id":       item.ID,
			"title":    item.GetStringProp("title", ""),
			"selected": isSelected,
		})
	}
	n.SetProp("items", meta)
	n.AddChild(row)
	return n
}

// DatePicker creates a canonical DatePicker.
func DatePicker(id, label, value string, onChange engine.EventHandler) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "DatePicker")
	n.SetProp("label", label)
	n.SetProp("value", value)
	n.SetProp("height", 40.0)
	n.SetProp("borderRadius", 8.0)

	text := value
	if label != "" {
		text = label + ": " + value
	}
	n.AddChild(textNode(childID(id, "value"), text, 13.0, "#E2E8F0"))
	setEventIf(n, "onChange", onChange)
	return n
}

// CartLineItem creates a canonical CartLineItem with a remove action.
func CartLineItem(id, productID, name string, qty int, unitPrice, lineTotal int64, currency string, onRemove engine.EventHandler) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "CartLineItem")
	n.SetProp("productID", productID)
	n.SetProp("name", name)
	n.SetProp("qty", qty)
	n.SetProp("quantity", qty)
	n.SetProp("unitPrice", unitPrice)
	n.SetProp("lineTotal", lineTotal)
	n.SetProp("total", lineTotal)
	n.SetProp("currency", currency)
	n.SetProp("height", 52.0)

	row := engine.NewWidgetNode(childID(id, "row"), "Row")
	row.SetProp("spacing", 6.0)
	row.SetProp("alignItems", "center")
	row.SetProp("height", 52.0)

	nameText := textNode(childID(id, "name"), name, 13.0, "#E2E8F0")
	nameText.SetProp("flexGrow", 1.0)
	row.AddChild(nameText)
	qtyText := textNode(childID(id, "qty"), fmt.Sprintf("x%d", qty), 12.0, "#94A3B8")
	qtyText.SetProp("width", 36.0)
	row.AddChild(qtyText)
	totalText := textNode(childID(id, "total"), FormatMoney(lineTotal, currency), 13.0, "#38BDF8")
	totalText.SetProp("width", 92.0)
	row.AddChild(totalText)
	remove := ActionButton(childID(id, "remove"), "Remove", "ghost", onRemove)
	remove.SetProp("width", 68.0)
	remove.SetProp("height", 30.0)
	row.AddChild(remove)
	n.AddChild(row)
	setEventIf(n, "onRemove", onRemove)
	return n
}

// CartPanel creates a canonical CartPanel with lines, totals and a checkout
// Button using the stable id "checkout" when onCheckout is non-nil.
func CartPanel(id string, subtotal, tax, total int64, currency string, onCheckout engine.EventHandler, lines ...*engine.WidgetNode) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "CartPanel")
	n.SetProp("subtotal", subtotal)
	n.SetProp("tax", tax)
	n.SetProp("total", total)
	n.SetProp("currency", currency)
	n.SetProp("itemCount", len(lines))
	n.SetProp("backgroundColor", "#1E293B")
	n.SetProp("borderRadius", 12.0)
	n.SetProp("padding", 12.0)

	items := make([]map[string]interface{}, 0, len(lines))
	for _, line := range lines {
		if line == nil {
			continue
		}
		items = append(items, map[string]interface{}{
			"productID": line.GetStringProp("productID", ""),
			"name":      line.GetStringProp("name", ""),
			"qty":       line.GetProp("qty", 0),
			"lineTotal": line.GetProp("lineTotal", int64(0)),
		})
	}
	n.SetProp("items", items)

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 6.0)
	heading := textNode(childID(id, "title"), "Cart", 16.0, "#F8FAFC")
	heading.SetProp("bold", true)
	body.AddChild(heading)

	if len(items) == 0 {
		body.AddChild(textNode(childID(id, "empty"), "Cart is empty", 13.0, "#64748B"))
	} else {
		for _, line := range lines {
			body.AddChild(line)
		}
	}

	body.AddChild(Divider())
	body.AddChild(textNode(childID(id, "subtotal"), "Subtotal: "+FormatMoney(subtotal, currency), 13.0, "#94A3B8"))
	body.AddChild(textNode(childID(id, "tax"), "Tax: "+FormatMoney(tax, currency), 13.0, "#94A3B8"))
	totalText := textNode(childID(id, "total"), "Total: "+FormatMoney(total, currency), 17.0, "#4ADE80")
	totalText.SetProp("bold", true)
	body.AddChild(totalText)

	if onCheckout != nil {
		body.AddChild(ActionButton("checkout", "Checkout", "primary", onCheckout))
	}
	n.AddChild(body)
	setEventIf(n, "onCheckout", onCheckout)
	return n
}

// ReceiptPreview creates a canonical ReceiptPreview.
func ReceiptPreview(id, storeName, invoice, date, cashier string, lines []string, total int64, currency string) *engine.WidgetNode {
	n := engine.NewWidgetNode(id, "ReceiptPreview")
	n.SetProp("storeName", storeName)
	n.SetProp("invoice", invoice)
	n.SetProp("date", date)
	n.SetProp("cashier", cashier)
	n.SetProp("total", total)
	n.SetProp("currency", currency)
	n.SetProp("backgroundColor", "#FFFFFF")

	body := engine.NewWidgetNode(childID(id, "content"), "Column")
	body.SetProp("spacing", 4.0)
	body.SetProp("padding", 16.0)

	store := textNode(childID(id, "store"), storeName, 16.0, "#111827")
	store.SetProp("bold", true)
	body.AddChild(store)
	body.AddChild(textNode(childID(id, "invoice"), "Invoice: "+invoice, 11.0, "#111827"))
	body.AddChild(textNode(childID(id, "date"), "Date: "+date, 11.0, "#111827"))
	body.AddChild(textNode(childID(id, "cashier"), "Cashier: "+cashier, 11.0, "#111827"))
	body.AddChild(Divider())
	for index, line := range lines {
		body.AddChild(textNode(childID(id, fmt.Sprintf("line-%d", index)), line, 11.0, "#111827"))
	}
	body.AddChild(Divider())
	totalText := textNode(childID(id, "total"), "TOTAL: "+FormatMoney(total, currency), 13.0, "#111827")
	totalText.SetProp("bold", true)
	body.AddChild(totalText)
	n.AddChild(body)
	return n
}
