package a11y

import "sync"

// ActionType identifies a backend-independent accessibility action.
type ActionType string

const (
	// ActionActivate activates the node (pressing Enter/Space on a button,
	// following a link, activating a tab).
	ActionActivate ActionType = "activate"
	// ActionClick is an alias for ActionActivate. Dispatch normalises it to
	// ActionActivate before invoking handlers.
	ActionClick ActionType = "click"
	// ActionFocus requests focus on a node.
	ActionFocus ActionType = "focus"
	// ActionSetValue sets a textual value, carried in Action.Value.
	ActionSetValue ActionType = "setValue"
	// ActionToggle flips a checked/toggled state.
	ActionToggle ActionType = "toggle"
	// ActionIncrement increases a numeric value by Action.Delta.
	ActionIncrement ActionType = "increment"
	// ActionDecrement decreases a numeric value by Action.Delta.
	ActionDecrement ActionType = "decrement"
	// ActionDismiss dismisses an overlay, dialog, or other transient surface.
	ActionDismiss ActionType = "dismiss"
	// ActionScroll scrolls a scrollable region. Direction or distance can be
	// carried in Action.Delta.
	ActionScroll ActionType = "scroll"
)

// Action is a request to act on a semantic node.
type Action struct {
	Type   ActionType
	NodeID string
	// Value carries the payload for ActionSetValue and any action that needs
	// text. It is ignored by actions that do not use it.
	Value string
	// Delta carries a numeric payload for increment/decrement/scroll.
	Delta int
}

// Result reports the outcome of a dispatched action.
type Result struct {
	// Handled is true when a registered handler accepted the action.
	Handled bool
	Action  ActionType
	NodeID  string
	// Code is a stable machine-readable outcome code. It is empty on success
	// and one of the ResultCode* constants otherwise.
	Code string
	// Message is a human-readable explanation for logs.
	Message string
}

// OK reports whether the action was handled.
func (r Result) OK() bool {
	return r.Handled
}

// Stable outcome codes returned by Dispatcher.Dispatch.
const (
	ResultCodeNoHandler   = "no-handler"
	ResultCodeUnknownNode = "unknown-node"
	ResultCodeDisabled    = "disabled"
	ResultCodeUnsupported = "unsupported-action"
)

// Handler handles an Action. Handlers signal success with Result.Handled.
// Returning an empty Result (or Handled=false) means the handler declined the
// action.
type Handler func(Action) Result

// Dispatcher routes actions to handlers registered by node ID or role.
//
// Resolution order is: ID-specific handler for the normalised action, then the
// node's role handler for the normalised action. Registering more than once for
// the same node (or role) and action replaces the previous handler: last
// registration wins.
//
// Dispatcher is safe for concurrent use. Handlers are invoked without holding
// the dispatcher lock, so a handler may safely call back into the dispatcher.
type Dispatcher struct {
	mu     sync.RWMutex
	nodes  map[string]*Node
	byID   map[string]map[ActionType]Handler
	byRole map[Role]map[ActionType]Handler
}

// NewDispatcher builds a dispatcher over an accessibility tree.
//
// A nil root is allowed and produces a dispatcher that returns an
// unknown-node result for every dispatch. Duplicate node IDs resolve to the
// first node encountered in depth-first order, matching FocusManager.
func NewDispatcher(root *Node) *Dispatcher {
	dispatcher := &Dispatcher{
		nodes:  make(map[string]*Node),
		byID:   make(map[string]map[ActionType]Handler),
		byRole: make(map[Role]map[ActionType]Handler),
	}
	visited := make(map[*Node]bool)
	var walk func(*Node)
	walk = func(node *Node) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		if node.ID != "" {
			if _, exists := dispatcher.nodes[node.ID]; !exists {
				dispatcher.nodes[node.ID] = node
			}
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)
	return dispatcher
}

// Register installs a handler for a specific node ID and action. Empty IDs,
// nil handlers, and invalid action types are ignored.
func (d *Dispatcher) Register(nodeID string, action ActionType, handler Handler) bool {
	if d == nil || nodeID == "" || handler == nil || !action.valid() {
		return false
	}
	action = normalizeAction(action)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.byID[nodeID] == nil {
		d.byID[nodeID] = make(map[ActionType]Handler)
	}
	d.byID[nodeID][action] = handler
	return true
}

// RegisterRole installs a handler for every node with the given role and
// action. Nil handlers and invalid action types are ignored.
func (d *Dispatcher) RegisterRole(role Role, action ActionType, handler Handler) bool {
	if d == nil || handler == nil || !action.valid() {
		return false
	}
	action = normalizeAction(action)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.byRole[role] == nil {
		d.byRole[role] = make(map[ActionType]Handler)
	}
	d.byRole[role][action] = handler
	return true
}

// Node returns the semantic node with the given ID, or nil.
func (d *Dispatcher) Node(id string) *Node {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.nodes[id]
}

// Dispatch routes an action. It never panics on nil dispatchers, unknown nodes,
// empty IDs, or missing handlers; those cases return a Result with Handled set
// to false and a stable Code.
//
// Disabled nodes reject all actions with ResultCodeDisabled. Actions are
// normalised before lookup, so ActionClick is handled as ActionActivate.
func (d *Dispatcher) Dispatch(action Action) Result {
	action.Type = normalizeAction(action.Type)
	result := Result{
		Action: action.Type,
		NodeID: action.NodeID,
	}
	if !action.Type.valid() {
		result.Code = ResultCodeUnsupported
		result.Message = "unsupported action type " + string(action.Type)
		return result
	}
	if d == nil || action.NodeID == "" {
		result.Code = ResultCodeUnknownNode
		result.Message = "no accessibility node for this action"
		return result
	}

	d.mu.RLock()
	node := d.nodes[action.NodeID]
	var handler Handler
	if node != nil {
		if handlers := d.byID[action.NodeID]; handlers != nil {
			handler = handlers[action.Type]
		}
		if handler == nil {
			if handlers := d.byRole[node.Role]; handlers != nil {
				handler = handlers[action.Type]
			}
		}
	}
	d.mu.RUnlock()

	if node == nil {
		result.Code = ResultCodeUnknownNode
		result.Message = "no accessibility node with id " + action.NodeID
		return result
	}
	if node.Disabled {
		result.Code = ResultCodeDisabled
		result.Message = "node is disabled"
		return result
	}
	if handler == nil {
		result.Code = ResultCodeNoHandler
		result.Message = "no handler registered for " + string(action.Type)
		return result
	}

	handled := handler(action)
	handled.Action = action.Type
	handled.NodeID = action.NodeID
	if handled.Handled {
		// Success carries no error code; clear anything a handler left behind.
		handled.Code = ""
		handled.Message = ""
		return handled
	}
	if handled.Code == "" {
		handled.Code = ResultCodeNoHandler
	}
	if handled.Message == "" {
		handled.Message = "handler did not handle the action"
	}
	return handled
}

func normalizeAction(action ActionType) ActionType {
	if action == ActionClick {
		return ActionActivate
	}
	return action
}

func (a ActionType) valid() bool {
	switch a {
	case ActionActivate, ActionClick, ActionFocus, ActionSetValue, ActionToggle,
		ActionIncrement, ActionDecrement, ActionDismiss, ActionScroll:
		return true
	default:
		return false
	}
}
