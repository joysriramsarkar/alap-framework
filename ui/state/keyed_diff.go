package state

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

func diffNodes(parentID string, oldNode, newNode *engine.WidgetNode, mutations *[]Mutation) {
	diffNode(parentID, oldNode, newNode, 0, mutations)
}

func diffNode(parentID string, oldNode, newNode *engine.WidgetNode, index int, mutations *[]Mutation) {
	if oldNode == nil && newNode == nil {
		return
	}
	if oldNode == nil {
		addSubtree(parentID, newNode, index, mutations)
		return
	}
	if newNode == nil {
		removeNodeMutation(parentID, oldNode, mutations)
		return
	}
	if oldNode.Type != newNode.Type {
		removeNodeMutation(parentID, oldNode, mutations)
		addSubtree(parentID, newNode, index, mutations)
		return
	}

	changedProps := make(map[string]interface{})
	for key, newValue := range newNode.Props {
		if oldValue, ok := oldNode.Props[key]; !ok || !reflect.DeepEqual(oldValue, newValue) {
			changedProps[key] = newValue
		}
	}
	var removedProps []string
	for key := range oldNode.Props {
		if _, ok := newNode.Props[key]; !ok {
			removedProps = append(removedProps, key)
		}
	}
	if len(changedProps) > 0 || len(removedProps) > 0 {
		*mutations = append(*mutations, Mutation{Kind: MutationUpdateProps, NodeID: newNode.ID, ParentID: parentID, Props: changedProps, RemovedProps: removedProps})
	}
	if text, ok := changedProps["text"].(string); ok {
		*mutations = append(*mutations, Mutation{Kind: MutationUpdateText, NodeID: newNode.ID, ParentID: parentID, Text: text})
	}

	diffChildren(oldNode.ID, oldNode.Children, newNode.Children, mutations)
}

func diffChildren(parentID string, oldChildren, newChildren []*engine.WidgetNode, mutations *[]Mutation) {
	if listKeyed(oldChildren) && listKeyed(newChildren) {
		diffKeyedChildren(parentID, oldChildren, newChildren, mutations)
		return
	}
	maxLen := len(oldChildren)
	if len(newChildren) > maxLen {
		maxLen = len(newChildren)
	}
	for index := 0; index < maxLen; index++ {
		var oldChild, newChild *engine.WidgetNode
		if index < len(oldChildren) {
			oldChild = oldChildren[index]
		}
		if index < len(newChildren) {
			newChild = newChildren[index]
		}
		diffNode(parentID, oldChild, newChild, index, mutations)
	}
}

func diffKeyedChildren(parentID string, oldChildren, newChildren []*engine.WidgetNode, mutations *[]Mutation) {
	oldByKey := make(map[string]*engine.WidgetNode, len(oldChildren))
	originalOld := make(map[string]bool, len(oldChildren))
	for _, child := range oldChildren {
		key := nodeKey(child)
		oldByKey[key] = child
		originalOld[key] = true
	}
	newKeys := make(map[string]bool, len(newChildren))
	for _, child := range newChildren {
		newKeys[nodeKey(child)] = true
	}

	// Removes and type replacements can happen first; keyed insertion and order
	// are emitted below in final-order in a correctly interleaved patch stream.
	removedKeys := make(map[string]bool)
	hasStructuralChanges := false
	for _, child := range oldChildren {
		key := nodeKey(child)
		if !newKeys[key] {
			removeNodeMutation(parentID, child, mutations)
			removedKeys[key] = true
			hasStructuralChanges = true
		}
	}
	typeChanged := make(map[string]bool)
	for _, child := range newChildren {
		key := nodeKey(child)
		if oldChild, ok := oldByKey[key]; ok && oldChild.Type != child.Type {
			removeNodeMutation(parentID, oldChild, mutations)
			typeChanged[key] = true
			hasStructuralChanges = true
		}
	}
	for _, child := range newChildren {
		if !originalOld[nodeKey(child)] {
			hasStructuralChanges = true
		}
	}

	var retainedOld []string
	for _, child := range oldChildren {
		key := nodeKey(child)
		if newKeys[key] && !typeChanged[key] {
			retainedOld = append(retainedOld, key)
		}
	}
	var retainedNew []string
	for _, child := range newChildren {
		key := nodeKey(child)
		if originalOld[key] && !typeChanged[key] {
			retainedNew = append(retainedNew, key)
		}
	}
	orderChanged := !equalStrings(retainedOld, retainedNew)
	listChanged := hasStructuralChanges || orderChanged
	emitRetained := make(map[string]bool)
	if orderChanged && hasStructuralChanges {
		for _, child := range oldChildren {
			key := nodeKey(child)
			if newKeys[key] && !typeChanged[key] && !removedKeys[key] {
				emitRetained[key] = true
			}
		}
	} else if orderChanged {
		stable := stableKeysInLongestIncreasingSubsequence(retainedOld, retainedNew)
		for key := range originalOld {
			if newKeys[key] && !stable[key] {
				emitRetained[key] = true
			}
		}
	}

	var listPatches []Mutation
	var recursive []Mutation
	for newIndex, newChild := range newChildren {
		key := nodeKey(newChild)
		oldChild, existed := oldByKey[key]
		if removedKeys[key] {
			existed = false
		}
		if typeChanged[key] {
			oldChild = nil
		}
		if !existed || oldChild == nil {
			var subtree []Mutation
			addSubtree(parentID, newChild, newIndex, &subtree)
			if len(subtree) > 0 {
				rootAdd := subtree[0]
				rootAdd.Index = newIndex
				listPatches = append(listPatches, rootAdd)
				recursive = append(recursive, subtree[1:]...)
			}
			continue
		}
		diffNode(parentID, oldChild, newChild, newIndex, &recursive)
		if listChanged && emitRetained[key] {
			listPatches = append(listPatches, Mutation{Kind: MutationMoveNode, NodeID: newChild.ID, ParentID: parentID, Key: key, Index: newIndex})
		}
	}

	// Added/type-changed nodes were appended to listPatches in final order;
	// inserted subtrees' descendants follow after all parent insertions/moves.
	*mutations = append(*mutations, listPatches...)
	*mutations = append(*mutations, recursive...)
}

func stableKeysInLongestIncreasingSubsequence(oldOrder, newOrder []string) map[string]bool {
	oldPositions := make(map[string]int, len(oldOrder))
	for index, key := range oldOrder {
		oldPositions[key] = index
	}
	sequence := make([]int, 0, len(newOrder))
	keys := make([]string, 0, len(newOrder))
	for _, key := range newOrder {
		if position, ok := oldPositions[key]; ok {
			sequence = append(sequence, position)
			keys = append(keys, key)
		}
	}
	stableIndices := longestIncreasingSubsequence(sequence)
	stable := make(map[string]bool, len(stableIndices))
	for _, index := range stableIndices {
		stable[keys[index]] = true
	}
	return stable
}

func longestIncreasingSubsequence(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	previous := make([]int, len(values))
	for i := range previous {
		previous[i] = -1
	}
	var tails []int
	for index, value := range values {
		low, high := 0, len(tails)
		for low < high {
			middle := (low + high) / 2
			if values[tails[middle]] < value {
				low = middle + 1
			} else {
				high = middle
			}
		}
		if low > 0 {
			previous[index] = tails[low-1]
		}
		if low == len(tails) {
			tails = append(tails, index)
		} else {
			tails[low] = index
		}
	}
	if len(tails) == 0 {
		return nil
	}
	result := make([]int, len(tails))
	last := tails[len(tails)-1]
	for i := len(result) - 1; i >= 0; i-- {
		result[i] = last
		last = previous[last]
		if last == -1 && i > 0 {
			break
		}
	}
	return result
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func listKeyed(children []*engine.WidgetNode) bool {
	if len(children) == 0 {
		return false
	}
	for _, child := range children {
		if child == nil || nodeKey(child) == "" {
			return false
		}
	}
	return true
}
func nodeKey(node *engine.WidgetNode) string {
	if node == nil || node.Props == nil {
		return ""
	}
	if key, ok := node.Props["key"]; ok {
		if text, ok := key.(string); ok {
			return text
		}
		return strings.TrimSpace(fmt.Sprint(key))
	}
	return ""
}
func cloneProps(props map[string]interface{}) map[string]interface{} {
	cloned := make(map[string]interface{}, len(props))
	for key, value := range props {
		cloned[key] = value
	}
	return cloned
}

func addNodeMutation(parentID string, node *engine.WidgetNode, index int, mutations *[]Mutation) {
	if node == nil {
		return
	}
	*mutations = append(*mutations, Mutation{Kind: MutationAddNode, NodeID: node.ID, NodeType: node.Type, ParentID: parentID, Key: nodeKey(node), Index: index, Props: cloneProps(node.Props)})
}
func addSubtree(parentID string, node *engine.WidgetNode, index int, mutations *[]Mutation) {
	if node == nil {
		return
	}
	addNodeMutation(parentID, node, index, mutations)
	for childIndex, child := range node.Children {
		addSubtree(node.ID, child, childIndex, mutations)
	}
}
func removeNodeMutation(parentID string, node *engine.WidgetNode, mutations *[]Mutation) {
	if node == nil {
		return
	}
	*mutations = append(*mutations, Mutation{Kind: MutationRemoveNode, NodeID: node.ID, ParentID: parentID, Key: nodeKey(node)})
}
