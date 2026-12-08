package a11y

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// bridgeTree is the shared fixture for the bridge tests. Sequential focus order
// is: ok, unlabeled, check, slider, field. The disabled and hidden buttons are
// skipped.
func bridgeTree() *Node {
	return Extract(makeNode("root", "Column", nil,
		makeNode("ok", "Button", map[string]interface{}{"text": "OK"}),
		makeNode("off", "Button", map[string]interface{}{"text": "Off", "disabled": true}),
		makeNode("unlabeled", "Button", nil),
		makeNode("check", "Checkbox", map[string]interface{}{"text": "Check"}),
		makeNode("slider", "Slider", map[string]interface{}{"ariaLabel": "Volume", "value": 5}),
		makeNode("field", "TextInput", map[string]interface{}{"ariaLabel": "Name"}),
		makeNode("hidden", "Button", map[string]interface{}{"text": "Hidden", "hidden": true}),
	))
}

func TestNewBridgeDefaultsAndOptions(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	if bridge.Focus() == nil || bridge.Actions() == nil || bridge.Announcer() == nil {
		t.Fatal("NewBridge returned a nil manager")
	}
	if got, want := bridge.Focus().Len(), 5; got != want {
		t.Fatalf("Focus().Len() = %d, want %d", got, want)
	}
	if bridge.Focus().Wrap() {
		t.Fatal("wrap enabled by default")
	}
	if got := bridge.Announcer().Capacity(); got != DefaultAnnouncerCapacity {
		t.Fatalf("capacity = %d, want %d", got, DefaultAnnouncerCapacity)
	}

	custom := NewBridge(bridgeTree(), nil,
		WithBridgeWrap(true),
		WithBridgeAnnouncerCapacity(3),
	)
	if !custom.Focus().Wrap() {
		t.Fatal("WithBridgeWrap(true) did not enable wrap")
	}
	if got := custom.Announcer().Capacity(); got != 3 {
		t.Fatalf("custom capacity = %d, want 3", got)
	}
}

func TestBridgeNilAndEmpty(t *testing.T) {
	bridge := NewBridge(nil, nil)
	if got := bridge.Focus().Len(); got != 0 {
		t.Fatalf("empty focus Len = %d, want 0", got)
	}

	cases := []struct {
		name string
		key  Key
		code string
	}{
		{"tab", KeyTab, EventCodeNoFocusable},
		{"home", KeyHome, EventCodeNoFocusable},
		{"end", KeyEnd, EventCodeNoFocusable},
		{"arrow", KeyRight, EventCodeNoFocusable},
		{"enter", KeyEnter, EventCodeNoFocus},
		{"escape", KeyEscape, EventCodeNoFocus},
		{"backspace", KeyBackspace, EventCodeNoFocus},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := bridge.HandleKey(KeyEvent{Key: tc.key})
			if result.Handled {
				t.Fatalf("result = %+v, want unhandled", result)
			}
			if result.Code != tc.code {
				t.Fatalf("Code = %q, want %q", result.Code, tc.code)
			}
			if result.Message == "" {
				t.Fatal("missing message")
			}
		})
	}

	result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "gone"})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("unknown action result = %+v", result)
	}
	result = bridge.HandleAction(Action{Type: ActionActivate})
	if result.Handled || result.Code != EventCodeNoFocus {
		t.Fatalf("no-focus action result = %+v", result)
	}

	delivered, err := bridge.Flush(context.Background())
	if delivered != 0 || err != nil {
		t.Fatalf("Flush = (%d, %v), want (0, nil)", delivered, err)
	}
}

func TestBridgeZeroValueSafe(t *testing.T) {
	var bridge Bridge
	if bridge.Focus() != nil || bridge.Actions() != nil || bridge.Announcer() != nil {
		t.Fatal("zero bridge accessors returned non-nil managers")
	}

	if got := bridge.HandleKey(KeyEvent{Key: KeyTab}); got.Handled || got.Code != EventCodeNoFocusable {
		t.Fatalf("zero bridge Tab = %+v", got)
	}
	if got := bridge.HandleKey(KeyEvent{Key: KeyEnter}); got.Handled || got.Code != EventCodeNoFocus {
		t.Fatalf("zero bridge Enter = %+v", got)
	}
	if got := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "x"}); got.Handled || got.Code != ResultCodeUnknownNode {
		t.Fatalf("zero bridge action = %+v", got)
	}
	if delivered, err := bridge.Flush(context.Background()); delivered != 0 || err != nil {
		t.Fatalf("zero bridge Flush = (%d, %v)", delivered, err)
	}

	var nilBridge *Bridge
	if got := nilBridge.HandleKey(KeyEvent{Key: KeyTab}); got.Handled || got.Code == "" {
		t.Fatalf("nil bridge Tab = %+v", got)
	}
	if got := nilBridge.HandleAction(Action{Type: ActionActivate}); got.Handled || got.Code == "" {
		t.Fatalf("nil bridge action = %+v", got)
	}
	if delivered, err := nilBridge.Flush(context.Background()); delivered != 0 || err != nil {
		t.Fatalf("nil bridge Flush = (%d, %v)", delivered, err)
	}
}

func TestBridgeTabNavigation(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	want := []string{"ok", "unlabeled", "check", "slider", "field"}
	for index, id := range want {
		result := bridge.HandleKey(KeyEvent{Key: KeyTab})
		if !result.Handled {
			t.Fatalf("Tab #%d not handled: %+v", index, result)
		}
		if result.Focused != id {
			t.Fatalf("Tab #%d focused %q, want %q", index, result.Focused, id)
		}
		if got := bridge.Focus().Focused(); got != id {
			t.Fatalf("manager focus = %q, want %q", got, id)
		}
	}

	// End of the order without wrap stays on the last node but still consumes
	// the key.
	result := bridge.HandleKey(KeyEvent{Key: KeyTab})
	if !result.Handled || result.Focused != "field" {
		t.Fatalf("Tab at end = %+v", result)
	}
	result = bridge.HandleKey(KeyEvent{Key: KeyTab, Shift: true})
	if !result.Handled || result.Focused != "slider" {
		t.Fatalf("Shift+Tab = %+v", result)
	}

	wrapped := NewBridge(bridgeTree(), nil, WithBridgeWrap(true))
	wrapped.Focus().Focus("field")
	if result := wrapped.HandleKey(KeyEvent{Key: KeyTab}); !result.Handled || result.Focused != "ok" {
		t.Fatalf("wrapped Tab = %+v", result)
	}
	if result := wrapped.HandleKey(KeyEvent{Key: KeyTab, Shift: true}); !result.Handled || result.Focused != "field" {
		t.Fatalf("wrapped Shift+Tab = %+v", result)
	}
}

func TestBridgeHomeEnd(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	bridge.Focus().Focus("check")

	if result := bridge.HandleKey(KeyEvent{Key: KeyHome}); !result.Handled || result.Focused != "ok" {
		t.Fatalf("Home = %+v", result)
	}
	if result := bridge.HandleKey(KeyEvent{Key: KeyEnd}); !result.Handled || result.Focused != "field" {
		t.Fatalf("End = %+v", result)
	}
	if result := bridge.HandleKey(KeyEvent{Key: KeyHome}); !result.Handled || result.Focused != "ok" {
		t.Fatalf("Home again = %+v", result)
	}
}

func TestBridgeArrowNavigation(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	bridge.Focus().Focus("check")

	steps := []struct {
		key  Key
		want string
	}{
		{KeyRight, "slider"},
		{KeyDown, "field"},
		{KeyDown, "field"},
		{KeyLeft, "slider"},
		{KeyUp, "check"},
		{KeyLeft, "unlabeled"},
		{KeyUp, "ok"},
		{KeyUp, "ok"},
	}
	for index, step := range steps {
		result := bridge.HandleKey(KeyEvent{Key: step.key})
		if !result.Handled {
			t.Fatalf("step #%d (%s) not handled: %+v", index, step.key, result)
		}
		if result.Focused != step.want {
			t.Fatalf("step #%d (%s) focused %q, want %q", index, step.key, result.Focused, step.want)
		}
	}
}

func TestBridgeArrowAdjustsSlider(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	slider := bridge.Actions().Node("slider")
	if slider == nil {
		t.Fatal("slider node missing")
	}

	adjust := func(action Action) Result {
		current, err := strconv.Atoi(slider.Value)
		if err != nil {
			return Result{Code: "bad-value"}
		}
		if action.Type == ActionIncrement {
			slider.Value = strconv.Itoa(current + action.Delta)
		} else {
			slider.Value = strconv.Itoa(current - action.Delta)
		}
		return Result{Handled: true}
	}
	bridge.Actions().Register("slider", ActionIncrement, adjust)
	bridge.Actions().Register("slider", ActionDecrement, adjust)
	bridge.Focus().Focus("slider")

	result := bridge.HandleKey(KeyEvent{Key: KeyRight})
	if !result.Handled || result.Focused != "slider" {
		t.Fatalf("Right on slider = %+v", result)
	}
	if result.Action == nil || result.Action.Action != ActionIncrement {
		t.Fatalf("Right action = %+v, want increment", result.Action)
	}
	if slider.Value != "6" {
		t.Fatalf("slider value = %q, want 6", slider.Value)
	}
	if got := bridge.Focus().Focused(); got != "slider" {
		t.Fatalf("focus moved to %q, want slider", got)
	}

	result = bridge.HandleKey(KeyEvent{Key: KeyDown})
	if !result.Handled || result.Action == nil || result.Action.Action != ActionDecrement {
		t.Fatalf("Down on slider = %+v", result)
	}
	if slider.Value != "5" {
		t.Fatalf("slider value = %q, want 5", slider.Value)
	}

	want := []string{"Volume 6", "Volume 5"}
	if got := announcementTexts(bridge.Announcer().Drain()); !equalStrings(got, want) {
		t.Fatalf("announcements = %v, want %v", got, want)
	}
}

func TestBridgeArrowFallsBackWhenAdjustmentDeclined(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	bridge.Focus().Focus("slider")

	result := bridge.HandleKey(KeyEvent{Key: KeyRight})
	if !result.Handled || result.Focused != "field" {
		t.Fatalf("declined slider adjustment = %+v, want focus on field", result)
	}
	if result.Action != nil {
		t.Fatalf("declined adjustment exposed action %+v", result.Action)
	}
	if got := bridge.Focus().Focused(); got != "field" {
		t.Fatalf("focus = %q, want field", got)
	}
}

func TestBridgeActivationKeys(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	calls := 0
	bridge.Actions().Register("ok", ActionActivate, func(Action) Result {
		calls++
		return Result{Handled: true}
	})

	if result := bridge.HandleKey(KeyEvent{Key: KeyEnter}); result.Handled || result.Code != EventCodeNoFocus {
		t.Fatalf("Enter without focus = %+v", result)
	}

	bridge.Focus().Focus("ok")
	result := bridge.HandleKey(KeyEvent{Key: KeyEnter})
	if !result.Handled || result.Focused != "ok" {
		t.Fatalf("Enter = %+v", result)
	}
	if result.Action == nil || !result.Action.Handled || result.Action.Action != ActionActivate {
		t.Fatalf("Enter action = %+v", result.Action)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	if result := bridge.HandleKey(KeyEvent{Key: KeySpace}); !result.Handled {
		t.Fatalf("Space = %+v", result)
	}
	if result := bridge.HandleKey(KeyEvent{Key: Key(" ")}); !result.Handled {
		t.Fatalf("literal space = %+v", result)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}

	bridge.Focus().Focus("check")
	result = bridge.HandleKey(KeyEvent{Key: KeyEnter})
	if result.Handled || result.Code != ResultCodeNoHandler {
		t.Fatalf("unhandled activation = %+v", result)
	}
	if result.Action == nil || result.Action.Handled {
		t.Fatalf("unhandled activation action = %+v", result.Action)
	}
}

func TestBridgeEscapeDismiss(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	dismissed := ""
	bridge.Actions().Register("ok", ActionDismiss, func(action Action) Result {
		dismissed = action.NodeID
		return Result{Handled: true}
	})
	bridge.Focus().Focus("ok")

	result := bridge.HandleKey(KeyEvent{Key: KeyEscape})
	if !result.Handled || result.Focused != "ok" {
		t.Fatalf("Escape = %+v", result)
	}
	if dismissed != "ok" {
		t.Fatalf("dismissed = %q, want ok", dismissed)
	}
	if result.Action == nil || result.Action.Action != ActionDismiss {
		t.Fatalf("Escape action = %+v", result.Action)
	}
}

func TestBridgeBackspaceClearsTextInput(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	field := bridge.Actions().Node("field")
	calls := 0
	bridge.Actions().Register("field", ActionSetValue, func(action Action) Result {
		calls++
		field.Value = action.Value
		return Result{Handled: true}
	})
	field.Value = "Ada"
	bridge.Focus().Focus("field")

	result := bridge.HandleKey(KeyEvent{Key: KeyBackspace})
	if !result.Handled || result.Focused != "field" {
		t.Fatalf("Backspace = %+v", result)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if field.Value != "" {
		t.Fatalf("field value = %q, want empty", field.Value)
	}
	if result.Action == nil || result.Action.Action != ActionSetValue {
		t.Fatalf("Backspace action = %+v", result.Action)
	}

	drained := bridge.Announcer().Drain()
	if len(drained) != 1 || drained[0].Text != "Name cleared" || drained[0].NodeID != "field" {
		t.Fatalf("announcements = %+v", drained)
	}

	bridge.Focus().Focus("ok")
	result = bridge.HandleKey(KeyEvent{Key: KeyBackspace})
	if result.Handled || result.Code != EventCodeUnsupportedKey {
		t.Fatalf("Backspace on button = %+v", result)
	}
	if calls != 1 {
		t.Fatalf("Backspace on button dispatched a handler, calls = %d", calls)
	}

	bridge.Focus().Blur()
	if result := bridge.HandleKey(KeyEvent{Key: KeyBackspace}); result.Handled || result.Code != EventCodeNoFocus {
		t.Fatalf("Backspace without focus = %+v", result)
	}
}

func TestBridgeFocusAnnouncements(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)

	result := bridge.HandleKey(KeyEvent{Key: KeyTab})
	if result.Focused != "ok" {
		t.Fatalf("focus = %q, want ok", result.Focused)
	}
	drained := bridge.Announcer().Drain()
	if len(drained) != 1 {
		t.Fatalf("announcements = %+v, want one", drained)
	}
	if drained[0].Text != "OK focused" || drained[0].NodeID != "ok" || drained[0].Politeness != LivePolite {
		t.Fatalf("announcement = %+v", drained[0])
	}

	// Moving to an unlabeled node stays quiet.
	if result := bridge.HandleKey(KeyEvent{Key: KeyTab}); result.Focused != "unlabeled" {
		t.Fatalf("focus = %q, want unlabeled", result.Focused)
	}
	if got := bridge.Announcer().Len(); got != 0 {
		t.Fatalf("announcements for unlabeled node = %d, want 0", got)
	}

	if result := bridge.HandleKey(KeyEvent{Key: KeyTab}); result.Focused != "check" {
		t.Fatalf("focus = %q, want check", result.Focused)
	}
	drained = bridge.Announcer().Drain()
	if len(drained) != 1 || drained[0].Text != "Check focused" {
		t.Fatalf("announcements = %+v, want Check focused", drained)
	}

	// Home from check moves back to ok and announces again.
	if result := bridge.HandleKey(KeyEvent{Key: KeyHome}); result.Focused != "ok" {
		t.Fatalf("focus = %q, want ok", result.Focused)
	}
	if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "OK focused" {
		t.Fatalf("Home announcement = %+v", drained)
	}
	// Home on the already-first node must not duplicate the announcement.
	bridge.HandleKey(KeyEvent{Key: KeyHome})
	if got := bridge.Announcer().Len(); got != 0 {
		t.Fatalf("duplicate Home announcement count = %d, want 0", got)
	}

	if result := bridge.HandleKey(KeyEvent{Key: KeyEnd}); result.Focused != "field" {
		t.Fatalf("focus = %q, want field", result.Focused)
	}
	if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Name focused" {
		t.Fatalf("End announcement = %+v", drained)
	}
	// Tab at the end stays on the same node and stays quiet.
	bridge.HandleKey(KeyEvent{Key: KeyTab})
	if got := bridge.Announcer().Len(); got != 0 {
		t.Fatalf("end-of-order announcement count = %d, want 0", got)
	}
	// Shift+Tab reaches the slider and announces it.
	if result := bridge.HandleKey(KeyEvent{Key: KeyTab, Shift: true}); result.Focused != "slider" {
		t.Fatalf("focus = %q, want slider", result.Focused)
	}
	if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Volume focused" {
		t.Fatalf("Shift+Tab announcement = %+v", drained)
	}

	quiet := NewBridge(bridgeTree(), nil, WithBridgeAnnounceFocus(false))
	quiet.HandleKey(KeyEvent{Key: KeyTab})
	if got := quiet.Announcer().Len(); got != 0 {
		t.Fatalf("focus announcements disabled but got %d", got)
	}
}

func TestBridgeDisabledAndMissingHandlers(t *testing.T) {
	tree := bridgeTree()
	bridge := NewBridge(tree, nil)
	bridge.Focus().Focus("ok")
	bridge.Actions().Node("ok").Disabled = true

	for _, key := range []Key{KeyEnter, KeySpace, KeyEscape} {
		result := bridge.HandleKey(KeyEvent{Key: key})
		if result.Handled || result.Code != ResultCodeDisabled {
			t.Fatalf("%s on disabled node = %+v", key, result)
		}
		if result.Action == nil || result.Action.Code != ResultCodeDisabled {
			t.Fatalf("%s action = %+v", key, result.Action)
		}
	}

	// A focus manager with no matching dispatcher nodes still returns a stable
	// code instead of panicking.
	missing := &Bridge{
		focus:         NewFocusManager(bridgeTree()),
		actions:       NewDispatcher(nil),
		announcer:     NewAnnouncer(4),
		announceFocus: true,
	}
	missing.focus.Focus("ok")
	result := missing.HandleKey(KeyEvent{Key: KeyEnter})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("missing dispatcher node = %+v", result)
	}

	// Disabled and unknown action targets.
	bridge = NewBridge(bridgeTree(), nil)
	if result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "off"}); result.Handled || result.Code != ResultCodeDisabled {
		t.Fatalf("disabled action = %+v", result)
	}
	if result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "ghost"}); result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("unknown action = %+v", result)
	}
	if result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "ok"}); result.Handled || result.Code != ResultCodeNoHandler {
		t.Fatalf("no-handler action = %+v", result)
	}
	if result := bridge.HandleAction(Action{Type: ActionType("bogus"), NodeID: "ok"}); result.Handled || result.Code != ResultCodeUnsupported {
		t.Fatalf("unsupported action = %+v", result)
	}
}

func TestBridgeUnsupportedKey(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	for _, key := range []Key{Key("F1"), ""} {
		result := bridge.HandleKey(KeyEvent{Key: key})
		if result.Handled || result.Code != EventCodeUnsupportedKey {
			t.Fatalf("key %q = %+v", key, result)
		}
		if result.Message == "" {
			t.Fatalf("key %q has no message", key)
		}
	}
}

func TestBridgeHandleAction(t *testing.T) {
	bridge := NewBridge(bridgeTree(), nil)
	field := bridge.Actions().Node("field")
	bridge.Actions().Register("field", ActionSetValue, func(action Action) Result {
		field.Value = action.Value
		return Result{Handled: true}
	})
	bridge.Focus().Focus("field")

	result := bridge.HandleAction(Action{Type: ActionSetValue, Value: "Ada"})
	if !result.Handled || result.Focused != "field" {
		t.Fatalf("focused setValue = %+v", result)
	}
	if result.Action == nil || result.Action.NodeID != "field" {
		t.Fatalf("focused setValue action = %+v", result.Action)
	}
	if field.Value != "Ada" {
		t.Fatalf("field value = %q, want Ada", field.Value)
	}
	if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Name: Ada" {
		t.Fatalf("setValue announcement = %+v", drained)
	}

	// An explicit target does not require focus.
	bridge.Focus().Blur()
	result = bridge.HandleAction(Action{Type: ActionSetValue, NodeID: "field", Value: "Grace"})
	if !result.Handled || result.Focused != "" {
		t.Fatalf("explicit setValue = %+v", result)
	}
	if field.Value != "Grace" {
		t.Fatalf("field value = %q, want Grace", field.Value)
	}
	if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Name: Grace" {
		t.Fatalf("explicit setValue announcement = %+v", drained)
	}

	result = bridge.HandleAction(Action{Type: ActionSetValue, Value: "nobody"})
	if result.Handled || result.Code != EventCodeNoFocus {
		t.Fatalf("setValue without focus = %+v", result)
	}
}

func TestBridgeHandleActionAnnouncements(t *testing.T) {
	t.Run("toggle", func(t *testing.T) {
		bridge := NewBridge(bridgeTree(), nil)
		check := bridge.Actions().Node("check")
		bridge.Actions().Register("check", ActionToggle, func(Action) Result {
			check.Checked = !check.Checked
			return Result{Handled: true}
		})

		if result := bridge.HandleAction(Action{Type: ActionToggle, NodeID: "check"}); !result.Handled {
			t.Fatalf("toggle = %+v", result)
		}
		if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Check checked" {
			t.Fatalf("checked announcement = %+v", drained)
		}
		if result := bridge.HandleAction(Action{Type: ActionToggle, NodeID: "check"}); !result.Handled {
			t.Fatalf("second toggle = %+v", result)
		}
		if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Check unchecked" {
			t.Fatalf("unchecked announcement = %+v", drained)
		}
	})

	t.Run("increment", func(t *testing.T) {
		bridge := NewBridge(bridgeTree(), nil)
		slider := bridge.Actions().Node("slider")
		bridge.Actions().Register("slider", ActionIncrement, func(action Action) Result {
			slider.Value = strconv.Itoa(5 + action.Delta)
			return Result{Handled: true}
		})
		if result := bridge.HandleAction(Action{Type: ActionIncrement, NodeID: "slider", Delta: 1}); !result.Handled {
			t.Fatalf("increment = %+v", result)
		}
		if drained := bridge.Announcer().Drain(); len(drained) != 1 || drained[0].Text != "Volume 6" {
			t.Fatalf("increment announcement = %+v", drained)
		}
	})

	t.Run("unlabeled and quiet actions", func(t *testing.T) {
		bridge := NewBridge(bridgeTree(), nil)
		unlabeled := bridge.Actions().Node("unlabeled")
		bridge.Actions().Register("unlabeled", ActionSetValue, func(action Action) Result {
			unlabeled.Value = action.Value
			return Result{Handled: true}
		})
		if result := bridge.HandleAction(Action{Type: ActionSetValue, NodeID: "unlabeled", Value: "x"}); !result.Handled {
			t.Fatalf("unlabeled setValue = %+v", result)
		}
		if got := bridge.Announcer().Len(); got != 0 {
			t.Fatalf("unlabeled announcement count = %d, want 0", got)
		}

		bridge.Actions().Register("ok", ActionActivate, func(Action) Result {
			return Result{Handled: true}
		})
		if result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "ok"}); !result.Handled {
			t.Fatalf("activate = %+v", result)
		}
		if got := bridge.Announcer().Len(); got != 0 {
			t.Fatalf("activation announcement count = %d, want 0", got)
		}

		if result := bridge.HandleAction(Action{Type: ActionActivate, NodeID: "check"}); result.Handled {
			t.Fatalf("declined action = %+v", result)
		}
		if got := bridge.Announcer().Len(); got != 0 {
			t.Fatalf("failed action announcement count = %d, want 0", got)
		}
	})
}

func TestBridgeFlushDeliveryOrder(t *testing.T) {
	var batches [][]Announcement
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		batch := append([]Announcement(nil), announcements...)
		batches = append(batches, batch)
		return nil
	})
	bridge := NewBridge(nil, sink)

	bridge.Announcer().Announce("p1")
	bridge.Announcer().Assertive("a1")
	bridge.Announcer().Announce("p2")

	delivered, err := bridge.Flush(context.Background())
	if err != nil || delivered != 3 {
		t.Fatalf("Flush = (%d, %v), want (3, nil)", delivered, err)
	}
	if len(batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(batches))
	}
	want := []string{"a1", "p1", "p2"}
	if got := announcementTexts(batches[0]); !equalStrings(got, want) {
		t.Fatalf("delivery order = %v, want %v", got, want)
	}
	if got := bridge.Announcer().Len(); got != 0 {
		t.Fatalf("queue Len = %d, want 0", got)
	}

	delivered, err = bridge.Flush(context.Background())
	if err != nil || delivered != 0 {
		t.Fatalf("empty Flush = (%d, %v), want (0, nil)", delivered, err)
	}
	if len(batches) != 1 {
		t.Fatalf("empty Flush called the sink %d times, want 1 total", len(batches))
	}
}

func TestBridgeFlushBatches(t *testing.T) {
	var sizes []int
	var texts []string
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		sizes = append(sizes, len(announcements))
		for _, announcement := range announcements {
			texts = append(texts, announcement.Text)
		}
		return nil
	})
	total := DefaultFlushBatchSize + 8
	bridge := NewBridge(nil, sink, WithBridgeAnnouncerCapacity(total))
	for index := 0; index < total; index++ {
		bridge.Announcer().Announce(fmt.Sprintf("p%03d", index))
	}

	delivered, err := bridge.Flush(context.Background())
	if err != nil || delivered != total {
		t.Fatalf("Flush = (%d, %v), want (%d, nil)", delivered, err, total)
	}
	wantSizes := []int{DefaultFlushBatchSize, 8}
	if len(sizes) != len(wantSizes) {
		t.Fatalf("batch sizes = %v, want %v", sizes, wantSizes)
	}
	for index, want := range wantSizes {
		if sizes[index] != want {
			t.Fatalf("batch sizes = %v, want %v", sizes, wantSizes)
		}
	}
	for index, text := range texts {
		if want := fmt.Sprintf("p%03d", index); text != want {
			t.Fatalf("texts[%d] = %q, want %q", index, text, want)
		}
	}
}

func TestBridgeFlushNilSink(t *testing.T) {
	bridge := NewBridge(nil, nil)
	bridge.Announcer().Announce("p")
	delivered, err := bridge.Flush(context.Background())
	if delivered != 0 || err != nil {
		t.Fatalf("Flush = (%d, %v), want (0, nil)", delivered, err)
	}
	if got := bridge.Announcer().Len(); got != 1 {
		t.Fatalf("nil sink drained the queue, Len = %d", got)
	}
}

func TestBridgeFlushRequeuesOnError(t *testing.T) {
	sentinel := errors.New("sink unavailable")
	fail := true
	calls := 0
	var deliveredTexts []string
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		calls++
		if fail {
			return sentinel
		}
		for _, announcement := range announcements {
			deliveredTexts = append(deliveredTexts, announcement.Text)
		}
		return nil
	})
	bridge := NewBridge(nil, sink, WithBridgeAnnouncerCapacity(8))
	bridge.Announcer().Assertive("a1")
	bridge.Announcer().Announce("p1")
	bridge.Announcer().Announce("p2")

	delivered, err := bridge.Flush(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("Flush error = %v, want %v", err, sentinel)
	}
	if delivered != 0 {
		t.Fatalf("delivered = %d, want 0", delivered)
	}
	if calls != 1 {
		t.Fatalf("sink calls = %d, want 1", calls)
	}

	drained := bridge.Announcer().Drain()
	want := []string{"a1", "p1", "p2"}
	if got := announcementTexts(drained); !equalStrings(got, want) {
		t.Fatalf("re-queued order = %v, want %v", got, want)
	}
	if drained[0].Politeness != LiveAssertive || drained[1].Politeness != LivePolite {
		t.Fatalf("re-queued politeness = %q/%q", drained[0].Politeness, drained[1].Politeness)
	}
	for _, announcement := range drained {
		if !bridge.Announcer().AnnounceWith(announcement) {
			t.Fatalf("failed to re-queue %q", announcement.Text)
		}
	}

	fail = false
	delivered, err = bridge.Flush(context.Background())
	if err != nil || delivered != 3 {
		t.Fatalf("retry Flush = (%d, %v), want (3, nil)", delivered, err)
	}
	if want := []string{"a1", "p1", "p2"}; !equalStrings(deliveredTexts, want) {
		t.Fatalf("delivered texts = %v, want %v", deliveredTexts, want)
	}
}

func TestBridgeFlushPartialErrorRequeuesRemainder(t *testing.T) {
	sentinel := errors.New("second batch failed")
	calls := 0
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		calls++
		if calls == 2 {
			return sentinel
		}
		return nil
	})
	total := DefaultFlushBatchSize + 5
	bridge := NewBridge(nil, sink, WithBridgeAnnouncerCapacity(total))
	for index := 0; index < total; index++ {
		bridge.Announcer().Announce(fmt.Sprintf("p%03d", index))
	}

	delivered, err := bridge.Flush(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("Flush error = %v, want %v", err, sentinel)
	}
	if delivered != DefaultFlushBatchSize {
		t.Fatalf("delivered = %d, want %d", delivered, DefaultFlushBatchSize)
	}
	if calls != 2 {
		t.Fatalf("sink calls = %d, want 2", calls)
	}
	if got := bridge.Announcer().Len(); got != 5 {
		t.Fatalf("queue Len = %d, want 5", got)
	}

	drained := bridge.Announcer().Drain()
	want := make([]string, 5)
	for index := range want {
		want[index] = fmt.Sprintf("p%03d", DefaultFlushBatchSize+index)
	}
	if got := announcementTexts(drained); !equalStrings(got, want) {
		t.Fatalf("re-queued remainder = %v, want %v", got, want)
	}
}

func TestBridgeFlushNilContext(t *testing.T) {
	deliveredCount := 0
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		deliveredCount += len(announcements)
		return nil
	})
	bridge := NewBridge(nil, sink)
	bridge.Announcer().Announce("p")

	delivered, err := bridge.Flush(nil)
	if err != nil {
		t.Fatalf("Flush(nil) error = %v", err)
	}
	if delivered != 1 || deliveredCount != 1 {
		t.Fatalf("Flush(nil) delivered = %d, sink saw %d, want 1/1", delivered, deliveredCount)
	}
}

func TestBridgeFlushCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	called := false
	sink := SinkFunc(func(context.Context, []Announcement) error {
		called = true
		return nil
	})
	bridge := NewBridge(nil, sink)
	bridge.Announcer().Announce("p")

	delivered, err := bridge.Flush(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush error = %v, want context.Canceled", err)
	}
	if delivered != 0 {
		t.Fatalf("delivered = %d, want 0", delivered)
	}
	if called {
		t.Fatal("sink called with a canceled context")
	}
	if got := bridge.Announcer().Len(); got != 1 {
		t.Fatalf("queue Len = %d, want 1", got)
	}
}

func TestBridgeConcurrentHandleKeyAndFlush(t *testing.T) {
	var delivered atomic.Int64
	var batches atomic.Int64
	sink := SinkFunc(func(_ context.Context, announcements []Announcement) error {
		if len(announcements) == 0 {
			t.Error("sink received an empty batch")
		}
		delivered.Add(int64(len(announcements)))
		batches.Add(1)
		return nil
	})

	bridge := NewBridge(bridgeTree(), sink, WithBridgeAnnouncerCapacity(256))
	bridge.Actions().Register("ok", ActionActivate, func(Action) Result {
		return Result{Handled: true}
	})
	bridge.Actions().Register("slider", ActionIncrement, func(Action) Result {
		return Result{Handled: true}
	})
	bridge.Actions().Register("slider", ActionDecrement, func(Action) Result {
		return Result{Handled: true}
	})
	bridge.Focus().Focus("ok")

	keys := []Key{
		KeyTab, KeyTab, KeyHome, KeyEnd, KeyLeft, KeyRight, KeyUp, KeyDown,
		KeyEnter, KeySpace, KeyEscape, KeyBackspace,
	}

	var waitGroup sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < 100; iteration++ {
				bridge.HandleKey(KeyEvent{Key: keys[(worker+iteration)%len(keys)]})
			}
		}(worker)
	}
	for worker := 0; worker < 4; worker++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for iteration := 0; iteration < 50; iteration++ {
				if _, err := bridge.Flush(context.Background()); err != nil {
					t.Errorf("Flush: %v", err)
					return
				}
			}
		}()
	}
	waitGroup.Wait()

	if _, err := bridge.Flush(context.Background()); err != nil {
		t.Fatalf("final Flush: %v", err)
	}
	if got := bridge.Announcer().Len(); got != 0 {
		t.Fatalf("final queue Len = %d, want 0", got)
	}
	if delivered.Load() > 0 && batches.Load() == 0 {
		t.Fatal("delivered announcements without a sink batch")
	}
}
