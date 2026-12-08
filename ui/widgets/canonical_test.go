package widgets

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func findNode(root *engine.WidgetNode, id string) *engine.WidgetNode {
	if root == nil {
		return nil
	}
	if root.ID == id {
		return root
	}
	for _, child := range root.Children {
		if found := findNode(child, id); found != nil {
			return found
		}
	}
	return nil
}

func TestCanonicalWidgetTypes(t *testing.T) {
	types := CanonicalWidgetTypes()
	if len(types) == 0 {
		t.Fatal("CanonicalWidgetTypes returned no types")
	}
	for i := 1; i < len(types); i++ {
		if types[i-1] > types[i] {
			t.Fatalf("types not sorted: %q before %q", types[i-1], types[i])
		}
		if types[i-1] == types[i] {
			t.Fatalf("duplicate type %q", types[i])
		}
	}
	want := []string{
		"Page", "Card", "Navigation", "NavItem", "Table", "DataGrid", "Form",
		"FormField", "MetricCard", "Dashboard", "Button", "Input", "Modal",
		"SplitPane", "ProductCard", "ProductCardUI", "NumberInput", "Badge",
		"Tabs", "TabItem", "DatePicker", "CartLineItem", "CartPanel",
		"ReceiptPreview",
	}
	for _, name := range want {
		if !IsCanonicalType(name) {
			t.Errorf("%q is not canonical", name)
		}
	}
	if IsCanonicalType("UnknownWidget") {
		t.Fatal("UnknownWidget was reported canonical")
	}
}

func TestCanonicalContainerBuilders(t *testing.T) {
	page := Page("page", "Title", Text("body"))
	if page.Type != "Page" || page.GetStringProp("title", "") != "Title" {
		t.Fatalf("Page = %#v", page)
	}
	if len(page.Children) != 1 || page.Children[0].Type != "Column" {
		t.Fatalf("Page should wrap children in a Column")
	}

	card := ContentCard("card", "Card Title", Text("card body"))
	if card.Type != "Card" || card.GetStringProp("title", "") != "Card Title" {
		t.Fatalf("ContentCard = %#v", card)
	}

	nav := Navigation("nav", "Brand", "nav-home",
		NavItem("nav-home", "Home", "/", true, nil),
		NavItem("nav-shop", "Shop", "/shop", false, nil),
	)
	if nav.Type != "Navigation" || nav.GetStringProp("brand", "") != "Brand" {
		t.Fatalf("Navigation = %#v", nav)
	}
	if items, ok := nav.Props["items"].([]map[string]interface{}); !ok || len(items) != 2 {
		t.Fatalf("Navigation items prop = %#v", nav.Props["items"])
	}

	split := SplitPane("split", 0.6, Column(Text("left")), Column(Text("right")))
	if split.Type != "SplitPane" {
		t.Fatalf("SplitPane type = %q", split.Type)
	}
	if ratio := split.GetFloatProp("ratio", 0); ratio != 0.6 {
		t.Fatalf("ratio = %v", ratio)
	}
	if SplitPane("split2", 4, nil, nil).GetFloatProp("ratio", 0) != 0.5 {
		t.Fatal("invalid split ratio was not clamped")
	}

	modal := Modal("modal", "Receipt", false, nil, Text("content"))
	if modal.Type != "Modal" || modal.GetFloatProp("height", -1) != 0 {
		t.Fatalf("hidden modal should have height 0: %#v", modal.Props)
	}
	visible := Modal("modal2", "Receipt", true, nil, Text("content"))
	if visible.GetFloatProp("height", 0) != 560 {
		t.Fatalf("visible modal height = %v", visible.GetFloatProp("height", 0))
	}
}

func TestCanonicalDataAndFormBuilders(t *testing.T) {
	table := Table("table", []string{"Item", "Qty"}, [][]string{{"Tea", "2"}})
	if table.Type != "Table" {
		t.Fatalf("Table type = %q", table.Type)
	}
	if cols, ok := table.Props["columns"].([]string); !ok || len(cols) != 2 {
		t.Fatalf("Table columns = %#v", table.Props["columns"])
	}

	grid := DataGrid("grid", []TableColumn{{Key: "name", Title: "Name"}}, []map[string]string{{"name": "Tea"}})
	if grid.Type != "DataGrid" {
		t.Fatalf("DataGrid type = %q", grid.Type)
	}
	if cols, ok := grid.Props["columns"].([]TableColumn); !ok || len(cols) != 1 {
		t.Fatalf("DataGrid columns = %#v", grid.Props["columns"])
	}

	field := FormField("field", "Name", "name", "Your name", "", nil)
	if field.Type != "FormField" || field.GetStringProp("label", "") != "Name" {
		t.Fatalf("FormField = %#v", field)
	}
	form := Form("form", "Checkout", "Save", nil, field)
	if form.Type != "Form" {
		t.Fatalf("Form type = %q", form.Type)
	}
	if items, ok := form.Props["items"].([]map[string]interface{}); !ok || len(items) != 1 {
		t.Fatalf("Form items = %#v", form.Props["items"])
	}
	if findNode(form, "form-submit") == nil {
		t.Fatal("Form submit button missing")
	}

	metrics := Dashboard("dash", "Today", MetricCard("metric", "Sales", "BDT 1.00", "+5%"))
	if metrics.Type != "Dashboard" {
		t.Fatalf("Dashboard type = %q", metrics.Type)
	}
	if metric := findNode(metrics, "metric"); metric == nil || metric.Type != "MetricCard" {
		t.Fatal("Dashboard metric missing")
	}
}

func TestCanonicalPOSBuilders(t *testing.T) {
	card := ProductCard("product-p1", "Espresso", "ESP-001", "drinks", 35000, "BDT", 40, nil)
	if card.Type != "ProductCard" {
		t.Fatalf("ProductCard type = %q", card.Type)
	}
	if card.GetStringProp("name", "") != "Espresso" || card.GetProp("price", nil) != int64(35000) {
		t.Fatalf("ProductCard props = %#v", card.Props)
	}
	if card.GetStringProp("priceText", "") != "BDT 350.00" {
		t.Fatalf("priceText = %q", card.GetStringProp("priceText", ""))
	}
	if ui := ProductCardUI("product-p2", "Tea", "TEA-001", "drinks", 5000, "BDT", 5, nil); ui.Type != "ProductCardUI" {
		t.Fatalf("ProductCardUI type = %q", ui.Type)
	}

	badge := Badge("badge", "New", "success")
	if badge.Type != "Badge" || badge.GetStringProp("text", "") != "New" {
		t.Fatalf("Badge = %#v", badge)
	}

	number := NumberInput("num", "Qty", 2, 0, 10, 0, nil)
	if number.Type != "NumberInput" || number.GetFloatProp("step", 0) != 1 {
		t.Fatalf("NumberInput step = %v", number.GetFloatProp("step", 0))
	}

	date := DatePicker("date", "When", "2026-01-01", nil)
	if date.Type != "DatePicker" || date.GetStringProp("value", "") != "2026-01-01" {
		t.Fatalf("DatePicker = %#v", date)
	}

	line := CartLineItem("line", "p1", "Espresso", 2, 35000, 70000, "BDT", nil)
	if line.Type != "CartLineItem" || line.GetProp("qty", nil) != 2 {
		t.Fatalf("CartLineItem = %#v", line.Props)
	}
	if line.GetProp("lineTotal", nil) != int64(70000) {
		t.Fatalf("lineTotal = %#v", line.GetProp("lineTotal", nil))
	}

	cart := CartPanel("cart", 70000, 3500, 73500, "BDT", nil, line)
	if cart.Type != "CartPanel" {
		t.Fatalf("CartPanel type = %q", cart.Type)
	}
	if cart.GetProp("total", nil) != int64(73500) {
		t.Fatalf("cart total = %#v", cart.GetProp("total", nil))
	}

	receipt := ReceiptPreview("receipt", "Onuron Mart", "INV-1", "2026-01-01", "Joy", []string{"Tea x1"}, 1050, "BDT")
	if receipt.Type != "ReceiptPreview" || receipt.GetProp("total", nil) != int64(1050) {
		t.Fatalf("ReceiptPreview = %#v", receipt.Props)
	}
	if findNode(receipt, "receipt-line-0") == nil {
		t.Fatal("receipt line missing")
	}
}

func TestCanonicalEventHooks(t *testing.T) {
	clicked := false
	button := ActionButton("btn", "Go", "primary", func(args ...interface{}) { clicked = true })
	if !button.TriggerEvent("onClick") || !clicked {
		t.Fatal("ActionButton onClick did not fire")
	}
	if ActionButton("btn2", "Go", "primary", nil).TriggerEvent("onClick") {
		t.Fatal("nil onClick should be safe")
	}

	changed := ""
	input := Input("input", "Name", "Type", "", "text", func(args ...interface{}) {
		if len(args) > 0 {
			changed, _ = args[0].(string)
		}
	})
	if !input.TriggerEvent("onChange", "abc") || changed != "abc" {
		t.Fatalf("Input onChange = %q", changed)
	}

	selected := false
	navItem := NavItem("nav", "Home", "/", false, func(args ...interface{}) { selected = true })
	if !navItem.TriggerEvent("onSelect") || !selected {
		t.Fatal("NavItem onSelect did not fire")
	}

	dismissed := false
	modal := Modal("modal", "Receipt", true, func(args ...interface{}) { dismissed = true }, Text("content"))
	if !modal.TriggerEvent("onDismiss") || !dismissed {
		t.Fatal("Modal onDismiss did not fire")
	}

	tabSelected := false
	tab := TabItem("tab", "All", func(args ...interface{}) { tabSelected = true })
	if !tab.TriggerEvent("onSelect") || !tabSelected {
		t.Fatal("TabItem onSelect did not fire")
	}

	added := false
	product := ProductCard("product-p1", "Espresso", "ESP-001", "drinks", 35000, "BDT", 40, func(args ...interface{}) { added = true })
	if !product.TriggerEvent("onClick") || !added {
		t.Fatal("ProductCard onClick did not fire")
	}
	added = false
	if !product.TriggerEvent("onAdd") || !added {
		t.Fatal("ProductCard onAdd did not fire")
	}

	removed := false
	line := CartLineItem("line", "p1", "Espresso", 2, 35000, 70000, "BDT", func(args ...interface{}) { removed = true })
	remove := findNode(line, "line-remove")
	if remove == nil || !remove.TriggerEvent("onClick") || !removed {
		t.Fatal("CartLineItem remove did not fire")
	}

	checkedOut := false
	cart := CartPanel("cart", 100, 5, 105, "BDT", func(args ...interface{}) { checkedOut = true }, line)
	checkout := findNode(cart, "checkout")
	if checkout == nil || !checkout.TriggerEvent("onClick") || !checkedOut {
		t.Fatal("CartPanel checkout did not fire")
	}
}

func TestNilEventHandlersAreSafe(t *testing.T) {
	checks := []struct {
		name  string
		node  *engine.WidgetNode
		event string
	}{
		{"ActionButton", ActionButton("b", "Go", "primary", nil), "onClick"},
		{"Input", Input("i", "L", "P", "", "text", nil), "onChange"},
		{"NavItem", NavItem("n", "Home", "/", false, nil), "onSelect"},
		{"Modal", Modal("m", "Title", true, nil), "onDismiss"},
		{"ProductCard", ProductCard("p", "Name", "SKU", "cat", 100, "BDT", 1, nil), "onAdd"},
		{"CartLineItem", CartLineItem("l", "p", "Name", 1, 100, 100, "BDT", nil), "onRemove"},
		{"NumberInput", NumberInput("num", "Qty", 1, 0, 2, 1, nil), "onChange"},
		{"DatePicker", DatePicker("d", "When", "2026-01-01", nil), "onChange"},
	}
	for _, check := range checks {
		if check.node.TriggerEvent(check.event) {
			t.Errorf("%s fired a nil %s handler", check.name, check.event)
		}
	}
}

func TestValidateTreeClean(t *testing.T) {
	if issues := ValidateTree(paritySample()); len(issues) != 0 {
		t.Fatalf("clean sample produced issues: %#v", issues)
	}
}

func TestValidateTreeUnknownType(t *testing.T) {
	root := engine.NewWidgetNode("root", "Mystery")
	issues := ValidateTree(root)
	if len(issues) != 1 {
		t.Fatalf("issues = %#v", issues)
	}
	if issues[0].NodeID != "root" || issues[0].Type != "Mystery" {
		t.Fatalf("issue identity = %#v", issues[0])
	}
	if !strings.Contains(issues[0].Message, "unknown widget type") {
		t.Fatalf("message = %q", issues[0].Message)
	}
}

func TestValidateTreeDuplicateIDs(t *testing.T) {
	root := Column()
	root.ID = "root"
	first := Text("a")
	first.ID = "dup"
	second := Text("b")
	second.ID = "dup"
	root.AddChild(first)
	root.AddChild(second)

	issues := ValidateTree(root)
	if len(issues) != 1 {
		t.Fatalf("issues = %#v", issues)
	}
	if issues[0].NodeID != "dup" || !strings.Contains(issues[0].Message, "duplicate") {
		t.Fatalf("duplicate issue = %#v", issues[0])
	}
}

func TestValidateTreeMissingRequiredProps(t *testing.T) {
	for widgetType, props := range requiredProps {
		node := engine.NewWidgetNode("n", widgetType)
		issues := ValidateTree(node)
		if len(issues) < len(props) {
			t.Errorf("%s: issues = %#v, want at least %d", widgetType, issues, len(props))
			continue
		}
		for _, prop := range props {
			found := false
			for _, issue := range issues {
				if strings.Contains(issue.Message, `"`+prop+`"`) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: no issue mentions missing prop %q: %#v", widgetType, prop, issues)
			}
		}
	}
}

func TestValidateTreeNilAndCycleSafe(t *testing.T) {
	if issues := ValidateTree(nil); len(issues) != 0 {
		t.Fatalf("nil root issues = %#v", issues)
	}

	root := Column()
	root.ID = "cycle-root"
	root.AddChild(nil)
	child := Text("child")
	root.AddChild(child)
	child.AddChild(root)
	child.Children = append(child.Children, child)

	issues := ValidateTree(root)
	if len(issues) != 0 {
		t.Fatalf("cycle tree should validate cleanly: %#v", issues)
	}
}

func TestParitySampleJSONDeterministic(t *testing.T) {
	first, err := json.Marshal(paritySample())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	second, err := json.Marshal(paritySample())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("parity sample JSON is not deterministic across builds")
	}
	again, err := json.Marshal(paritySample())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(first) != string(again) {
		t.Fatal("parity sample JSON is not deterministic on repeat")
	}
}

func paritySample() *engine.WidgetNode {
	nav := Navigation("nav", "Brand", "nav-home",
		NavItem("nav-home", "Home", "/", true, nil),
		NavItem("nav-shop", "Shop", "/shop", false, nil),
	)
	tabs := Tabs("tabs", "tab-a",
		TabItem("tab-a", "A", nil, Text("tab-content")),
		TabItem("tab-b", "B", nil),
	)
	card := ContentCard("card", "Card Title", Text("card-body-text"), Badge("badge", "New", "success"))
	split := SplitPane("split", 0.6, Column(Text("left")), Column(Text("right")))
	cartLine := CartLineItem("line", "p1", "Espresso", 2, 500, 1000, "BDT", nil)
	cart := CartPanel("cart", 1000, 50, 1050, "BDT", nil, cartLine)
	receipt := ReceiptPreview("receipt", "Onuron Mart", "INV-1", "2026-01-01", "Joy", []string{"Espresso x1"}, 1050, "BDT")
	modal := Modal("modal", "Receipt", true, nil, receipt)
	form := Form("form", "Checkout", "Save", nil,
		FormField("field-name", "Name", "name", "Your name", "", nil),
	)
	dashboard := Dashboard("dash", "Today", MetricCard("metric", "Sales", "BDT 1.00", "+5%"))
	table := Table("table", []string{"Item", "Qty"}, [][]string{{"Tea", "2"}})
	grid := DataGrid("grid", []TableColumn{{Key: "name", Title: "Name"}}, []map[string]string{{"name": "Tea"}})

	return Page("page", "Parity",
		nav,
		card,
		Text("hello"),
		ActionButton("button", "Go", "primary", nil),
		Input("input", "Name", "Type here", "", "text", nil),
		NumberInput("number", "Qty", 2, 0, 10, 1, nil),
		DatePicker("date", "When", "2026-01-01", nil),
		tabs,
		form,
		dashboard,
		table,
		grid,
		split,
		cart,
		modal,
		Image("img.png", 10, 10),
		Divider(),
		Spacer(),
		Switch(true, nil),
		TextInput("placeholder", nil),
		Row(Text("row-text")),
		Column(Text("column-text")),
	)
}
