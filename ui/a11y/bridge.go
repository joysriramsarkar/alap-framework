package a11y

import (
	"context"
	"strings"
	"sync"
)

// DefaultFlushBatchSize is the maximum number of announcements passed to a
// single Sink.Deliver call. It bounds the amount of work and memory a platform
// adapter must accept at once.
const DefaultFlushBatchSize = 64

// Sink delivers queued announcements to a platform adapter. A Sink is the only
// platform-specific part of announcement delivery: it might forward text to an
// accessibility API, a speech synthesizer, a log, or a test recorder.
//
// Deliver must report an error only when it did not deliver the batch. The
// bridge treats a returned error as "nothing in the batch was delivered" and
// re-queues the whole batch.
type Sink interface {
	Deliver(ctx context.Context, announcements []Announcement) error
}

// SinkFunc adapts a function to Sink. A nil SinkFunc is a no-op sink.
type SinkFunc func(ctx context.Context, announcements []Announcement) error

// Deliver implements Sink.
func (f SinkFunc) Deliver(ctx context.Context, announcements []Announcement) error {
	if f == nil {
		return nil
	}
	return f(ctx, announcements)
}

// Key identifies a keyboard key handled by Bridge. The values are stable and
// platform independent; adapters map native key codes onto them.
type Key string

const (
	KeyTab       Key = "Tab"
	KeyEnter     Key = "Enter"
	KeySpace     Key = "Space"
	KeyEscape    Key = "Escape"
	KeyUp        Key = "ArrowUp"
	KeyDown      Key = "ArrowDown"
	KeyLeft      Key = "ArrowLeft"
	KeyRight     Key = "ArrowRight"
	KeyHome      Key = "Home"
	KeyEnd       Key = "End"
	KeyBackspace Key = "Backspace"
)

// KeyEvent is a backend-independent keyboard event. Rune carries the printable
// character when the adapter has one; Bridge does not use it for text input
// because text editing belongs to the platform widget.
//
// Shift is interpreted for Tab navigation. Ctrl and Alt are carried for
// adapters but are not interpreted by Bridge, leaving application shortcuts to
// be handled before the event reaches the accessibility loop.
type KeyEvent struct {
	Key   Key
	Shift bool
	Ctrl  bool
	Alt   bool
	Rune  rune
}

// EventResult reports the outcome of Bridge.HandleKey or Bridge.HandleAction.
type EventResult struct {
	// Handled is true when the bridge consumed the event. Focus navigation is
	// handled whenever the tree has at least one focusable node; actions are
	// handled only when a registered handler accepted them.
	Handled bool
	// Focused is the ID of the focused node after the event, or "" when nothing
	// is focused.
	Focused string
	// Action is non-nil when the event dispatched an action. Its Handled field
	// reports whether a handler accepted that action.
	Action *Result
	// Code is a stable machine-readable outcome code. It is empty on success and
	// one of the EventCode* or ResultCode* constants otherwise.
	Code string
	// Delivered reports announcements delivered synchronously while producing
	// this result. HandleKey and HandleAction only enqueue announcements, so it
	// is currently always zero; call Bridge.Flush to deliver and count them.
	Delivered int
	// Message is a human-readable explanation for logs.
	Message string
}

// Stable event outcome codes. Action failures reuse the ResultCode* constants
// because they are produced by the dispatcher.
const (
	// EventCodeUnsupportedKey means the key has no meaning in this context,
	// such as F1 or Backspace on a button.
	EventCodeUnsupportedKey = "unsupported-key"
	// EventCodeNoFocus means the event needs a focused node but none is focused.
	EventCodeNoFocus = "no-focus"
	// EventCodeNoFocusable means focus navigation was requested but the
	// accessibility tree has no focusable nodes.
	EventCodeNoFocusable = "no-focusable"
)

// Bridge composes a FocusManager, Dispatcher, and Announcer with a
// caller-supplied Sink, and turns keyboard events into focus and action
// operations.
//
// Bridge is backend independent. It does not talk to a platform accessibility
// API; a real platform screen-reader bridge still requires a native adapter
// that translates native key/focus events into KeyEvent values, calls
// HandleKey/HandleAction, and implements Sink for announcement delivery.
//
// Bridge methods are safe for concurrent use with each other. The embedded
// managers remain independently safe for concurrent use as well, but callers
// that manipulate FocusManager directly cannot expect focus announcements to
// reflect changes made outside HandleKey.
type Bridge struct {
	focus         *FocusManager
	actions       *Dispatcher
	announcer     *Announcer
	sink          Sink
	announceFocus bool

	// mu serialises bridge-driven focus changes and the before/after
	// comparison used to avoid duplicate focus announcements. It is never held
	// while calling user handlers or a Sink.
	mu sync.Mutex
	// flushMu serialises Flush so two callers cannot interleave deliveries and
	// reorder the announcement stream.
	flushMu sync.Mutex
}

// BridgeOption configures a Bridge.
type BridgeOption func(*bridgeConfig)

type bridgeConfig struct {
	focusOptions  []FocusOption
	capacity      int
	announceFocus bool
}

// WithBridgeWrap enables or disables wrap-around focus traversal for the
// bridge's FocusManager.
func WithBridgeWrap(wrap bool) BridgeOption {
	return func(config *bridgeConfig) {
		config.focusOptions = append(config.focusOptions, WithWrap(wrap))
	}
}

// WithBridgeAnnouncerCapacity sets the bounded announcement queue capacity. A
// non-positive value selects DefaultAnnouncerCapacity.
func WithBridgeAnnouncerCapacity(capacity int) BridgeOption {
	return func(config *bridgeConfig) {
		config.capacity = capacity
	}
}

// WithBridgeAnnounceFocus controls whether focus changes queue a polite
// "<label> focused" announcement. It is enabled by default. Announcements are
// emitted only when focus actually moves to a node with a non-blank label.
func WithBridgeAnnounceFocus(enabled bool) BridgeOption {
	return func(config *bridgeConfig) {
		config.announceFocus = enabled
	}
}

// NewBridge builds a bridge over an accessibility tree.
//
// A nil root produces empty managers whose methods are safe no-ops. A nil sink
// is allowed: HandleKey and HandleAction still manage focus and dispatch
// actions, but Flush leaves announcements queued because there is nowhere to
// deliver them. Options are applied before the managers are built.
func NewBridge(root *Node, sink Sink, opts ...BridgeOption) *Bridge {
	config := bridgeConfig{announceFocus: true}
	for _, option := range opts {
		if option != nil {
			option(&config)
		}
	}
	return &Bridge{
		focus:         NewFocusManager(root, config.focusOptions...),
		actions:       NewDispatcher(root),
		announcer:     NewAnnouncer(config.capacity),
		sink:          sink,
		announceFocus: config.announceFocus,
	}
}

// Focus returns the bridge's focus manager.
func (b *Bridge) Focus() *FocusManager {
	if b == nil {
		return nil
	}
	return b.focus
}

// Actions returns the bridge's action dispatcher.
func (b *Bridge) Actions() *Dispatcher {
	if b == nil {
		return nil
	}
	return b.actions
}

// Announcer returns the bridge's announcement queue.
func (b *Bridge) Announcer() *Announcer {
	if b == nil {
		return nil
	}
	return b.announcer
}

// HandleKey maps a keyboard event onto focus navigation or an accessibility
// action and returns the outcome.
//
// The default key map is:
//
//   - Tab / Shift+Tab: next / previous focusable node.
//   - Home / End: first / last focusable node.
//   - Right or Down / Left or Up: next / previous focusable node.
//   - Enter, Space: ActionActivate on the focused node.
//   - Escape: ActionDismiss on the focused node.
//   - Backspace: ActionSetValue with an empty value when the focused node is a
//     textbox or searchbox; otherwise the key is unsupported.
//
// When the focused node has slider, range, or spinbutton role, arrow keys are
// offered to the dispatcher first: Right/Up dispatch ActionIncrement and
// Left/Down dispatch ActionDecrement with Delta 1. If a handler accepts the
// adjustment, focus stays on the node. If the action is declined, the arrow
// falls back to sequential focus movement so a slider without adjustment
// handlers is still traversable.
//
// Focus changes queue a polite "<label> focused" announcement only when the
// focused node actually changes and the new node has a non-blank label. This
// keeps unlabeled structural nodes quiet and prevents duplicate announcements
// when navigation stays on the same node. Use WithBridgeAnnounceFocus(false)
// to disable focus announcements entirely.
//
// Disabled, hidden, non-focusable, and missing nodes never panic; they produce
// an unhandled result with a stable Code.
func (b *Bridge) HandleKey(event KeyEvent) EventResult {
	if b == nil {
		return EventResult{Code: EventCodeNoFocusable, Message: "bridge is nil"}
	}
	switch event.Key {
	case KeyTab:
		if event.Shift {
			return b.moveFocus(false)
		}
		return b.moveFocus(true)
	case KeyHome:
		return b.focusBoundary(false)
	case KeyEnd:
		return b.focusBoundary(true)
	case KeyUp:
		return b.handleArrow(false, true)
	case KeyDown:
		return b.handleArrow(true, false)
	case KeyLeft:
		return b.handleArrow(false, false)
	case KeyRight:
		return b.handleArrow(true, true)
	case KeyEnter, KeySpace, Key(" "):
		return b.dispatchFocused(ActionActivate)
	case KeyEscape:
		return b.dispatchFocused(ActionDismiss)
	case KeyBackspace:
		return b.handleBackspace()
	default:
		return EventResult{
			Code:    EventCodeUnsupportedKey,
			Message: "unsupported key " + string(event.Key),
		}
	}
}

// HandleAction dispatches an action and queues a useful announcement about its
// outcome. When action.NodeID is empty the currently focused node is used.
//
// Announcements are emitted only for handled actions that visibly change state
// on a labeled node: text value changes, toggles, and increment/decrement
// results. Activation, dismissal, and failures stay quiet because the handler
// or the application normally provides feedback.
//
// Delivery is deliberately separate: call Flush to hand queued announcements
// to the sink.
func (b *Bridge) HandleAction(action Action) EventResult {
	if b == nil {
		return EventResult{Code: EventCodeNoFocus, Message: "bridge is nil"}
	}
	var focusedNode *Node
	focused := ""
	if b.focus != nil {
		focusedNode = b.focus.FocusedNode()
		if focusedNode != nil {
			focused = focusedNode.ID
		}
	}
	if action.NodeID == "" {
		if focusedNode == nil {
			return EventResult{
				Focused: focused,
				Code:    EventCodeNoFocus,
				Message: "no focused node",
			}
		}
		action.NodeID = focusedNode.ID
	}

	result := b.actions.Dispatch(action)
	b.announceActionResult(result)
	event := EventResult{Focused: focused, Action: &result}
	if result.Handled {
		event.Handled = true
		return event
	}
	event.Code = result.Code
	event.Message = result.Message
	return event
}

// Flush drains the announcement queue and delivers it to the sink in batches of
// at most DefaultFlushBatchSize. Assertive announcements precede polite ones
// and each priority is FIFO, matching Announcer.Drain.
//
// It returns the number of announcements delivered successfully. On a sink
// error, or on context cancellation between batches, the failed batch and all
// remaining announcements are re-queued through AnnounceWith in their original
// order and the error is returned. Re-queueing is best effort and bounded by
// the announcer capacity: concurrent producers may fill the queue, in which
// case the announcer's normal eviction policy applies. Announcements enqueued
// while Flush is running are left for the next Flush.
//
// A nil sink leaves the queue untouched and returns (0, nil). A nil context is
// treated as context.Background().
func (b *Bridge) Flush(ctx context.Context) (int, error) {
	if b == nil {
		return 0, nil
	}
	b.flushMu.Lock()
	defer b.flushMu.Unlock()

	if b.announcer == nil || b.sink == nil {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	pending := b.announcer.Drain()
	if len(pending) == 0 {
		return 0, nil
	}

	delivered := 0
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			b.requeue(pending)
			return delivered, err
		}

		size := len(pending)
		if size > DefaultFlushBatchSize {
			size = DefaultFlushBatchSize
		}
		batch := make([]Announcement, size)
		copy(batch, pending[:size])
		remaining := pending[size:]

		if err := b.sink.Deliver(ctx, batch); err != nil {
			b.requeue(pending)
			return delivered, err
		}
		delivered += size
		pending = remaining
	}
	return delivered, nil
}

func (b *Bridge) moveFocus(forward bool) EventResult {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.focus == nil || b.focus.Len() == 0 {
		return EventResult{
			Code:    EventCodeNoFocusable,
			Message: "no focusable nodes",
		}
	}

	before := b.focus.FocusedNode()
	var focused string
	if forward {
		focused = b.focus.Next()
	} else {
		focused = b.focus.Previous()
	}
	after := b.focus.FocusedNode()
	if after != nil {
		focused = after.ID
	}
	b.announceFocusLocked(before, after)
	return EventResult{Handled: true, Focused: focused}
}

func (b *Bridge) focusBoundary(last bool) EventResult {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.focus == nil || b.focus.Len() == 0 {
		return EventResult{
			Code:    EventCodeNoFocusable,
			Message: "no focusable nodes",
		}
	}

	before := b.focus.FocusedNode()
	var focused string
	if last {
		focused = b.focus.Last()
	} else {
		focused = b.focus.First()
	}
	after := b.focus.FocusedNode()
	if after != nil {
		focused = after.ID
	}
	b.announceFocusLocked(before, after)
	return EventResult{Handled: true, Focused: focused}
}

func (b *Bridge) handleArrow(moveForward, increase bool) EventResult {
	node := b.focus.FocusedNode()
	if node != nil && arrowAdjustable(node.Role) {
		actionType := ActionDecrement
		if increase {
			actionType = ActionIncrement
		}
		result := b.actions.Dispatch(Action{
			Type:   actionType,
			NodeID: node.ID,
			Delta:  1,
		})
		if result.Handled {
			b.announceActionResult(result)
			return EventResult{
				Handled: true,
				Focused: node.ID,
				Action:  &result,
			}
		}
		// No adjustment handler: fall through to ordinary focus movement.
	}
	return b.moveFocus(moveForward)
}

func (b *Bridge) dispatchFocused(actionType ActionType) EventResult {
	node := b.focus.FocusedNode()
	if node == nil {
		return EventResult{
			Code:    EventCodeNoFocus,
			Message: "no focused node",
		}
	}

	result := b.actions.Dispatch(Action{Type: actionType, NodeID: node.ID})
	b.announceActionResult(result)
	event := EventResult{Focused: node.ID, Action: &result}
	if result.Handled {
		event.Handled = true
		return event
	}
	event.Code = result.Code
	event.Message = result.Message
	return event
}

func (b *Bridge) handleBackspace() EventResult {
	node := b.focus.FocusedNode()
	if node == nil {
		return EventResult{
			Code:    EventCodeNoFocus,
			Message: "no focused node",
		}
	}
	if !isTextEntryRole(node.Role) {
		return EventResult{
			Focused: node.ID,
			Code:    EventCodeUnsupportedKey,
			Message: "backspace is only handled for text inputs",
		}
	}

	result := b.actions.Dispatch(Action{
		Type:   ActionSetValue,
		NodeID: node.ID,
		Value:  "",
	})
	b.announceActionResult(result)
	event := EventResult{Focused: node.ID, Action: &result}
	if result.Handled {
		event.Handled = true
		return event
	}
	event.Code = result.Code
	event.Message = result.Message
	return event
}

// announceFocusLocked queues a polite focus announcement when focus moved to a
// labeled node. b.mu must be held so before/after describe one bridge-driven
// transition.
func (b *Bridge) announceFocusLocked(before, after *Node) {
	if !b.announceFocus || after == nil || after == before {
		return
	}
	label := strings.TrimSpace(after.Label)
	if label == "" {
		return
	}
	b.announcer.AnnounceWith(Announcement{
		NodeID:     after.ID,
		Text:       label + " focused",
		Politeness: LivePolite,
	})
}

// announceActionResult queues a polite announcement for handled actions whose
// effect is important to hear. It deliberately stays quiet for activation,
// dismissal, failures, and unlabeled nodes.
func (b *Bridge) announceActionResult(result Result) {
	if !result.Handled || b.announcer == nil {
		return
	}
	node := b.actions.Node(result.NodeID)
	if node == nil {
		return
	}
	label := strings.TrimSpace(node.Label)
	if label == "" {
		return
	}

	var text string
	switch result.Action {
	case ActionSetValue:
		if value := strings.TrimSpace(node.Value); value != "" {
			text = label + ": " + value
		} else {
			text = label + " cleared"
		}
	case ActionToggle:
		if node.Checked {
			text = label + " checked"
		} else {
			text = label + " unchecked"
		}
	case ActionIncrement, ActionDecrement:
		if value := strings.TrimSpace(node.Value); value != "" {
			text = label + " " + value
		}
	}
	if text == "" {
		return
	}
	b.announcer.AnnounceWith(Announcement{
		NodeID:     node.ID,
		Text:       text,
		Politeness: LivePolite,
	})
}

func (b *Bridge) requeue(pending []Announcement) {
	if b.announcer == nil {
		return
	}
	for _, announcement := range pending {
		b.announcer.AnnounceWith(announcement)
	}
}

// arrowAdjustable reports whether arrow keys should first be offered to the
// dispatcher as value adjustments. "spinbutton" and "range" are accepted as
// explicit role overrides because the package has no dedicated constants for
// them.
func arrowAdjustable(role Role) bool {
	switch role {
	case RoleSlider, Role("range"), Role("spinbutton"):
		return true
	default:
		return false
	}
}

// isTextEntryRole reports whether clearing text with Backspace is safe. Only
// plain textboxes and searchboxes qualify; comboboxes and other editable
// widgets keep their own editing semantics.
func isTextEntryRole(role Role) bool {
	switch role {
	case RoleTextInput, Role("searchbox"):
		return true
	default:
		return false
	}
}
