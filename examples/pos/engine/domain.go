// Package engineapp is the reference POS application rendered end-to-end by
// Alap's own ui/engine, ui/layout and ui/render pipeline.
//
// The domain uses integer minor units for money: no floating point arithmetic
// is performed on monetary values.
package engineapp

import "strings"

// Product is a sellable catalog item.
type Product struct {
	ID       string
	Name     string
	SKU      string
	Price    int64 // minor units (paisa/cents)
	Stock    int
	Category string
}

// CartLine is one product line in the cart.
type CartLine struct {
	ProductID string
	Name      string
	Qty       int
	UnitPrice int64 // minor units
	LineTotal int64 // minor units
}

// State is the complete POS application state.
type State struct {
	Products           []Product
	Cart               []CartLine
	Query              string
	SelectedTab        int
	TaxRateBasisPoints int
	ShowReceipt        bool
}

// Category tabs, in display order.
const (
	TabAll = iota
	TabDrinks
	TabSnacks
	TabCount
)

// tabIDs maps SelectedTab to the stable tab widget identifier.
var tabIDs = []string{"tab-all", "tab-drinks", "tab-snacks"}

// TabID returns the stable widget id for a tab index.
func TabID(index int) string {
	if index < 0 || index >= len(tabIDs) {
		return tabIDs[0]
	}
	return tabIDs[index]
}

// NewState returns the deterministic sample POS catalog with an empty cart.
func NewState() State {
	return State{
		Products: []Product{
			{ID: "p1", Name: "Espresso", SKU: "ESP-001", Price: 35000, Stock: 40, Category: "drinks"},
			{ID: "p2", Name: "Mango Juice", SKU: "MNJ-002", Price: 12000, Stock: 25, Category: "drinks"},
			{ID: "p3", Name: "Chicken Sandwich", SKU: "CKS-003", Price: 25000, Stock: 12, Category: "snacks"},
			{ID: "p4", Name: "Masala Chai", SKU: "CHA-004", Price: 9000, Stock: 50, Category: "drinks"},
			{ID: "p5", Name: "Samosa", SKU: "SMS-005", Price: 6000, Stock: 60, Category: "snacks"},
			{ID: "p6", Name: "Mineral Water", SKU: "WTR-006", Price: 5000, Stock: 100, Category: "drinks"},
		},
		Cart:               []CartLine{},
		Query:              "",
		SelectedTab:        TabAll,
		TaxRateBasisPoints: 500, // 5.00%
	}
}

func findProduct(state State, productID string) (Product, bool) {
	for _, product := range state.Products {
		if product.ID == productID {
			return product, true
		}
	}
	return Product{}, false
}

// AddToCart adds qty units of productID, clamping to available stock. Unknown
// products and non-positive quantities leave the state unchanged.
func AddToCart(state State, productID string, qty int) State {
	if qty <= 0 {
		return state
	}
	product, ok := findProduct(state, productID)
	if !ok {
		return state
	}

	next := state.clone()
	for index := range next.Cart {
		line := &next.Cart[index]
		if line.ProductID != productID {
			continue
		}
		totalQty := line.Qty + qty
		if totalQty > product.Stock {
			totalQty = product.Stock
		}
		line.Qty = totalQty
		line.UnitPrice = product.Price
		line.LineTotal = int64(totalQty) * product.Price
		return next
	}

	if product.Stock <= 0 {
		return state
	}
	if qty > product.Stock {
		qty = product.Stock
	}
	next.Cart = append(next.Cart, CartLine{
		ProductID: productID,
		Name:      product.Name,
		Qty:       qty,
		UnitPrice: product.Price,
		LineTotal: int64(qty) * product.Price,
	})
	return next
}

// RemoveFromCart removes the whole line for productID.
func RemoveFromCart(state State, productID string) State {
	next := state.clone()
	filtered := next.Cart[:0]
	for _, line := range next.Cart {
		if line.ProductID == productID {
			continue
		}
		filtered = append(filtered, line)
	}
	next.Cart = filtered
	return next
}

// SetQuery updates the case-insensitive product search query.
func SetQuery(state State, query string) State {
	next := state.clone()
	next.Query = query
	return next
}

// SetSelectedTab selects a category tab, clamping to a valid index.
func SetSelectedTab(state State, index int) State {
	if index < 0 {
		index = 0
	}
	if index >= TabCount {
		index = TabCount - 1
	}
	next := state.clone()
	next.SelectedTab = index
	return next
}

// Subtotal returns the sum of all line totals in minor units.
func Subtotal(state State) int64 {
	var total int64
	for _, line := range state.Cart {
		total += line.LineTotal
	}
	return total
}

// Tax returns the rounded tax in minor units using the basis-point rate.
func Tax(state State) int64 {
	subtotal := Subtotal(state)
	if subtotal <= 0 || state.TaxRateBasisPoints <= 0 {
		return 0
	}
	return (subtotal*int64(state.TaxRateBasisPoints) + 5000) / 10000
}

// Total returns subtotal + tax in minor units.
func Total(state State) int64 {
	return Subtotal(state) + Tax(state)
}

// ItemCount returns the total number of units in the cart.
func ItemCount(state State) int {
	count := 0
	for _, line := range state.Cart {
		count += line.Qty
	}
	return count
}

// LineCount returns the number of distinct cart lines.
func LineCount(state State) int {
	return len(state.Cart)
}

// FilteredProducts applies the selected category tab and search query.
func FilteredProducts(state State) []Product {
	query := strings.ToLower(strings.TrimSpace(state.Query))
	out := make([]Product, 0, len(state.Products))
	for _, product := range state.Products {
		if state.SelectedTab == TabDrinks && product.Category != "drinks" {
			continue
		}
		if state.SelectedTab == TabSnacks && product.Category != "snacks" {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(product.Name + " " + product.SKU)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out = append(out, product)
	}
	return out
}

// clone copies the product and cart slices so reducers never alias caller
// state.
func (state State) clone() State {
	next := state
	next.Products = append([]Product(nil), state.Products...)
	next.Cart = append([]CartLine(nil), state.Cart...)
	return next
}
