package web

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/ui/a11y"
	"github.com/joysriramsarkar/alap-framework/web/sse"
)

func TestRenderAccessibleHTMLRoleMapping(t *testing.T) {
	cases := []struct {
		name string
		role a11y.Role
		want []string
	}{
		{"none", a11y.RoleNone, []string{`<div`, `role="none"`, `data-alap-a11y-role="none"`}},
		{"generic", a11y.RoleGeneric, []string{`<div`, `role="generic"`, `data-alap-a11y-role="generic"`}},
		{"text", a11y.RoleText, []string{`<span`, `data-alap-a11y-role="text"`, `>Label<`}},
		{"heading", a11y.RoleHeading, []string{`<h2`, `role="heading"`, `aria-level="2"`, `>Label<`}},
		{"button", a11y.RoleButton, []string{`<button type="button"`, `role="button"`, `>Label<`}},
		{"textbox", a11y.RoleTextInput, []string{`<input type="text"`, `role="textbox"`, `aria-label="Label"`}},
		{"image", a11y.RoleImage, []string{`<img alt="Label"`, `data-alap-a11y-role="image"`}},
		{"separator", a11y.RoleSeparator, []string{`<hr`, `role="separator"`, `data-alap-a11y-role="separator"`}},
		{"group", a11y.RoleGroup, []string{`<div`, `role="group"`}},
		{"checkbox", a11y.RoleCheckbox, []string{`role="checkbox"`, `aria-checked="false"`}},
		{"switch", a11y.RoleSwitch, []string{`role="switch"`, `aria-checked="false"`}},
		{"link", a11y.RoleLink, []string{`<a`, `role="link"`, `>Label<`}},
		{"slider", a11y.RoleSlider, []string{`role="slider"`, `aria-label="Label"`}},
		{"progressbar", a11y.RoleProgressBar, []string{`role="progressbar"`, `aria-label="Label"`}},
		{"list", a11y.RoleList, []string{`<ul`, `role="list"`}},
		{"listitem", a11y.RoleListItem, []string{`<li`, `role="listitem"`, `>Label<`}},
		{"tab", a11y.RoleTab, []string{`role="tab"`, `aria-selected="false"`}},
		{"dialog", a11y.RoleDialog, []string{`role="dialog"`, `aria-label="Label"`}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RenderAccessibleHTML(&a11y.Node{Role: tc.role, Label: "Label"})
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("role %q output %q does not contain %q", tc.role, out, want)
				}
			}
			if strings.Contains(out, "<script") {
				t.Errorf("role %q rendered raw script markup: %q", tc.role, out)
			}
		})
	}
}

func TestRenderAccessibleHTMLHeadingLevels(t *testing.T) {
	for level := 1; level <= 6; level++ {
		out := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleHeading, Level: level, Label: "H"})
		wantTag := "<h" + string(rune('0'+level))
		if !strings.Contains(out, wantTag) {
			t.Errorf("level %d: expected %q in %q", level, wantTag, out)
		}
		wantLevel := `aria-level="` + string(rune('0'+level)) + `"`
		if !strings.Contains(out, wantLevel) {
			t.Errorf("level %d: expected %q in %q", level, wantLevel, out)
		}
	}

	for _, tc := range []struct {
		level int
		tag   string
	}{
		{0, "<h2"},
		{-3, "<h2"},
		{7, "<h6"},
		{99, "<h6"},
	} {
		out := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleHeading, Level: tc.level, Label: "H"})
		if !strings.Contains(out, tc.tag) {
			t.Errorf("level %d: expected %q in %q", tc.level, tc.tag, out)
		}
	}
}

func TestRenderAccessibleHTMLStatesAndDescriptions(t *testing.T) {
	node := &a11y.Node{
		ID:          "accept",
		Role:        a11y.RoleCheckbox,
		Label:       "Accept terms",
		Description: "Required before continuing",
		Hint:        "Press space to toggle",
		Disabled:    true,
		Selected:    true,
		Checked:     true,
		Hidden:      true,
		Focusable:   true,
	}
	out := RenderAccessibleHTML(node)

	for _, want := range []string{
		`id="accept"`,
		`aria-label="Accept terms"`,
		`aria-description="Required before continuing"`,
		`title="Press space to toggle"`,
		`aria-disabled="true"`,
		`aria-selected="true"`,
		`aria-checked="true"`,
		`aria-hidden="true"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "tabindex") {
		t.Errorf("hidden/disabled node must not be in tab order: %q", out)
	}
}

func TestRenderAccessibleHTMLTabIndex(t *testing.T) {
	tests := []struct {
		name       string
		node       *a11y.Node
		want       string
		wantAbsent bool
	}{
		{"native button needs no tabindex", &a11y.Node{Role: a11y.RoleButton, Label: "Go", Focusable: true}, "", true},
		{"native input needs no tabindex", &a11y.Node{Role: a11y.RoleTextInput, Label: "Name", Focusable: true}, "", true},
		{"div checkbox becomes focusable", &a11y.Node{Role: a11y.RoleCheckbox, Label: "Check", Focusable: true}, `tabindex="0"`, false},
		{"link without href becomes focusable", &a11y.Node{Role: a11y.RoleLink, Label: "Link", Focusable: true}, `tabindex="0"`, false},
		{"explicit zero tabindex", &a11y.Node{Role: a11y.RoleGroup, HasTabIndex: true, TabIndex: 0}, `tabindex="0"`, false},
		{"positive tabindex", &a11y.Node{Role: a11y.RoleCheckbox, HasTabIndex: true, TabIndex: 3}, `tabindex="3"`, false},
		{"negative tabindex omitted", &a11y.Node{Role: a11y.RoleGroup, HasTabIndex: true, TabIndex: -1, Focusable: true}, "", true},
		{"explicit tabindex wins for native button", &a11y.Node{Role: a11y.RoleButton, HasTabIndex: true, TabIndex: 2, Focusable: true}, `tabindex="2"`, false},
		{"disabled focusable omitted", &a11y.Node{Role: a11y.RoleCheckbox, Disabled: true, Focusable: true}, "", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := RenderAccessibleHTML(tc.node)
			if tc.wantAbsent {
				if strings.Contains(out, "tabindex") {
					t.Errorf("expected no tabindex, got %q", out)
				}
				return
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("expected %q in %q", tc.want, out)
			}
		})
	}
}

func TestRenderAccessibleHTMLValues(t *testing.T) {
	numeric := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleSlider, Label: "Volume", Value: "42.5"})
	if !strings.Contains(numeric, `aria-valuenow="42.5"`) {
		t.Errorf("numeric value missing aria-valuenow: %q", numeric)
	}
	if strings.Contains(numeric, "aria-valuetext") {
		t.Errorf("numeric value should not use aria-valuetext: %q", numeric)
	}

	textual := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleProgressBar, Label: "Upload", Value: "72 percent"})
	if !strings.Contains(textual, `aria-valuetext="72 percent"`) {
		t.Errorf("textual value missing aria-valuetext: %q", textual)
	}
	if strings.Contains(textual, "aria-valuenow") {
		t.Errorf("textual value should not use aria-valuenow: %q", textual)
	}

	input := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleTextInput, Label: "Query", Value: `<x>`})
	if !strings.Contains(input, `value="&lt;x&gt;"`) {
		t.Errorf("input value not escaped: %q", input)
	}
}

func TestRenderAccessibleHTMLEscaping(t *testing.T) {
	node := &a11y.Node{
		ID:          `x" data-owner="evil`,
		Role:        a11y.RoleGeneric,
		Label:       `<script>alert("x")</script>`,
		Description: `"quoted" & <tag>`,
		Hint:        `'single'`,
	}
	out := RenderAccessibleHTML(node)

	if strings.Contains(out, "<script") {
		t.Fatalf("raw script markup escaped incorrectly: %q", out)
	}
	if strings.Contains(out, `data-owner="evil"`) {
		t.Fatalf("attribute injection was not escaped: %q", out)
	}
	for _, want := range []string{
		`&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`,
		`id="x&#34; data-owner=&#34;evil"`,
		`aria-description="&#34;quoted&#34; &amp; &lt;tag&gt;"`,
		`title="&#39;single&#39;"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing escaped form %q in %q", want, out)
		}
	}
}

func TestRenderAccessibleHTMLNilEmptyAndCycles(t *testing.T) {
	if got := RenderAccessibleHTML(nil); got != "" {
		t.Fatalf("nil root must render nothing, got %q", got)
	}

	empty := RenderAccessibleHTML(&a11y.Node{})
	if empty == "" || !strings.Contains(empty, `data-alap-a11y-role="generic"`) {
		t.Fatalf("empty node must render a deterministic generic element, got %q", empty)
	}

	a := &a11y.Node{ID: "a", Role: a11y.RoleGroup}
	b := &a11y.Node{ID: "b", Role: a11y.RoleGroup}
	a.Children = []*a11y.Node{b}
	b.Children = []*a11y.Node{a, nil}

	out := RenderAccessibleHTML(a)
	if strings.Count(out, `id="a"`) != 1 {
		t.Errorf("cycle rendered node a more than once: %q", out)
	}
	if strings.Count(out, `id="b"`) != 1 {
		t.Errorf("cycle rendered node b more than once: %q", out)
	}
	if strings.Contains(out, "%!") {
		t.Errorf("unexpected formatting artifact: %q", out)
	}
}

func TestRenderAccessibleHTMLGenericAvoidsDuplicateText(t *testing.T) {
	parent := &a11y.Node{
		Role:  a11y.RoleGeneric,
		Label: "Parent",
		Children: []*a11y.Node{
			{Role: a11y.RoleText, Label: "Child"},
		},
	}
	out := RenderAccessibleHTML(parent)
	if strings.Contains(out, ">Parent<") {
		t.Errorf("generic parent duplicated its label as visible text: %q", out)
	}
	if !strings.Contains(out, `aria-label="Parent"`) {
		t.Errorf("generic parent lost its aria-label: %q", out)
	}
	if !strings.Contains(out, ">Child<") {
		t.Errorf("generic parent did not render child text: %q", out)
	}

	leaf := RenderAccessibleHTML(&a11y.Node{Role: a11y.RoleGeneric, Label: "Leaf"})
	if !strings.Contains(leaf, ">Leaf<") {
		t.Errorf("leaf generic label should be visible text: %q", leaf)
	}
}

func TestRenderAccessibleHTMLDeterministic(t *testing.T) {
	tree := &a11y.Node{
		ID:    "root",
		Role:  a11y.RoleGroup,
		Label: "Root",
		Children: []*a11y.Node{
			{ID: "title", Role: a11y.RoleHeading, Level: 1, Label: "Title"},
			{ID: "body", Role: a11y.RoleText, Label: "Body"},
			{ID: "ok", Role: a11y.RoleButton, Label: "OK", Focusable: true},
		},
	}
	first := RenderAccessibleHTML(tree)
	for i := 0; i < 5; i++ {
		if got := RenderAccessibleHTML(tree); got != first {
			t.Fatalf("render %d differed:\nfirst=%q\ngot=%q", i, first, got)
		}
	}
}

func TestLiveRegionHTML(t *testing.T) {
	out := LiveRegionHTML()
	if strings.Count(out, `id="alap-live-polite"`) != 1 {
		t.Errorf("expected exactly one polite live region: %q", out)
	}
	if strings.Count(out, `id="alap-live-assertive"`) != 1 {
		t.Errorf("expected exactly one assertive live region: %q", out)
	}
	for _, want := range []string{
		`aria-live="polite"`,
		`aria-live="assertive"`,
		`aria-atomic="true"`,
		`alap-visually-hidden`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("live region output missing %q: %q", want, out)
		}
	}
}

func TestA11yRuntimeJSIsStaticAndSafe(t *testing.T) {
	js := A11yRuntimeJS()
	for _, want := range []string{
		"window.AlapA11y",
		"announce",
		"connect",
		"EventSource",
		"'a11y'",
		"textContent = ''",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("runtime JS missing %q", want)
		}
	}
	if strings.Contains(js, "</script>") {
		t.Fatalf("runtime JS must not contain a script end tag: %q", js)
	}
}

func TestRenderAccessiblePage(t *testing.T) {
	root := &a11y.Node{
		ID:   "root",
		Role: a11y.RoleGroup,
		Children: []*a11y.Node{
			{ID: "h", Role: a11y.RoleHeading, Level: 1, Label: `Title <script>alert(1)</script>`},
		},
	}
	state := map[string]interface{}{"user": `<b>`, "count": 2}
	page := RenderAccessiblePage(`Page <script>`, root, state)

	if !strings.HasPrefix(page, "<!DOCTYPE html>") {
		t.Errorf("page should start with a doctype: %q", page)
	}
	if strings.Count(page, `id="alap-live-polite"`) != 1 || strings.Count(page, `id="alap-live-assertive"`) != 1 {
		t.Errorf("page should contain each live region exactly once")
	}
	if !strings.Contains(page, "window.AlapA11y") {
		t.Errorf("page missing runtime JS")
	}
	if !strings.Contains(page, `id="alap-state"`) {
		t.Errorf("page missing serialized state")
	}
	if strings.Contains(page, `<script>alert(1)`) {
		t.Errorf("page interpolated an unescaped label: %q", page)
	}
	if strings.Contains(page, `<b>`) {
		t.Errorf("page interpolated unescaped state: %q", page)
	}
	if !strings.Contains(page, "&lt;script&gt;") {
		t.Errorf("page did not escape user text: %q", page)
	}
	if !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("page did not escape heading text: %q", page)
	}
	if strings.Count(page, `id="alap-live-polite"`) != 1 {
		t.Errorf("live regions duplicated")
	}

	empty := RenderAccessiblePage("Empty", nil, nil)
	if !strings.Contains(empty, `id="alap-live-polite"`) {
		t.Errorf("nil tree page must still contain live regions")
	}

	if first, second := RenderAccessiblePage("T", root, state), RenderAccessiblePage("T", root, state); first != second {
		t.Errorf("page rendering is not deterministic")
	}
}

func TestSSESinkDeliversInOrder(t *testing.T) {
	events := make(chan sse.Event, 4)
	sink := NewSSESink(events)
	announcements := []a11y.Announcement{
		{Seq: 1, NodeID: "first-node", Text: "first", Politeness: a11y.LivePolite},
		{Seq: 2, NodeID: "second-node", Text: "second", Politeness: a11y.LiveAssertive},
	}
	if err := sink.Deliver(context.Background(), announcements); err != nil {
		t.Fatalf("Deliver failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}

	for index, want := range announcements {
		event := <-events
		if event.Name != "a11y" {
			t.Errorf("event %d name = %q, want a11y", index, event.Name)
		}
		payload, ok := event.Data.(A11yEvent)
		if !ok {
			t.Fatalf("event %d payload type = %T, want A11yEvent", index, event.Data)
		}
		if payload.Text != want.Text {
			t.Errorf("event %d text = %q, want %q", index, payload.Text, want.Text)
		}
		if payload.NodeID != want.NodeID {
			t.Errorf("event %d nodeID = %q, want %q", index, payload.NodeID, want.NodeID)
		}
		if payload.Politeness != string(want.Politeness) {
			t.Errorf("event %d politeness = %q, want %q", index, payload.Politeness, want.Politeness)
		}
	}
}

func TestAnnouncementEventJSON(t *testing.T) {
	event := AnnouncementEvent(a11y.Announcement{
		NodeID:     "n1",
		Text:       `<script>alert("x")</script>`,
		Politeness: a11y.LiveAssertive,
	})
	if event.Name != "a11y" {
		t.Fatalf("event name = %q, want a11y", event.Name)
	}
	encoded, err := json.Marshal(event.Data)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["text"] != `<script>alert("x")</script>` {
		t.Errorf("text = %v", payload["text"])
	}
	if payload["politeness"] != "assertive" {
		t.Errorf("politeness = %v", payload["politeness"])
	}
	if payload["nodeId"] != "n1" {
		t.Errorf("nodeId = %v", payload["nodeId"])
	}
	if _, hasHTML := payload["html"]; hasHTML {
		t.Errorf("payload must not carry rendered HTML: %v", payload)
	}
	if strings.Contains(string(encoded), "</script>") {
		t.Errorf("JSON payload contains a raw script end tag: %s", encoded)
	}
}

func TestSSESinkHonorsCancelledContext(t *testing.T) {
	events := make(chan sse.Event, 2)
	sink := NewSSESink(events)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := sink.Deliver(ctx, []a11y.Announcement{{Text: "never", Politeness: a11y.LivePolite}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(events) != 0 {
		t.Errorf("cancelled context should emit no events, got %d", len(events))
	}
}

func TestSSESinkStopsMidStreamWhenCancelled(t *testing.T) {
	events := make(chan sse.Event) // unbuffered: second send blocks
	sink := NewSSESink(events)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		done <- sink.Deliver(ctx, []a11y.Announcement{
			{Text: "first", Politeness: a11y.LivePolite},
			{Text: "second", Politeness: a11y.LivePolite},
		})
	}()

	select {
	case <-events:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first event")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Deliver did not stop after cancellation")
	}
	if len(events) != 0 {
		t.Errorf("unexpected buffered events after cancellation")
	}
}

func TestSSESinkNilChannelAndNilSink(t *testing.T) {
	announcements := []a11y.Announcement{{Text: "x", Politeness: a11y.LivePolite}}
	if err := NewSSESink(nil).Deliver(context.Background(), announcements); err == nil {
		t.Fatal("nil channel should return an error")
	}
	var nilSink *SSESink
	if err := nilSink.Deliver(context.Background(), announcements); err == nil {
		t.Fatal("nil sink should return an error")
	}
	if err := (&SSESink{}).Deliver(context.Background(), announcements); err == nil {
		t.Fatal("sink with nil channel should return an error")
	}
}

func TestBrowserSinkEscaping(t *testing.T) {
	var output strings.Builder
	sink := BrowserSink(&output)
	announcements := []a11y.Announcement{
		{Text: "first", Politeness: a11y.LivePolite},
		{Text: `second </script><script>alert("x")</script>`, Politeness: a11y.LiveAssertive, NodeID: `n"`},
	}
	if err := sink.Deliver(context.Background(), announcements); err != nil {
		t.Fatalf("Deliver failed: %v", err)
	}
	out := output.String()

	if strings.Contains(out, `<script>alert("x")`) {
		t.Fatalf("raw injected script survived: %q", out)
	}
	if !strings.Contains(out, "window.AlapA11y&&window.AlapA11y.announce") {
		t.Errorf("missing announce call: %q", out)
	}
	if strings.Count(out, "<script>") != len(announcements) {
		t.Errorf("expected one script element per announcement: %q", out)
	}
	if strings.Count(out, "</script>") != len(announcements) {
		t.Errorf("expected one script end tag per announcement: %q", out)
	}
	if first, second := strings.Index(out, "first"), strings.Index(out, "second"); first < 0 || second < 0 || first > second {
		t.Errorf("browser sink did not preserve order: %q", out)
	}
	if !strings.Contains(out, `"assertive"`) {
		t.Errorf("browser sink did not encode politeness: %q", out)
	}
}

func TestBrowserSinkNilWriter(t *testing.T) {
	if err := BrowserSink(nil).Deliver(context.Background(), []a11y.Announcement{{Text: "x"}}); err == nil {
		t.Fatal("nil writer should return an error")
	}
}

func TestBrowserSinkCancelledContext(t *testing.T) {
	var output strings.Builder
	sink := BrowserSink(&output)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sink.Deliver(ctx, []a11y.Announcement{{Text: "x"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if output.Len() != 0 {
		t.Errorf("cancelled context wrote output: %q", output.String())
	}
}

func TestSSESinkSatisfiesA11ySink(t *testing.T) {
	var _ a11y.Sink = (*SSESink)(nil)
	var _ a11y.Sink = BrowserSink(nil)
}
