package engineapp

import (
	"fmt"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	"github.com/joysriramsarkar/alap-framework/ui/layout"
	"github.com/joysriramsarkar/alap-framework/ui/render"
	"github.com/joysriramsarkar/alap-framework/ui/widgets"
)

const (
	currency   = "BDT"
	storeName  = "Onuron Mart"
	invoiceNo  = "INV-0001"
	receiptDay = "2026-12-08"
	cashier    = "Joy"
)

// Build composes the reference POS tree. Event handlers mutate a heap-local
// copy of state; use BuildWithState when the caller needs to observe mutations.
func Build(state State) *engine.WidgetNode {
	local := state
	return BuildWithState(&local, nil)
}

// BuildWithState composes the POS tree and wires every interactive hook to
// state. onChange, when non-nil, is invoked after each successful mutation.
func BuildWithState(state *State, onChange func(State)) *engine.WidgetNode {
	if state == nil {
		local := NewState()
		state = &local
	}

	mutate := func(reducer func(State) State) {
		next := reducer(*state)
		*state = next
		if onChange != nil {
			onChange(next)
		}
	}

	// Header navigation.
	nav := widgets.Navigation("pos-nav", "Onuron POS", "nav-pos",
		widgets.NavItem("nav-pos", "POS", "/pos", true, nil),
		widgets.NavItem("nav-inventory", "Inventory", "/inventory", false, nil),
	)

	// Search input plus a visible summary node so plain HTML exports retain the
	// query text (escaped by the renderer).
	searchRow := engine.NewWidgetNode("search-row", "Row")
	searchRow.SetProp("height", 48.0)
	searchRow.SetProp("spacing", 12.0)
	searchRow.SetProp("alignItems", "center")
	searchInput := widgets.Input("search-input", "Search", "Search products...", state.Query, "search", func(args ...interface{}) {
		mutate(func(current State) State { return SetQuery(current, eventString(args...)) })
	})
	searchInput.SetProp("width", 420.0)
	searchRow.AddChild(searchInput)

	summary := "Search: all products"
	if strings.TrimSpace(state.Query) != "" {
		summary = "Search: " + state.Query
	}
	summaryNode := widgets.Text(summary)
	summaryNode.ID = "search-summary"
	summaryNode.SetProp("fontSize", 12.0)
	summaryNode.SetProp("color", "#94A3B8")
	searchRow.AddChild(summaryNode)

	// Category tabs.
	tabItems := make([]*engine.WidgetNode, 0, TabCount)
	for index := 0; index < TabCount; index++ {
		tabIndex := index
		tabItems = append(tabItems, widgets.TabItem(TabID(index), tabTitle(index), func(args ...interface{}) {
			mutate(func(current State) State { return SetSelectedTab(current, tabIndex) })
		}))
	}
	tabs := widgets.Tabs("category-tabs", TabID(state.SelectedTab), tabItems...)

	// Product grid.
	grid := engine.NewWidgetNode("product-grid", "Column")
	grid.SetProp("spacing", 8.0)
	grid.SetProp("padding", 4.0)
	gridTitle := widgets.Text(tabTitle(state.SelectedTab) + " products")
	gridTitle.ID = "product-grid-title"
	gridTitle.SetProp("fontSize", 16.0)
	gridTitle.SetProp("color", "#E2E8F0")
	grid.AddChild(gridTitle)

	products := FilteredProducts(*state)
	if len(products) == 0 {
		empty := widgets.Text("No products match the current filter.")
		empty.ID = "product-grid-empty"
		empty.SetProp("fontSize", 13.0)
		empty.SetProp("color", "#64748B")
		grid.AddChild(empty)
	}
	for _, product := range products {
		productID := product.ID
		card := widgets.ProductCard("product-"+product.ID, product.Name, product.SKU, product.Category, product.Price, currency, product.Stock, func(args ...interface{}) {
			mutate(func(current State) State { return AddToCart(current, productID, 1) })
		})
		grid.AddChild(card)
	}

	// Cart panel.
	lines := make([]*engine.WidgetNode, 0, len(state.Cart))
	for _, line := range state.Cart {
		productID := line.ProductID
		lineNode := widgets.CartLineItem(
			"cart-line-"+line.ProductID,
			line.ProductID,
			line.Name,
			line.Qty,
			line.UnitPrice,
			line.LineTotal,
			currency,
			func(args ...interface{}) {
				mutate(func(current State) State { return RemoveFromCart(current, productID) })
			},
		)
		lines = append(lines, lineNode)
	}
	cart := widgets.CartPanel("cart-panel", Subtotal(*state), Tax(*state), Total(*state), currency, func(args ...interface{}) {
		mutate(func(current State) State {
			next := current.clone()
			next.ShowReceipt = true
			return next
		})
	}, lines...)
	cart.SetProp("flexGrow", 1.0)

	cartColumn := engine.NewWidgetNode("cart-column", "Column")
	cartColumn.SetProp("spacing", 8.0)
	cartColumn.AddChild(cart)

	split := widgets.SplitPane("pos-split", 0.62, grid, cartColumn)
	split.SetProp("flexGrow", 1.0)

	// Receipt modal.
	receiptLines := make([]string, 0, len(state.Cart))
	for _, line := range state.Cart {
		receiptLines = append(receiptLines, fmt.Sprintf("%s x%d  %s", line.Name, line.Qty, widgets.FormatMoney(line.LineTotal, currency)))
	}
	receipt := widgets.ReceiptPreview("receipt-preview", storeName, invoiceNo, receiptDay, cashier, receiptLines, Total(*state), currency)
	modal := widgets.Modal("receipt-modal", "Receipt Preview", state.ShowReceipt, func(args ...interface{}) {
		mutate(func(current State) State {
			next := current.clone()
			next.ShowReceipt = false
			return next
		})
	}, receipt)

	page := widgets.Page("pos-page", "Onuron POS", nav, searchRow, tabs, split, modal)
	return page
}

// Render lays out and returns the tree, any layout error and the escaped HTML
// projection.
func Render(state State, width, height float64) (tree *engine.WidgetNode, layoutErr error, html string) {
	tree = Build(state)
	layout.ComputeLayout(tree, layout.LayoutContext{
		ViewportWidth:  width,
		ViewportHeight: height,
		Scale:          1,
	})
	return tree, nil, render.RenderHTML(tree)
}

// RenderSoftware lays out the tree and paints it with the software renderer.
func RenderSoftware(state State, width, height int) (*render.Frame, error) {
	tree := Build(state)
	layout.ComputeLayout(tree, layout.LayoutContext{
		ViewportWidth:  float64(width),
		ViewportHeight: float64(height),
		Scale:          1,
	})

	renderer := render.NewSoftwareRenderer()
	if err := renderer.BeginFrame(width, height); err != nil {
		return nil, err
	}
	if err := render.PaintTree(renderer, tree, render.PaintOptions{}); err != nil {
		_, _ = renderer.EndFrame()
		return nil, err
	}
	return renderer.EndFrame()
}

func tabTitle(index int) string {
	switch index {
	case TabDrinks:
		return "Drinks"
	case TabSnacks:
		return "Snacks"
	default:
		return "All"
	}
}

func eventString(args ...interface{}) string {
	for _, arg := range args {
		if value, ok := arg.(string); ok {
			return value
		}
	}
	return ""
}
