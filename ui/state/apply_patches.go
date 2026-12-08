package state

import "github.com/joysriramsarkar/alap-framework/ui/engine"

// ApplyPatches applies a generated patch stream to a cloned widget tree. It is
// useful for renderer conformance tests and for backends implementing the Alap
// mutation protocol. Patches are applied in emission order. Unknown targets are
// ignored; generated streams from Reconciler always contain their dependencies.
func ApplyPatches(root *engine.WidgetNode, patches []Mutation) *engine.WidgetNode {
	result := cloneWidget(root)
	for _, patch := range patches {
		result = applyPatch(result, patch)
	}
	return result
}

func applyPatch(root *engine.WidgetNode, patch Mutation) *engine.WidgetNode {
	switch patch.Kind {
	case MutationAddNode:
		node := engine.NewWidgetNode(patch.NodeID, patch.NodeType)
		node.Props = cloneProps(patch.Props)
		node.Children = make([]*engine.WidgetNode, 0)
		if root == nil {
			if patch.ParentID == "" {
				return node
			}
			return root
		}
		if patch.ParentID == "" {
			insertChild(root, node, patch.Index)
			return root
		} // extra root-level insertion; generated new roots use root=nil
		if parent := findNode(root, patch.ParentID); parent != nil {
			insertChild(parent, node, patch.Index)
		}
		return root
	case MutationRemoveNode:
		if root == nil {
			return nil
		}
		if root.ID == patch.NodeID {
			return nil
		}
		if parent := findNode(root, patch.ParentID); parent != nil {
			removeChildByID(parent, patch.NodeID)
			return root
		}
		removeNodeAnywhere(root, patch.NodeID)
		return root
	case MutationUpdateProps:
		if node := findNode(root, patch.NodeID); node != nil {
			if node.Props == nil {
				node.Props = make(map[string]interface{})
			}
			for key, value := range patch.Props {
				node.Props[key] = value
			}
			for _, key := range patch.RemovedProps {
				delete(node.Props, key)
			}
		}
		return root
	case MutationUpdateText:
		if node := findNode(root, patch.NodeID); node != nil {
			if node.Props == nil {
				node.Props = make(map[string]interface{})
			}
			node.Props["text"] = patch.Text
		}
		return root
	case MutationMoveNode:
		if root == nil {
			return root
		}
		if root.ID == patch.NodeID {
			return root
		}
		parent := findNode(root, patch.ParentID)
		if parent == nil {
			return root
		}
		var node *engine.WidgetNode
		for _, child := range parent.Children {
			if child.ID == patch.NodeID {
				node = child
				break
			}
		}
		if node == nil {
			return root
		}
		removeChildByID(parent, patch.NodeID)
		insertChild(parent, node, patch.Index)
		return root
	}
	return root
}

func cloneWidget(node *engine.WidgetNode) *engine.WidgetNode {
	if node == nil {
		return nil
	}
	cloned := engine.NewWidgetNode(node.ID, node.Type)
	cloned.Props = cloneProps(node.Props)
	cloned.Bounds = node.Bounds
	cloned.Children = make([]*engine.WidgetNode, 0, len(node.Children))
	for _, child := range node.Children {
		cloned.AddChild(cloneWidget(child))
	}
	return cloned
}

func findNode(node *engine.WidgetNode, id string) *engine.WidgetNode {
	if node == nil {
		return nil
	}
	if node.ID == id {
		return node
	}
	for _, child := range node.Children {
		if found := findNode(child, id); found != nil {
			return found
		}
	}
	return nil
}
func insertChild(parent, child *engine.WidgetNode, index int) {
	if parent == nil || child == nil {
		return
	}
	if index < 0 {
		index = 0
	}
	if index > len(parent.Children) {
		index = len(parent.Children)
	}
	child.Parent = parent
	parent.Children = append(parent.Children, nil)
	copy(parent.Children[index+1:], parent.Children[index:])
	parent.Children[index] = child
}
func removeChildByID(parent *engine.WidgetNode, id string) bool {
	for index, child := range parent.Children {
		if child.ID == id {
			parent.Children = append(parent.Children[:index], parent.Children[index+1:]...)
			child.Parent = nil
			return true
		}
	}
	return false
}
func removeNodeAnywhere(parent *engine.WidgetNode, id string) bool {
	if removeChildByID(parent, id) {
		return true
	}
	for _, child := range parent.Children {
		if removeNodeAnywhere(child, id) {
			return true
		}
	}
	return false
}
