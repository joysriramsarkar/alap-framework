package a11y

import (
	"reflect"
	"testing"
)

// focusTree is a small nested tree with focusable, disabled, hidden,
// non-focusable, and negative-tab-index nodes.
func focusTree() *Node {
	return Extract(makeNode("root", "Column", nil,
		makeNode("text", "Text", map[string]interface{}{"text": "Hello"}),
		makeNode("b1", "Button", map[string]interface{}{"text": "One"}),
		makeNode("row", "Row", nil,
			makeNode("b2", "Button", map[string]interface{}{"text": "Two"}),
			makeNode("disabled", "Button", map[string]interface{}{"text": "No", "disabled": true}),
			makeNode("hidden", "Button", map[string]interface{}{"text": "Hidden", "hidden": true}),
		),
		makeNode("input", "TextInput", map[string]interface{}{"ariaLabel": "Name"}),
		makeNode("link", "Link", map[string]interface{}{"text": "More", "tabIndex": -1}),
	))
}

func TestFocusManagerDepthFirstOrder(t *testing.T) {
	manager := NewFocusManager(focusTree())
	got := manager.Focusables()
	want := []string{"b1", "b2", "input"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("focus order = %v, want %v", got, want)
	}
	if manager.Len() != len(want) {
		t.Fatalf("Len = %d, want %d", manager.Len(), len(want))
	}
}

func TestFocusManagerNestingNextPrevious(t *testing.T) {
	manager := NewFocusManager(focusTree())

	if got := manager.Focused(); got != "" {
		t.Fatalf("initial focus = %q, want empty", got)
	}
	steps := []string{"b1", "b2", "input", "input"}
	for index, want := range steps {
		if got := manager.Next(); got != want {
			t.Fatalf("Next #%d = %q, want %q", index, got, want)
		}
	}
	steps = []string{"b2", "b1", "b1"}
	for index, want := range steps {
		if got := manager.Previous(); got != want {
			t.Fatalf("Previous #%d = %q, want %q", index, got, want)
		}
	}
	if got := manager.Focused(); got != "b1" {
		t.Fatalf("Focused = %q, want b1", got)
	}
	if node := manager.FocusedNode(); node == nil || node.ID != "b1" {
		t.Fatalf("FocusedNode = %+v, want b1", node)
	}
}

func TestFocusManagerPreviousFromEmptyFocusesLast(t *testing.T) {
	manager := NewFocusManager(focusTree())
	if got := manager.Previous(); got != "input" {
		t.Fatalf("Previous from empty = %q, want input", got)
	}
}

func TestFocusManagerFirstAndLast(t *testing.T) {
	manager := NewFocusManager(focusTree())

	if got := manager.First(); got != "b1" {
		t.Fatalf("First = %q, want b1", got)
	}
	if got := manager.Last(); got != "input" {
		t.Fatalf("Last = %q, want input", got)
	}
	if !manager.Focus("b2") {
		t.Fatal("Focus(b2) failed")
	}
	if got := manager.First(); got != "b1" {
		t.Fatalf("First from b2 = %q, want b1", got)
	}
	if got := manager.Last(); got != "input" {
		t.Fatalf("Last from b1 = %q, want input", got)
	}

	// First/Last remain safe and empty on managers with no focusable nodes.
	for _, empty := range []*FocusManager{NewFocusManager(nil), nil} {
		if got := empty.First(); got != "" {
			t.Fatalf("empty First = %q, want empty", got)
		}
		if got := empty.Last(); got != "" {
			t.Fatalf("empty Last = %q, want empty", got)
		}
	}
}

func TestFocusManagerWrapAround(t *testing.T) {
	manager := NewFocusManager(focusTree(), WithWrap(true))
	if !manager.Wrap() {
		t.Fatal("WithWrap(true) did not enable wrap")
	}

	if got := manager.Previous(); got != "input" {
		t.Fatalf("Previous from empty = %q, want input", got)
	}
	if got := manager.Previous(); got != "b2" {
		t.Fatalf("Previous = %q, want b2", got)
	}
	if got := manager.Previous(); got != "b1" {
		t.Fatalf("Previous = %q, want b1", got)
	}
	if got := manager.Previous(); got != "input" {
		t.Fatalf("wrapped Previous = %q, want input", got)
	}

	if got := manager.Next(); got != "b1" {
		t.Fatalf("wrapped Next = %q, want b1", got)
	}
	manager.Focus("input")
	if got := manager.Next(); got != "b1" {
		t.Fatalf("Next from last with wrap = %q, want b1", got)
	}

	manager.SetWrap(false)
	if manager.Wrap() {
		t.Fatal("SetWrap(false) did not disable wrap")
	}
	manager.Focus("input")
	if got := manager.Next(); got != "input" {
		t.Fatalf("Next at end without wrap = %q, want input", got)
	}
}

func TestFocusManagerSkipsDisabledHiddenAndNonFocusable(t *testing.T) {
	manager := NewFocusManager(focusTree())
	for _, id := range []string{"disabled", "hidden", "text", "link"} {
		if manager.Focus(id) {
			t.Fatalf("Focus(%q) succeeded but node must be skipped", id)
		}
		if got := manager.Focused(); got != "" {
			t.Fatalf("Focus(%q) changed focus to %q", id, got)
		}
	}
	for _, id := range manager.Focusables() {
		if id == "disabled" || id == "hidden" || id == "text" || id == "link" {
			t.Fatalf("skipped node %q appeared in focus order %v", id, manager.Focusables())
		}
	}
}

func TestFocusManagerMissingFocusTarget(t *testing.T) {
	manager := NewFocusManager(focusTree())
	if !manager.Focus("b2") {
		t.Fatal("Focus(b2) failed")
	}
	if manager.Focus("does-not-exist") {
		t.Fatal("Focus on missing ID succeeded")
	}
	if got := manager.Focused(); got != "b2" {
		t.Fatalf("missing target changed focus to %q, want b2", got)
	}
	if manager.Focus("") {
		t.Fatal("Focus(\"\") succeeded")
	}
}

func TestFocusManagerBlur(t *testing.T) {
	manager := NewFocusManager(focusTree())
	manager.Focus("b1")
	manager.Blur()
	if got := manager.Focused(); got != "" {
		t.Fatalf("Focused after Blur = %q, want empty", got)
	}
	if node := manager.FocusedNode(); node != nil {
		t.Fatalf("FocusedNode after Blur = %+v, want nil", node)
	}
	if got := manager.Next(); got != "b1" {
		t.Fatalf("Next after Blur = %q, want b1", got)
	}
}

func TestFocusManagerTabIndexOrder(t *testing.T) {
	tree := Extract(makeNode("root", "Column", nil,
		makeNode("a", "Button", map[string]interface{}{"text": "A", "tabIndex": 2}),
		makeNode("b", "Button", map[string]interface{}{"text": "B"}),
		makeNode("c", "Button", map[string]interface{}{"text": "C", "tabIndex": 1}),
	))
	got := NewFocusManager(tree).Focusables()
	want := []string{"c", "a", "b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tabIndex order = %v, want %v", got, want)
	}
}

func TestFocusManagerFocusOrderOverridesTabIndex(t *testing.T) {
	tree := Extract(makeNode("root", "Column", nil,
		makeNode("a", "Button", map[string]interface{}{"text": "A", "tabIndex": 1}),
		makeNode("b", "Button", map[string]interface{}{"text": "B", "focusOrder": 10}),
		makeNode("c", "Button", map[string]interface{}{"text": "C", "focusOrder": 5}),
		makeNode("skip", "Button", map[string]interface{}{"text": "Skip", "focusOrder": -1}),
	))
	got := NewFocusManager(tree).Focusables()
	want := []string{"c", "b", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("focusOrder order = %v, want %v", got, want)
	}
}

func TestFocusManagerStableOrder(t *testing.T) {
	want := NewFocusManager(focusTree()).Focusables()
	for iteration := 0; iteration < 5; iteration++ {
		got := NewFocusManager(focusTree()).Focusables()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %d order = %v, want %v", iteration, got, want)
		}
	}
}

func TestFocusManagerDuplicateIDsKeepFirst(t *testing.T) {
	root := &Node{
		ID:   "root",
		Role: RoleGroup,
		Children: []*Node{
			{ID: "same", Role: RoleButton, Label: "first", Focusable: true},
			{ID: "same", Role: RoleButton, Label: "second", Focusable: true},
		},
	}
	manager := NewFocusManager(root)
	if got := manager.Focusables(); !reflect.DeepEqual(got, []string{"same", "same"}) {
		t.Fatalf("Focusables = %v", got)
	}
	if !manager.Focus("same") {
		t.Fatal("Focus(same) failed")
	}
	if node := manager.FocusedNode(); node == nil || node.Label != "first" {
		t.Fatalf("duplicate ID resolved to %+v, want first", node)
	}
}

func TestFocusManagerEmptyAndNil(t *testing.T) {
	cases := []struct {
		name    string
		manager *FocusManager
		isNil   bool
	}{
		{"nil root", NewFocusManager(nil), false},
		{"nil", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager := tc.manager
			if got := manager.Next(); got != "" {
				t.Fatalf("Next = %q, want empty", got)
			}
			if got := manager.Previous(); got != "" {
				t.Fatalf("Previous = %q, want empty", got)
			}
			if manager.Focus("x") {
				t.Fatal("Focus succeeded")
			}
			if got := manager.Focused(); got != "" {
				t.Fatalf("Focused = %q, want empty", got)
			}
			if got := manager.Len(); got != 0 {
				t.Fatalf("Len = %d, want 0", got)
			}
			if got := manager.Focusables(); len(got) != 0 {
				t.Fatalf("Focusables = %v, want empty", got)
			}
			manager.Blur()
			manager.SetWrap(true)
			if want := !tc.isNil; manager.Wrap() != want {
				t.Fatalf("Wrap = %v, want %v", manager.Wrap(), want)
			}
		})
	}
}

func TestFocusManagerFocusablesReturnsCopy(t *testing.T) {
	manager := NewFocusManager(focusTree())
	ids := manager.Focusables()
	if len(ids) == 0 {
		t.Fatal("no focusables")
	}
	ids[0] = "mutated"
	if manager.Focusables()[0] == "mutated" {
		t.Fatal("Focusables exposed internal storage")
	}
}
