package a11y

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func actionTree() *Node {
	return Extract(makeNode("root", "Column", nil,
		makeNode("ok", "Button", map[string]interface{}{"text": "OK"}),
		makeNode("off", "Button", map[string]interface{}{"text": "Off", "disabled": true}),
		makeNode("check", "Checkbox", map[string]interface{}{"text": "Check"}),
		makeNode("field", "TextInput", map[string]interface{}{"ariaLabel": "Name"}),
	))
}

func TestDispatcherNoHandler(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"})
	if result.Handled || result.OK() {
		t.Fatalf("result = %+v, want unhandled", result)
	}
	if result.Code != ResultCodeNoHandler {
		t.Fatalf("Code = %q, want %q", result.Code, ResultCodeNoHandler)
	}
	if result.Action != ActionActivate || result.NodeID != "ok" {
		t.Fatalf("result metadata = %+v", result)
	}
	if result.Message == "" {
		t.Fatal("missing human-readable message")
	}
}

func TestDispatcherUnknownNodeAndNilDispatcher(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ghost"})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("unknown node result = %+v", result)
	}

	empty := NewDispatcher(nil)
	result = empty.Dispatch(Action{Type: ActionActivate, NodeID: "ghost"})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("nil tree result = %+v", result)
	}

	var nilDispatcher *Dispatcher
	result = nilDispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("nil dispatcher result = %+v", result)
	}
	if nilDispatcher.Node("ok") != nil {
		t.Fatal("nil dispatcher Node lookup returned a node")
	}

	result = dispatcher.Dispatch(Action{Type: ActionActivate})
	if result.Handled || result.Code != ResultCodeUnknownNode {
		t.Fatalf("empty node ID result = %+v", result)
	}
}

func TestDispatcherDisabledRejectsActions(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	called := false
	dispatcher.Register("off", ActionActivate, func(Action) Result {
		called = true
		return Result{Handled: true}
	})
	dispatcher.RegisterRole(RoleButton, ActionFocus, func(Action) Result {
		called = true
		return Result{Handled: true}
	})

	result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "off"})
	if result.Handled || result.Code != ResultCodeDisabled {
		t.Fatalf("disabled activate result = %+v", result)
	}
	result = dispatcher.Dispatch(Action{Type: ActionFocus, NodeID: "off"})
	if result.Handled || result.Code != ResultCodeDisabled {
		t.Fatalf("disabled focus result = %+v", result)
	}
	if called {
		t.Fatal("handler ran for a disabled node")
	}
}

func TestDispatcherByIDAndRole(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	var calls []string
	dispatcher.Register("ok", ActionActivate, func(action Action) Result {
		calls = append(calls, "id:"+string(action.Type))
		return Result{Handled: true}
	})
	dispatcher.RegisterRole(RoleButton, ActionFocus, func(action Action) Result {
		calls = append(calls, "role:"+action.NodeID)
		return Result{Handled: true}
	})

	if result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"}); !result.Handled {
		t.Fatalf("ID dispatch = %+v", result)
	}
	if result := dispatcher.Dispatch(Action{Type: ActionFocus, NodeID: "ok"}); !result.Handled {
		t.Fatalf("role dispatch = %+v", result)
	}
	want := []string{"id:activate", "role:ok"}
	if len(calls) != len(want) || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestDispatcherIDHandlerBeatsRoleHandler(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	called := ""
	dispatcher.RegisterRole(RoleButton, ActionActivate, func(Action) Result {
		called = "role"
		return Result{Handled: true}
	})
	dispatcher.Register("ok", ActionActivate, func(Action) Result {
		called = "id"
		return Result{Handled: true}
	})
	if result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"}); !result.Handled {
		t.Fatalf("dispatch = %+v", result)
	}
	if called != "id" {
		t.Fatalf("called = %q, want id", called)
	}
}

func TestDispatcherLastRegistrationWins(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	calls := 0
	dispatcher.Register("ok", ActionActivate, func(Action) Result {
		calls++
		return Result{Handled: true, Message: "first"}
	})
	dispatcher.Register("ok", ActionActivate, func(Action) Result {
		calls += 10
		return Result{Handled: true, Message: "second"}
	})
	result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"})
	if !result.Handled {
		t.Fatalf("dispatch = %+v", result)
	}
	if calls != 10 {
		t.Fatalf("calls = %d, want 10 (last handler wins)", calls)
	}
	if result.Message != "" {
		// Success clears handler messages by design.
		t.Fatalf("success message = %q, want empty", result.Message)
	}
}

func TestDispatcherClickIsActivateAlias(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	var seen ActionType
	dispatcher.Register("ok", ActionActivate, func(action Action) Result {
		seen = action.Type
		return Result{Handled: true}
	})
	result := dispatcher.Dispatch(Action{Type: ActionClick, NodeID: "ok"})
	if !result.Handled {
		t.Fatalf("click dispatch = %+v", result)
	}
	if seen != ActionActivate || result.Action != ActionActivate {
		t.Fatalf("seen/action = %q/%q, want activate", seen, result.Action)
	}
}

func TestDispatcherSetValueAndToggleSemantics(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	dispatcher.Register("field", ActionSetValue, func(action Action) Result {
		if node := dispatcher.Node("field"); node != nil {
			node.Value = action.Value
		}
		return Result{Handled: true}
	})
	dispatcher.Register("check", ActionToggle, func(action Action) Result {
		if node := dispatcher.Node("check"); node != nil {
			node.Checked = !node.Checked
		}
		return Result{Handled: true}
	})

	result := dispatcher.Dispatch(Action{Type: ActionSetValue, NodeID: "field", Value: "Ada"})
	if !result.Handled {
		t.Fatalf("setValue = %+v", result)
	}
	if got := dispatcher.Node("field").Value; got != "Ada" {
		t.Fatalf("field value = %q, want Ada", got)
	}

	checkbox := dispatcher.Node("check")
	if checkbox.Checked {
		t.Fatal("checkbox unexpectedly checked before toggle")
	}
	if result := dispatcher.Dispatch(Action{Type: ActionToggle, NodeID: "check"}); !result.Handled {
		t.Fatalf("toggle = %+v", result)
	}
	if !checkbox.Checked {
		t.Fatal("toggle did not check the checkbox")
	}
	dispatcher.Dispatch(Action{Type: ActionToggle, NodeID: "check"})
	if checkbox.Checked {
		t.Fatal("second toggle did not uncheck the checkbox")
	}
}

func TestDispatcherIncrementDecrementDelta(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	counter := 10
	dispatcher.Register("ok", ActionIncrement, func(action Action) Result {
		counter += action.Delta
		return Result{Handled: true}
	})
	dispatcher.Register("ok", ActionDecrement, func(action Action) Result {
		counter -= action.Delta
		return Result{Handled: true}
	})
	if result := dispatcher.Dispatch(Action{Type: ActionIncrement, NodeID: "ok", Delta: 5}); !result.Handled {
		t.Fatalf("increment = %+v", result)
	}
	if result := dispatcher.Dispatch(Action{Type: ActionDecrement, NodeID: "ok", Delta: 3}); !result.Handled {
		t.Fatalf("decrement = %+v", result)
	}
	if counter != 12 {
		t.Fatalf("counter = %d, want 12", counter)
	}
}

func TestDispatcherUnsupportedAndUnhandled(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	result := dispatcher.Dispatch(Action{Type: ActionType("bogus"), NodeID: "ok"})
	if result.Handled || result.Code != ResultCodeUnsupported {
		t.Fatalf("unsupported result = %+v", result)
	}

	dispatcher.Register("ok", ActionDismiss, func(Action) Result {
		return Result{} // handler declines
	})
	result = dispatcher.Dispatch(Action{Type: ActionDismiss, NodeID: "ok"})
	if result.Handled || result.Code != ResultCodeNoHandler {
		t.Fatalf("declined handler result = %+v", result)
	}
	if result.Message == "" {
		t.Fatal("declined handler result has no message")
	}
}

func TestDispatcherRegistrationValidation(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	handler := func(Action) Result { return Result{Handled: true} }
	if dispatcher.Register("", ActionActivate, handler) {
		t.Fatal("Register accepted an empty node ID")
	}
	if dispatcher.Register("ok", ActionActivate, nil) {
		t.Fatal("Register accepted a nil handler")
	}
	if dispatcher.Register("ok", ActionType("bogus"), handler) {
		t.Fatal("Register accepted an invalid action")
	}
	if dispatcher.RegisterRole(RoleButton, ActionActivate, nil) {
		t.Fatal("RegisterRole accepted a nil handler")
	}
	if dispatcher.RegisterRole(RoleButton, ActionType("bogus"), handler) {
		t.Fatal("RegisterRole accepted an invalid action")
	}
	if !dispatcher.Register("ok", ActionActivate, handler) {
		t.Fatal("Register rejected a valid registration")
	}
	if !dispatcher.RegisterRole(RoleButton, ActionActivate, handler) {
		t.Fatal("RegisterRole rejected a valid registration")
	}

	var nilDispatcher *Dispatcher
	if nilDispatcher.Register("ok", ActionActivate, handler) {
		t.Fatal("nil dispatcher Register succeeded")
	}
	if nilDispatcher.RegisterRole(RoleButton, ActionActivate, handler) {
		t.Fatal("nil dispatcher RegisterRole succeeded")
	}
}

func TestDispatcherConcurrentUse(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	var count int64
	dispatcher.Register("ok", ActionActivate, func(Action) Result {
		atomic.AddInt64(&count, 1)
		return Result{Handled: true}
	})
	dispatcher.RegisterRole(RoleButton, ActionFocus, func(Action) Result {
		atomic.AddInt64(&count, 1)
		return Result{Handled: true}
	})

	const workers = 16
	const perWorker = 50
	var waitGroup sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < perWorker; iteration++ {
				action := ActionActivate
				if (worker+iteration)%2 == 0 {
					action = ActionFocus
				}
				result := dispatcher.Dispatch(Action{Type: action, NodeID: "ok"})
				if !result.Handled {
					t.Errorf("worker %d dispatch = %+v", worker, result)
					return
				}
			}
		}(worker)
	}
	waitGroup.Wait()
	if got, want := atomic.LoadInt64(&count), int64(workers*perWorker); got != want {
		t.Fatalf("handled = %d, want %d", got, want)
	}
}

func TestDispatcherHandlerMayReenter(t *testing.T) {
	dispatcher := NewDispatcher(actionTree())
	dispatcher.Register("ok", ActionActivate, func(Action) Result {
		// Must not deadlock while Dispatch holds an internal lock.
		dispatcher.Register("ok", ActionFocus, func(Action) Result {
			return Result{Handled: true}
		})
		return Result{Handled: true}
	})
	if result := dispatcher.Dispatch(Action{Type: ActionActivate, NodeID: "ok"}); !result.Handled {
		t.Fatalf("outer dispatch = %+v", result)
	}
	if result := dispatcher.Dispatch(Action{Type: ActionFocus, NodeID: "ok"}); !result.Handled {
		t.Fatalf("inner dispatch = %+v", result)
	}
}

func TestActionTypeStringFormatting(t *testing.T) {
	if got := fmt.Sprintf("%s", ActionSetValue); got != "setValue" {
		t.Fatalf("ActionSetValue = %q", got)
	}
}
