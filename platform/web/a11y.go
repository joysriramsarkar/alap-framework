package web

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"strconv"
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/a11y"
	"github.com/joysriramsarkar/alap-framework/web/sse"
)

// This file implements the browser side of Alap's accessibility adapter. It
// projects the backend-independent ui/a11y semantic tree onto ARIA-flavoured
// HTML and delivers Announcements either as Server-Sent Events (SSESink) or as
// inline script calls for server-rendered/streamed pages (BrowserSink).
//
// The adapter targets browser ARIA support and live regions only. It does not
// call a screen-reader API and it makes no native mobile accessibility claim;
// iOS/Android bridges are separate platform adapters that implement the same
// a11y.Sink interface.

// RenderAccessibleHTML renders a semantic accessibility tree as deterministic,
// escaped HTML with ARIA attributes.
//
// The projection favours native HTML elements where their semantics match the
// requested role (heading, button, input, image, separator, list, list item)
// and falls back to a div with an explicit role otherwise. Every rendered
// element carries a stable data-alap-a11y-role attribute so clients and tests
// can recover the original Alap role.
//
// Nil nodes are ignored. Repeated and cyclic node references are rendered once,
// which keeps the output finite and deterministic. Hidden nodes are emitted
// with aria-hidden="true" and are excluded from tab order.
func RenderAccessibleHTML(root *a11y.Node) string {
	if root == nil {
		return ""
	}
	var output strings.Builder
	renderAccessibleNode(&output, root, make(map[*a11y.Node]bool))
	return output.String()
}

// contentMode controls how a node's Label and children become visible content.
type contentMode int

const (
	// contentNone emits no children and no visible label (void/empty elements).
	contentNone contentMode = iota
	// contentAuto emits children when present, otherwise the Label.
	contentAuto
	// contentLabel emits the Label when present, otherwise the children. It is
	// used for text and heading nodes, whose Label already describes their
	// textual content and would otherwise be announced twice.
	contentLabel
	// contentChildren emits only children, never the Label as raw text.
	contentChildren
)

type elementSpec struct {
	tag             string
	role            string
	void            bool
	nativeFocusable bool
	content         contentMode
}

func renderAccessibleNode(output *strings.Builder, node *a11y.Node, visited map[*a11y.Node]bool) {
	if node == nil || visited[node] {
		return
	}
	visited[node] = true

	spec := elementFor(node)
	output.WriteByte('<')
	output.WriteString(spec.tag)
	writeElementAttributes(output, node, spec)
	output.WriteByte('>')
	if spec.void {
		return
	}
	writeNodeContent(output, node, spec.content, visited)
	output.WriteString("</")
	output.WriteString(spec.tag)
	output.WriteByte('>')
}

func writeNodeContent(output *strings.Builder, node *a11y.Node, mode contentMode, visited map[*a11y.Node]bool) {
	switch mode {
	case contentNone:
		return
	case contentChildren:
		renderAccessibleChildren(output, node, visited)
	case contentLabel:
		if node.Label != "" {
			output.WriteString(html.EscapeString(node.Label))
			return
		}
		renderAccessibleChildren(output, node, visited)
	default: // contentAuto
		if len(node.Children) > 0 {
			renderAccessibleChildren(output, node, visited)
			return
		}
		if node.Label != "" {
			output.WriteString(html.EscapeString(node.Label))
		}
	}
}

func renderAccessibleChildren(output *strings.Builder, node *a11y.Node, visited map[*a11y.Node]bool) {
	for _, child := range node.Children {
		renderAccessibleNode(output, child, visited)
	}
}

func elementFor(node *a11y.Node) elementSpec {
	switch node.Role {
	case a11y.RoleNone:
		return elementSpec{tag: "div", role: "none", content: contentAuto}
	case a11y.RoleText:
		// ARIA has no "text" role; a span with visible text is the honest
		// representation. The original role remains in data-alap-a11y-role.
		return elementSpec{tag: "span", content: contentLabel}
	case a11y.RoleHeading:
		return elementSpec{
			tag:     "h" + strconv.Itoa(headingLevel(node)),
			role:    "heading",
			content: contentLabel,
		}
	case a11y.RoleButton:
		return elementSpec{tag: "button", role: "button", nativeFocusable: true, content: contentAuto}
	case a11y.RoleTextInput:
		return elementSpec{tag: "input", role: "textbox", void: true, nativeFocusable: true, content: contentNone}
	case a11y.RoleImage:
		// <img> has an implicit img role; the Alap role is preserved in the
		// data attribute and the accessible name lives in alt.
		return elementSpec{tag: "img", void: true, content: contentNone}
	case a11y.RoleSeparator:
		return elementSpec{tag: "hr", role: "separator", void: true, content: contentNone}
	case a11y.RoleGroup:
		return elementSpec{tag: "div", role: "group", content: contentAuto}
	case a11y.RoleCheckbox:
		return elementSpec{tag: "div", role: "checkbox", content: contentAuto}
	case a11y.RoleSwitch:
		return elementSpec{tag: "div", role: "switch", content: contentAuto}
	case a11y.RoleLink:
		// a11y.Node has no URL field, so no href is emitted. The node keeps
		// link semantics and becomes focusable through tabindex when asked.
		return elementSpec{tag: "a", role: "link", content: contentAuto}
	case a11y.RoleSlider:
		return elementSpec{tag: "div", role: "slider", content: contentAuto}
	case a11y.RoleProgressBar:
		return elementSpec{tag: "div", role: "progressbar", content: contentAuto}
	case a11y.RoleList:
		return elementSpec{tag: "ul", role: "list", content: contentChildren}
	case a11y.RoleListItem:
		return elementSpec{tag: "li", role: "listitem", content: contentAuto}
	case a11y.RoleTab:
		return elementSpec{tag: "div", role: "tab", content: contentAuto}
	case a11y.RoleDialog:
		return elementSpec{tag: "div", role: "dialog", content: contentAuto}
	default:
		role := normalizedRole(node)
		return elementSpec{tag: "div", role: string(role), content: contentAuto}
	}
}

func normalizedRole(node *a11y.Node) a11y.Role {
	if node == nil || node.Role == "" {
		return a11y.RoleGeneric
	}
	return node.Role
}

func headingLevel(node *a11y.Node) int {
	level := node.Level
	if level < 1 {
		// a11y.Extract defaults headings to level 2.
		level = 2
	}
	if level > 6 {
		level = 6
	}
	return level
}

func writeElementAttributes(output *strings.Builder, node *a11y.Node, spec elementSpec) {
	// Element-specific attributes come first so the generated markup reads
	// naturally: <input type="text" ...>, <button type="button" ...>,
	// <img alt="..." ...>.
	switch spec.tag {
	case "input":
		writeAttr(output, "type", "text")
	case "button":
		writeAttr(output, "type", "button")
	case "img":
		writeAttr(output, "alt", node.Label)
	}

	role := normalizedRole(node)
	if node.ID != "" {
		writeAttr(output, "id", node.ID)
	}
	writeAttr(output, "data-alap-a11y-role", string(role))
	if spec.role != "" {
		writeAttr(output, "role", spec.role)
	}

	// Text and heading labels are emitted as visible content. Images expose
	// their label through alt. Everything else gets an explicit aria-label.
	if role != a11y.RoleText && role != a11y.RoleHeading && role != a11y.RoleImage && role != a11y.RoleNone && node.Label != "" {
		writeAttr(output, "aria-label", node.Label)
	}
	if role != a11y.RoleNone {
		if node.Description != "" {
			writeAttr(output, "aria-description", node.Description)
		}
		if node.Hint != "" {
			writeAttr(output, "title", node.Hint)
		}
	}

	if node.Disabled {
		writeAttr(output, "aria-disabled", "true")
	}
	if node.Selected {
		writeAttr(output, "aria-selected", "true")
	} else if role == a11y.RoleTab {
		writeAttr(output, "aria-selected", "false")
	}
	switch role {
	case a11y.RoleCheckbox, a11y.RoleSwitch:
		if node.Checked {
			writeAttr(output, "aria-checked", "true")
		} else {
			writeAttr(output, "aria-checked", "false")
		}
	default:
		if node.Checked {
			writeAttr(output, "aria-checked", "true")
		}
	}
	if node.Hidden {
		writeAttr(output, "aria-hidden", "true")
	}
	if role == a11y.RoleHeading {
		writeAttr(output, "aria-level", strconv.Itoa(headingLevel(node)))
	}

	if valueRole(role) && node.Value != "" {
		if number, err := strconv.ParseFloat(strings.TrimSpace(node.Value), 64); err == nil {
			writeAttr(output, "aria-valuenow", strconv.FormatFloat(number, 'g', -1, 64))
		} else {
			writeAttr(output, "aria-valuetext", node.Value)
		}
	}
	if spec.tag == "input" && node.Value != "" {
		writeAttr(output, "value", node.Value)
	}

	if node.Live == a11y.LivePolite || node.Live == a11y.LiveAssertive {
		writeAttr(output, "aria-live", string(node.Live))
		writeAttr(output, "aria-atomic", "true")
	}

	writeTabIndex(output, node, spec)
}

func writeTabIndex(output *strings.Builder, node *a11y.Node, spec elementSpec) {
	if node.Disabled || node.Hidden {
		return
	}
	if node.HasTabIndex {
		// Negative tabindex values remove a node from sequential focus. The
		// adapter leaves them out rather than advertising a misleading value.
		if node.TabIndex >= 0 {
			writeAttr(output, "tabindex", strconv.Itoa(node.TabIndex))
		}
		return
	}
	if node.Focusable && !spec.nativeFocusable {
		writeAttr(output, "tabindex", "0")
	}
}

func valueRole(role a11y.Role) bool {
	switch role {
	case a11y.RoleSlider, a11y.RoleProgressBar,
		a11y.Role("range"), a11y.Role("spinbutton"), a11y.Role("meter"):
		return true
	default:
		return false
	}
}

func writeAttr(output *strings.Builder, name, value string) {
	output.WriteByte(' ')
	output.WriteString(name)
	output.WriteString(`="`)
	output.WriteString(html.EscapeString(value))
	output.WriteByte('"')
}

// LiveRegionHTML returns the pair of empty live regions used by the browser
// runtime. Both are visually hidden; callers must include the accompanying CSS
// (RenderAccessiblePage does) or supply an equivalent visually-hidden class.
func LiveRegionHTML() string {
	return `<div id="alap-live-polite" class="alap-visually-hidden" aria-live="polite" aria-atomic="true"></div>` + "\n" +
		`<div id="alap-live-assertive" class="alap-visually-hidden" aria-live="assertive" aria-atomic="true"></div>`
}

// A11yRuntimeJS is the dependency-free browser runtime for announcements. It
// defines:
//
//	window.AlapA11y.announce(text, politeness)
//	window.AlapA11y.connect(eventSourceURL)
//
// announce clears the target live region and then sets the new text on a
// timeout, which forces screen readers to re-announce identical strings.
// connect listens for SSE events named "a11y" whose JSON payload is
// {text, politeness, nodeId}. The script is static and never interpolates
// application or user text.
func A11yRuntimeJS() string {
	return `(function () {
  'use strict';
  if (typeof window === 'undefined') { return; }
  var ns = window.AlapA11y || (window.AlapA11y = {});
  function region(politeness) {
    var id = String(politeness) === 'assertive' ? 'alap-live-assertive' : 'alap-live-polite';
    return document.getElementById(id);
  }
  ns.announce = function (text, politeness) {
    if (String(politeness) === 'off') { return false; }
    if (text === null || text === undefined) { return false; }
    text = String(text);
    if (text.length === 0) { return false; }
    var target = region(politeness);
    if (!target) { return false; }
    target.textContent = '';
    window.setTimeout(function () { target.textContent = text; }, 0);
    return true;
  };
  ns.connect = function (eventSourceURL) {
    if (!eventSourceURL || typeof window.EventSource === 'undefined') { return null; }
    var source = new window.EventSource(String(eventSourceURL));
    source.addEventListener('a11y', function (event) {
      try {
        var payload = JSON.parse(event.data);
        if (payload && typeof payload.text === 'string') {
          ns.announce(payload.text, payload.politeness);
        }
      } catch (err) { return; }
    });
    return source;
  };
}());`
}

// RenderAccessiblePage renders a minimal, dependency-free HTML document that
// contains the accessible tree, both live regions, and A11yRuntimeJS.
//
// The optional state map is serialized into an inert application/json script
// element. Keys are ordered by encoding/json, so output is deterministic.
// State is never interpreted by this adapter.
func RenderAccessiblePage(title string, root *a11y.Node, state map[string]interface{}) string {
	var output strings.Builder
	output.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	output.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>")
	output.WriteString(html.EscapeString(title))
	output.WriteString("</title>\n<style>\n")
	output.WriteString(".alap-visually-hidden{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}\n")
	output.WriteString("</style>\n</head>\n<body>\n")
	output.WriteString("<main id=\"alap-root\" data-alap-a11y-root=\"true\">\n")
	output.WriteString(RenderAccessibleHTML(root))
	output.WriteString("\n</main>\n")
	output.WriteString(LiveRegionHTML())
	output.WriteString("\n")

	if len(state) > 0 {
		if encoded, err := json.Marshal(state); err == nil {
			output.WriteString("<script id=\"alap-state\" type=\"application/json\">")
			output.WriteString(safeScriptJSON(encoded))
			output.WriteString("</script>\n")
		}
	}

	output.WriteString("<script>\n")
	output.WriteString(A11yRuntimeJS())
	output.WriteString("\n</script>\n</body>\n</html>\n")
	return output.String()
}

// A11yEvent is the JSON payload of an SSE event named "a11y".
type A11yEvent struct {
	Text       string `json:"text"`
	Politeness string `json:"politeness"`
	NodeID     string `json:"nodeId"`
}

// SSESink delivers a11y announcements as Server-Sent Events. Each Announcement
// becomes one event named "a11y" whose JSON data is an A11yEvent.
//
// The caller owns the channel: SSESink never closes it. Go cannot detect a
// closed channel, so sending through a channel that the caller has closed will
// panic; close the channel only after all producers and sinks have stopped.
//
// Deliver checks the context before every send and while blocked on a full
// channel. A nil context is treated as context.Background().
type SSESink struct {
	Events chan<- sse.Event
}

// NewSSESink creates an SSE announcement sink over events.
func NewSSESink(events chan<- sse.Event) *SSESink {
	return &SSESink{Events: events}
}

// Deliver implements a11y.Sink.
func (s *SSESink) Deliver(ctx context.Context, announcements []a11y.Announcement) error {
	if s == nil || s.Events == nil {
		return errors.New("web: SSESink has no event channel")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, announcement := range announcements {
		if err := ctx.Err(); err != nil {
			return err
		}
		event := AnnouncementEvent(announcement)
		select {
		case s.Events <- event:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// AnnouncementEvent converts one a11y.Announcement into an SSE event named
// "a11y". The text is carried in structured JSON data, never interpolated into
// the event name or framing.
func AnnouncementEvent(announcement a11y.Announcement) sse.Event {
	return sse.Event{
		Name: "a11y",
		Data: A11yEvent{
			Text:       announcement.Text,
			Politeness: announcementPoliteness(announcement),
			NodeID:     announcement.NodeID,
		},
	}
}

func announcementPoliteness(announcement a11y.Announcement) string {
	switch announcement.Politeness {
	case a11y.LiveAssertive:
		return string(a11y.LiveAssertive)
	case a11y.LiveOff:
		return string(a11y.LiveOff)
	case a11y.LivePolite, "":
		return string(a11y.LivePolite)
	default:
		return string(a11y.LivePolite)
	}
}

// browserSink writes inline script calls for server-rendered or streamed HTML.
type browserSink struct {
	w io.Writer
}

// BrowserSink returns an a11y.Sink that writes escaped
// <script>window.AlapA11y.announce(...)</script> calls to w. It is suitable for
// server-side streaming where an SSE connection is not available.
//
// Text is JSON-encoded, which both quotes it safely for JavaScript and escapes
// HTML-sensitive characters. As a second line of defence, any literal "</" in
// the encoded payload is rewritten, so announcement text cannot terminate the
// surrounding script element.
func BrowserSink(w io.Writer) a11y.Sink {
	return &browserSink{w: w}
}

// Deliver implements a11y.Sink.
func (s *browserSink) Deliver(ctx context.Context, announcements []a11y.Announcement) error {
	if s == nil || s.w == nil {
		return errors.New("web: BrowserSink has no writer")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, announcement := range announcements {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeBrowserAnnouncement(s.w, announcement); err != nil {
			return err
		}
	}
	return nil
}

func writeBrowserAnnouncement(w io.Writer, announcement a11y.Announcement) error {
	text, err := json.Marshal(announcement.Text)
	if err != nil {
		return err
	}
	politeness, err := json.Marshal(announcementPoliteness(announcement))
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, "<script>window.AlapA11y&&window.AlapA11y.announce("+
		safeScriptJSON(text)+","+safeScriptJSON(politeness)+");</script>\n")
	return err
}

// safeScriptJSON rewrites a JSON literal so it cannot close an enclosing script
// element. encoding/json already escapes '<', '>' and '&' by default; this is a
// defensive extra pass for encoders configured differently.
func safeScriptJSON(encoded []byte) string {
	return strings.ReplaceAll(string(encoded), "</", `<\/`)
}
