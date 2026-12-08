package state

import (
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func keyedNode(id, key, text string) *engine.WidgetNode {
	node := engine.NewWidgetNode(id, "Text")
	node.Props["key"] = key
	node.Props["text"] = text
	return node
}
func keyedRoot(children ...*engine.WidgetNode) *engine.WidgetNode {
	root := engine.NewWidgetNode("root", "Column")
	root.Children = children
	return root
}

func TestKeyedListDiffReorderInsertRemoveUpdateAndRemovedProps(t *testing.T) {
	a := keyedNode("a", "a", "A")
	b := keyedNode("b", "b", "B")
	c := keyedNode("c", "c", "C")
	oldTree := keyedRoot(a, b, c)
	newA := keyedNode("a2", "a", "A!")
	newC := keyedNode("c2", "c", "C")
	delete(newC.Props, "text")
	inserted := keyedNode("x", "x", "X")
	newTree := keyedRoot(newC, inserted, newA)
	// Reassign generated IDs deliberately: keys, not IDs, preserve identity.
	newA.ID = a.ID
	newC.ID = c.ID
	newTree.Children = []*engine.WidgetNode{newC, inserted, newA}
	var patches []Mutation
	diffNodes("", oldTree, newTree, &patches)
	var adds, removes, moves int
	var removedProps []string
	var changedProps map[string]interface{}
	for _, patch := range patches {
		switch patch.Kind {
		case MutationAddNode:
			if patch.Key == "x" {
				adds++
			}
		case MutationRemoveNode:
			if patch.Key == "b" {
				removes++
			}
		case MutationMoveNode:
			moves++
		case MutationUpdateProps:
			if patch.NodeID == a.ID {
				changedProps = patch.Props
				removedProps = patch.RemovedProps
			}
		}
	}
	if adds != 1 || removes != 1 || moves == 0 {
		t.Fatalf("adds=%d removes=%d moves=%d patches=%+v", adds, removes, moves, patches)
	}
	if changedProps["text"] != "A!" {
		t.Fatalf("changed=%+v patches=%+v", changedProps, patches)
	}
	if len(removedProps) != 0 {
		t.Fatalf("a removed=%v", removedProps)
	}
	// Removed-prop reporting is checked independently because insertion and
	// reorder intentionally share one rich patch stream.
	var removalPatches []Mutation
	diffNodes("", keyedRoot(keyedNode("c", "c", "C")), keyedRoot(func() *engine.WidgetNode { n := keyedNode("c", "c", "C"); delete(n.Props, "text"); return n }()), &removalPatches)
	found := false
	for _, patch := range removalPatches {
		if patch.Kind == MutationUpdateProps && len(patch.RemovedProps) == 1 && patch.RemovedProps[0] == "text" {
			found = true
		}
	}
	if !found {
		t.Fatalf("removed prop not found: %+v", removalPatches)
	}
}

func TestKeyedInsertionAloneDoesNotEmitMoves(t *testing.T) {
	a := keyedNode("a", "a", "")
	b := keyedNode("b", "b", "")
	inserted := keyedNode("x", "x", "")
	var patches []Mutation
	diffNodes("", keyedRoot(a, b), keyedRoot(inserted, keyedNode("a", "a", ""), keyedNode("b", "b", "")), &patches)
	for _, patch := range patches {
		if patch.Kind == MutationMoveNode {
			t.Fatalf("insertion caused move: %+v", patches)
		}
	}
}

func TestKeyedTypeChangeAndInitialSubtree(t *testing.T) {
	oldChild := keyedNode("a", "a", "")
	oldChild.Type = "Text"
	newChild := keyedNode("a", "a", "")
	newChild.Type = "Button"
	var patches []Mutation
	diffNodes("", keyedRoot(oldChild), keyedRoot(newChild), &patches)
	var removes, adds bool
	for _, patch := range patches {
		if patch.Kind == MutationRemoveNode && patch.Key == "a" {
			removes = true
		}
		if patch.Kind == MutationAddNode && patch.Key == "a" {
			adds = true
		}
	}
	if !removes || !adds {
		t.Fatalf("type change=%+v", patches)
	}

	root := keyedRoot()
	child := keyedNode("child", "", "")
	grandchild := engine.NewWidgetNode("grandchild", "Text")
	child.AddChild(grandchild)
	root.Children = nil
	root.AddChild(child)
	reconciler := NewReconciler(nil)
	initial := reconciler.DiffAndPatch(root)
	if len(initial) != 3 {
		t.Fatalf("initial subtree=%+v", initial)
	}
}
