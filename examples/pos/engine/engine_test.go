package engineapp

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/widgets"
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

func collectTypes(root *engine.WidgetNode) map[string]int {
	types := make(map[string]int)
	var walk func(*engine.WidgetNode)
	walk = func(node *engine.WidgetNode) {
		if node == nil {
			return
		}
		types[node.Type]++
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)
	return types
}

func TestInitialTreeValidatesAndContainsCanonicalTypes(t *testing.T) {
	tree := Build(NewState())
	if issues := widgets.ValidateTree(tree); len(issues) != 0 {
		t.Fatalf("initial tree issues: %#v", issues)
	}

	types := collectTypes(tree)
	want := []string{
		"Page", "Navigation", "NavItem", "Tabs", "TabItem", "Input",
		"SplitPane", "ProductCard", "Badge", "CartPanel", "Button",
		"ReceiptPreview", "Modal",
	}
	for _, name := range want {
		if types[name] == 0 {
			t.Errorf("initial tree missing widget type %q", name)
		}
	}
	for name := range types {
		if !widgets.IsCanonicalType(name) {
			t.Errorf("tree contains non-canonical type %q", name)
		}
	}

	withLine := Build(AddToCart(NewState(), "p1", 1))
	if collectTypes(withLine)["CartLineItem"] == 0 {
		t.Fatal("tree with a cart item is missing CartLineItem")
	}
	if issues := widgets.ValidateTree(withLine); len(issues) != 0 {
		t.Fatalf("tree with a cart item has issues: %#v", issues)
	}
}

func TestLayoutProducesPositiveRootBounds(t *testing.T) {
	tree, layoutErr, html := Render(NewState(), 1080, 1920)
	if layoutErr != nil {
		t.Fatalf("layout error: %v", layoutErr)
	}
	if tree == nil {
		t.Fatal("Render returned a nil tree")
	}
	if tree.Bounds.Width != 1080 || tree.Bounds.Height != 1920 {
		t.Fatalf("root bounds = %#v", tree.Bounds)
	}
	if tree.Bounds.Width <= 0 || tree.Bounds.Height <= 0 {
		t.Fatalf("root bounds are not positive: %#v", tree.Bounds)
	}
	if html == "" {
		t.Fatal("Render returned empty HTML")
	}
	if !strings.Contains(html, "Onuron POS") {
		t.Fatal("HTML does not contain the page title")
	}
	if !strings.Contains(html, `type="search"`) {
		t.Fatalf("HTML does not contain the search input: %s", html)
	}
	if !strings.Contains(html, "Stock: 40") {
		t.Fatalf("HTML does not contain a stock badge: %s", html)
	}
}

func TestHTMLContainsProductsAndEscapesQuery(t *testing.T) {
	_, _, html := Render(NewState(), 1080, 1920)
	for _, name := range []string{"Espresso", "Mango Juice", "Chicken Sandwich"} {
		if !strings.Contains(html, name) {
			t.Errorf("HTML does not contain product %q", name)
		}
	}

	injection := `<script>alert("x")</script>`
	_, _, escaped := Render(SetQuery(NewState(), injection), 1080, 1920)
	if !strings.Contains(escaped, "&lt;script&gt;") {
		t.Fatalf("query text was not HTML-escaped: %s", escaped)
	}
	if strings.Contains(escaped, injection) {
		t.Fatal("raw injection string leaked into HTML")
	}
}

func TestCartTotalsAndItemCount(t *testing.T) {
	state := NewState()
	state = AddToCart(state, "p1", 2)
	if got := Subtotal(state); got != 70000 {
		t.Fatalf("subtotal = %d, want 70000", got)
	}
	if got := Tax(state); got != 3500 {
		t.Fatalf("tax = %d, want 3500", got)
	}
	if got := Total(state); got != 73500 {
		t.Fatalf("total = %d, want 73500", got)
	}
	if got := ItemCount(state); got != 2 {
		t.Fatalf("item count = %d, want 2", got)
	}
	if got := LineCount(state); got != 1 {
		t.Fatalf("line count = %d, want 1", got)
	}

	state = AddToCart(state, "p1", 1)
	if got := ItemCount(state); got != 3 {
		t.Fatalf("item count after add = %d, want 3", got)
	}
	if got := Subtotal(state); got != 105000 {
		t.Fatalf("subtotal after add = %d, want 105000", got)
	}

	state = RemoveFromCart(state, "p1")
	if Subtotal(state) != 0 || Tax(state) != 0 || Total(state) != 0 {
		t.Fatalf("totals after remove = subtotal:%d tax:%d total:%d", Subtotal(state), Tax(state), Total(state))
	}
	if LineCount(state) != 0 || ItemCount(state) != 0 {
		t.Fatalf("cart not empty after remove: lines=%d items=%d", LineCount(state), ItemCount(state))
	}
}

func TestEventHandlersMutateState(t *testing.T) {
	state := NewState()
	tree := BuildWithState(&state, nil)

	product := findNode(tree, "product-p1")
	if product == nil {
		t.Fatal("product-p1 node missing")
	}
	if !product.TriggerEvent("onClick") {
		t.Fatal("product onClick did not fire")
	}
	if len(state.Cart) != 1 || state.Cart[0].Qty != 1 {
		t.Fatalf("cart after add = %#v", state.Cart)
	}

	tree = BuildWithState(&state, nil)
	remove := findNode(tree, "cart-line-p1-remove")
	if remove == nil {
		t.Fatal("cart line remove button missing")
	}
	if !remove.TriggerEvent("onClick") {
		t.Fatal("remove onClick did not fire")
	}
	if len(state.Cart) != 0 {
		t.Fatalf("cart after remove = %#v", state.Cart)
	}

	tab := findNode(tree, "tab-drinks")
	if tab == nil || !tab.TriggerEvent("onClick") {
		t.Fatal("tab onClick did not fire")
	}
	if state.SelectedTab != TabDrinks {
		t.Fatalf("selected tab = %d, want %d", state.SelectedTab, TabDrinks)
	}

	input := findNode(tree, "search-input")
	if input == nil || !input.TriggerEvent("onChange", "mango") {
		t.Fatal("input onChange did not fire")
	}
	if state.Query != "mango" {
		t.Fatalf("query = %q", state.Query)
	}

	checkout := findNode(tree, "checkout")
	if checkout == nil || !checkout.TriggerEvent("onClick") {
		t.Fatal("checkout onClick did not fire")
	}
	if !state.ShowReceipt {
		t.Fatal("checkout did not show the receipt")
	}

	tree = BuildWithState(&state, nil)
	modal := findNode(tree, "receipt-modal")
	if modal == nil {
		t.Fatal("receipt modal missing")
	}
	if modal.GetFloatProp("height", 0) != 560 {
		t.Fatalf("visible modal height = %v", modal.GetFloatProp("height", 0))
	}
	if !modal.TriggerEvent("onDismiss") || state.ShowReceipt {
		t.Fatal("modal onDismiss did not hide the receipt")
	}
}

func TestRenderingIsDeterministic(t *testing.T) {
	state := AddToCart(AddToCart(NewState(), "p1", 2), "p3", 1)

	_, _, firstHTML := Render(state, 1080, 1920)
	_, _, secondHTML := Render(state, 1080, 1920)
	if firstHTML != secondHTML {
		t.Fatal("HTML output is not deterministic")
	}

	firstFrame, err := RenderSoftware(state, 360, 640)
	if err != nil {
		t.Fatalf("first software frame: %v", err)
	}
	secondFrame, err := RenderSoftware(state, 360, 640)
	if err != nil {
		t.Fatalf("second software frame: %v", err)
	}
	var firstPNG, secondPNG bytes.Buffer
	if err := png.Encode(&firstPNG, firstFrame.Image); err != nil {
		t.Fatalf("encode first frame: %v", err)
	}
	if err := png.Encode(&secondPNG, secondFrame.Image); err != nil {
		t.Fatalf("encode second frame: %v", err)
	}
	if !bytes.Equal(firstPNG.Bytes(), secondPNG.Bytes()) {
		t.Fatal("software frames are not byte-identical")
	}
}

func TestSoftwareRendererFrameIsNonEmpty(t *testing.T) {
	frame, err := RenderSoftware(NewState(), 360, 640)
	if err != nil {
		t.Fatalf("RenderSoftware: %v", err)
	}
	if frame == nil || frame.Image == nil {
		t.Fatal("software renderer returned no frame")
	}
	if frame.Width != 360 || frame.Height != 640 {
		t.Fatalf("frame dimensions = %dx%d", frame.Width, frame.Height)
	}
	if frame.DrawCalls == 0 {
		t.Fatal("frame has no draw calls")
	}

	opaque := 0
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			if frame.Image.RGBAAt(x, y).A == 255 {
				opaque++
			}
		}
	}
	if opaque == 0 {
		t.Fatal("frame has no opaque pixels")
	}
}
