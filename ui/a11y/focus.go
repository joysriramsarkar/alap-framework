package a11y

import (
	"sort"
	"sync"
)

// FocusOption configures a FocusManager.
type FocusOption func(*FocusManager)

// WithWrap enables or disables wrap-around traversal. When enabled, Next from
// the last focusable node moves to the first and Previous from the first moves
// to the last.
func WithWrap(wrap bool) FocusOption {
	return func(f *FocusManager) {
		f.wrap = wrap
	}
}

// FocusManager tracks sequential keyboard focus over a semantic accessibility
// tree. It is backend independent: platform bridges are expected to call Next,
// Previous, First, Last, and Focus in response to their own key events and then
// move the native focus ring to the returned node.
//
// The traversal order is deterministic:
//
//  1. Nodes with an explicit focusOrder are visited first, ascending by
//     focusOrder. Ties and equal values keep depth-first document order.
//  2. Nodes with an explicit positive tabIndex follow, ascending by tabIndex.
//  3. All remaining focusable nodes keep depth-first document order.
//
// Disabled, hidden, presentation-role (RoleNone), and non-focusable nodes are
// skipped. Explicit negative tabIndex or focusOrder values also exclude a node.
//
// FocusManager is safe for concurrent use.
type FocusManager struct {
	mu      sync.Mutex
	order   []*Node
	byID    map[string]int
	current int
	wrap    bool
}

// NewFocusManager builds a focus manager from an accessibility tree.
//
// A nil root produces an empty manager whose Next, Previous, First, Last,
// Focus, and Blur methods are all safe no-ops. Options are applied before the
// tree is walked; today the only option controls wrap-around, which does not
// affect order.
func NewFocusManager(root *Node, opts ...FocusOption) *FocusManager {
	manager := &FocusManager{
		byID:    make(map[string]int),
		current: -1,
	}
	for _, option := range opts {
		if option != nil {
			option(manager)
		}
	}

	type candidate struct {
		node  *Node
		doc   int
		group int
		value int
	}
	var candidates []candidate
	doc := 0
	visited := make(map[*Node]bool)
	var walk func(*Node)
	walk = func(node *Node) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		if sequentialFocusable(node) {
			group, value := 2, 0
			if node.HasFocusOrder {
				group, value = 0, node.FocusOrder
			} else if node.HasTabIndex && node.TabIndex > 0 {
				group, value = 1, node.TabIndex
			}
			candidates = append(candidates, candidate{
				node:  node,
				doc:   doc,
				group: group,
				value: value,
			})
		}
		doc++
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].group != candidates[j].group {
			return candidates[i].group < candidates[j].group
		}
		if candidates[i].value != candidates[j].value {
			return candidates[i].value < candidates[j].value
		}
		return candidates[i].doc < candidates[j].doc
	})

	manager.order = make([]*Node, 0, len(candidates))
	for index, item := range candidates {
		manager.order = append(manager.order, item.node)
		if item.node.ID != "" {
			if _, exists := manager.byID[item.node.ID]; !exists {
				// Duplicate IDs are a validation error; sequential focus keeps
				// the first occurrence so traversal remains deterministic.
				manager.byID[item.node.ID] = index
			}
		}
	}
	return manager
}

// sequentialFocusable reports whether a node participates in tab traversal.
func sequentialFocusable(node *Node) bool {
	if node == nil || !node.Focusable || node.Disabled || node.Hidden || node.Role == RoleNone {
		return false
	}
	if node.HasTabIndex && node.TabIndex < 0 {
		return false
	}
	if node.HasFocusOrder && node.FocusOrder < 0 {
		return false
	}
	return true
}

// Len returns the number of nodes in the sequential focus order.
func (f *FocusManager) Len() int {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.order)
}

// Focusables returns the node IDs in sequential focus order. The returned slice
// is a copy and can be mutated by the caller.
func (f *FocusManager) Focusables() []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, len(f.order))
	for index, node := range f.order {
		ids[index] = node.ID
	}
	return ids
}

// Focused returns the ID of the currently focused node, or "" when no node is
// focused.
func (f *FocusManager) Focused() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.focusedLocked()
}

// FocusedNode returns the currently focused semantic node, or nil.
func (f *FocusManager) FocusedNode() *Node {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current < 0 || f.current >= len(f.order) {
		return nil
	}
	return f.order[f.current]
}

func (f *FocusManager) focusedLocked() string {
	if f.current < 0 || f.current >= len(f.order) {
		return ""
	}
	return f.order[f.current].ID
}

// Next moves focus to the next node and returns its ID.
//
// When nothing is focused it focuses the first node. At the end of the order it
// stays on the last node unless wrap-around is enabled, in which case it moves
// to the first. It returns "" when there are no focusable nodes.
func (f *FocusManager) Next() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.order) == 0 {
		return ""
	}
	switch {
	case f.current < 0:
		f.current = 0
	case f.current < len(f.order)-1:
		f.current++
	case f.wrap:
		f.current = 0
	}
	return f.focusedLocked()
}

// Previous moves focus to the previous node and returns its ID.
//
// When nothing is focused it focuses the last node. At the start of the order it
// stays on the first node unless wrap-around is enabled, in which case it moves
// to the last. It returns "" when there are no focusable nodes.
func (f *FocusManager) Previous() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.order) == 0 {
		return ""
	}
	switch {
	case f.current < 0:
		f.current = len(f.order) - 1
	case f.current > 0:
		f.current--
	case f.wrap:
		f.current = len(f.order) - 1
	}
	return f.focusedLocked()
}

// First moves focus to the first node in sequential order and returns its ID.
// It returns "" when there are no focusable nodes, leaving focus unchanged.
// Wrap-around does not affect this method.
func (f *FocusManager) First() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.order) == 0 {
		return ""
	}
	f.current = 0
	return f.focusedLocked()
}

// Last moves focus to the last node in sequential order and returns its ID.
// It returns "" when there are no focusable nodes, leaving focus unchanged.
// Wrap-around does not affect this method.
func (f *FocusManager) Last() string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.order) == 0 {
		return ""
	}
	f.current = len(f.order) - 1
	return f.focusedLocked()
}

// Focus moves focus to the node with the given ID. It reports whether the node
// exists in the sequential focus order. A missing, disabled, hidden, or
// non-focusable target leaves the current focus unchanged.
func (f *FocusManager) Focus(id string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	index, ok := f.byID[id]
	if !ok || index < 0 || index >= len(f.order) {
		return false
	}
	f.current = index
	return true
}

// Blur clears the current focus.
func (f *FocusManager) Blur() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = -1
}

// SetWrap changes the wrap-around setting.
func (f *FocusManager) SetWrap(wrap bool) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wrap = wrap
}

// Wrap reports whether wrap-around traversal is enabled.
func (f *FocusManager) Wrap() bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wrap
}
