package state

import (
	"reflect"
	"testing"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func TestRendererPatchApplicationConformanceKeyedLists(t *testing.T) {
	a := keyedNode("a", "a", "A")
	b := keyedNode("b", "b", "B")
	c := keyedNode("c", "c", "C")
	oldTree := keyedRoot(a, b, c)
	newA := keyedNode("a", "a", "A!")
	newC := keyedNode("c", "c", "C")
	inserted := keyedNode("x", "x", "X")
	newTree := keyedRoot(newC, inserted, newA)
	reconciler := NewReconciler(nil)
	reconciler.SetTree(oldTree)
	patches := reconciler.DiffAndPatch(newTree)
	applied := ApplyPatches(oldTree, patches)
	if !sameTree(applied, newTree) {
		t.Fatalf("patches=%+v applied=%s", patches, applied.DumpString(0))
	}
	assertSameTree(t, applied, newTree)
	if applied == oldTree {
		t.Fatal("ApplyPatches mutated or returned original")
	}
}

func TestKeyedReorderEmitsMinimalLongestIncreasingSubsequenceMoves(t *testing.T) {
	a := keyedNode("a", "a", "")
	b := keyedNode("b", "b", "")
	c := keyedNode("c", "c", "")
	oldTree := keyedRoot(a, b, c)
	newTree := keyedRoot(keyedNode("c", "c", ""), keyedNode("a", "a", ""), keyedNode("b", "b", ""))
	var patches []Mutation
	diffNodes("", oldTree, newTree, &patches)
	moves := 0
	for _, patch := range patches {
		if patch.Kind == MutationMoveNode {
			moves++
		}
	}
	if moves != 1 {
		t.Fatalf("moves=%d patches=%+v", moves, patches)
	}
	assertSameTree(t, ApplyPatches(oldTree, patches), newTree)
}

func TestRendererPatchApplicationConformanceUnkeyedTypeRemovalAndInitial(t *testing.T) {
	oldChild := engineNewText("child", "hello")
	oldChild.Props["extra"] = true
	oldTree := keyedRoot(oldChild)
	oldTree.Props["old"] = true
	newChild := engineNewText("child", "world")
	newTree := keyedRoot(newChild)
	patches := diffBetween(oldTree, newTree)
	assertSameTree(t, ApplyPatches(oldTree, patches), newTree)
	typeChanged := keyedRoot(keyedNode("a", "a", ""))
	typeChanged.Children[0].Type = "Button"
	var typePatches []Mutation
	diffNodes("", keyedRoot(keyedNode("a", "a", "")), typeChanged, &typePatches)
	assertSameTree(t, ApplyPatches(keyedRoot(keyedNode("a", "a", "")), typePatches), typeChanged)
	initial := keyedRoot(keyedNode("a", "a", ""))
	initial.Children[0].AddChild(engineNewText("grand", "x"))
	reconciler := NewReconciler(nil)
	initialPatches := reconciler.DiffAndPatch(initial)
	assertSameTree(t, ApplyPatches(nil, initialPatches), initial)
}

func diffBetween(oldTree, newTree *engine.WidgetNode) []Mutation {
	var patches []Mutation
	diffNodes("", oldTree, newTree, &patches)
	return patches
}
func engineNewText(id, text string) *engine.WidgetNode {
	node := engine.NewWidgetNode(id, "Text")
	node.Props["text"] = text
	return node
}
func assertSameTree(t *testing.T, got, want *engine.WidgetNode) {
	t.Helper()
	if !sameTree(got, want) {
		t.Fatalf("got=%+v want=%+v patches debug got=%#v want=%#v", got, want, got, want)
	}
}
func sameTree(a, b *engine.WidgetNode) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || a.Type != b.Type || len(a.Children) != len(b.Children) {
		return false
	}
	if len(a.Props) != len(b.Props) {
		return false
	}
	for key, value := range a.Props {
		if other, ok := b.Props[key]; !ok || !reflect.DeepEqual(value, other) {
			return false
		}
	}
	for i := range a.Children {
		if !sameTree(a.Children[i], b.Children[i]) {
			return false
		}
	}
	return true
}
