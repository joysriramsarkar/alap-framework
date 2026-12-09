// Package uibridge translates a narrow, documented subset of the legacy Alap
// `component`/`build()` UI source into canonical NilLang source.
//
// This is a source-level bridge: it runs before the canonical frontend gate and
// emits canonical `component` source. It is not the render-tree bridge in
// `ui/bridge`, and it does not run the legacy Alap pipeline. It is slice 1 of
// convergence: every construct it does not model is rejected with a named
// diagnostic instead of being silently dropped.
//
// # Why a bare component
//
// Canonical NilLang treats `component Name { ... }` as a complete top-level
// program: the canonical frontend gate accepts `component C { state n: Int = 0;
// render { return {"type": "Page"} } }` with no `app`/`main` wrapper. Slice 1
// therefore emits a single component and invents no wrapper. Event handlers are
// hoisted to canonical `on <event>(payload) { ... }` blocks, and a Button hash
// names the handler through its `"event"` field, matching canonical
// `cmd/nil/render.go` and the declarative component examples.
//
// # Accepted subset (slice 1)
//
//   - exactly one `component Name { ... }`, with optional `@Component`
//   - `@State name: Type = value` fields; the legacy parser fallback that turns
//     undecorated/unknown-decorated fields into state is honoured only for
//     recognised state fields, and every other decorator is rejected
//   - exactly one `build() { <single root widget> }`
//   - widgets: Column, Row, Text, Button, Spacer, Divider, Image, Card
//   - one positional string/number expression for Text, Button and Image
//   - modifiers: fontSize, color, backgroundColor, padding, width, height,
//     bold, fontWeight, mapped to canonical hash props
//   - `onClick => { ... }` on Button only, hoisted to a component-level
//     canonical `on` handler
//
// Anything else (entry points, props, props-like decorators, lifecycle methods,
// async functions, nested roots, unsupported widgets, unknown modifiers,
// expression event handlers, complex arguments) yields a named diagnostic and
// a non-nil error. The canonical gate is only called by CheckTranslated after
// translation succeeds.
//
// # Slice-1 limitations
//
// This is not full POS or social-app convergence. It does not translate
// imports, helper functions, `@Entry` routing, props, async/lifecycle methods,
// control flow inside event blocks, margins, alignment, or arbitrary nested
// expressions. Those remain explicit refusals so a caller can widen the subset
// deliberately rather than discovering that a construct was dropped.
package uibridge

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joysriramsarkar/alap-framework/compiler/ast"
	"github.com/joysriramsarkar/alap-framework/compiler/canonical"
	"github.com/joysriramsarkar/alap-framework/compiler/lexer"
	"github.com/joysriramsarkar/alap-framework/compiler/parser"
)

// Diagnostic codes are stable strings. Callers may compare them across
// releases; new constructs get new codes rather than reusing an existing one.
const (
	CodeEntryUnsupported     = "UI_BRIDGE_ENTRY_UNSUPPORTED"
	CodePropUnsupported      = "UI_BRIDGE_PROP_UNSUPPORTED"
	CodeBuildSignature       = "UI_BRIDGE_BUILD_SIGNATURE"
	CodeMultipleRoots        = "UI_BRIDGE_MULTIPLE_ROOTS"
	CodeWidgetUnsupported    = "UI_BRIDGE_WIDGET_UNSUPPORTED"
	CodeModifierUnsupported  = "UI_BRIDGE_MODIFIER_UNSUPPORTED"
	CodeEventUnsupported     = "UI_BRIDGE_EVENT_UNSUPPORTED"
	CodeArgUnsupported       = "UI_BRIDGE_ARG_UNSUPPORTED"
	CodeLifecycleUnsupported = "UI_BRIDGE_LIFECYCLE_UNSUPPORTED"
	CodeParse                = "UI_BRIDGE_PARSE"
	CodeComponentMissing     = "UI_BRIDGE_COMPONENT_MISSING"
	CodeMultipleComponents   = "UI_BRIDGE_MULTIPLE_COMPONENTS"
	CodeTopLevelUnsupported  = "UI_BRIDGE_TOPLEVEL_UNSUPPORTED"
	CodeDecoratorUnsupported = "UI_BRIDGE_DECORATOR_UNSUPPORTED"
	CodeStateUnsupported     = "UI_BRIDGE_STATE_UNSUPPORTED"
)

// Diagnostic is a single translation refusal, positioned against the input
// source where the legacy AST or token stream still carries a position.
type Diagnostic struct {
	Code     string
	Message  string
	Filename string
	Line     int
	Column   int
}

// String renders the diagnostic in the same `file:line:col: CODE: message`
// shape as the legacy and canonical front ends.
func (d Diagnostic) String() string {
	file := d.Filename
	if file == "" {
		file = "<input>"
	}
	return fmt.Sprintf("%s:%d:%d: %s: %s", file, d.Line, d.Column, d.Code, d.Message)
}

// Translate parses legacy Alap UI source and emits canonical NilLang source for
// the supported slice. On any refusal it returns an empty canonical source, the
// diagnostics that explain the refusal, and a non-nil error. It never returns
// partial output: a caller must not feed a half-translated program to the
// canonical gate.
func Translate(source, filename string) (string, []Diagnostic, error) {
	t := &translator{source: source, filename: filename}

	if strings.TrimSpace(source) == "" {
		t.add(CodeComponentMissing, "empty source: expected a single `component Name { ... }` declaration", lexer.Position{Filename: filename, Line: 1, Column: 1})
		return "", t.diagnostics, t.err()
	}

	l := lexer.New(filename, source)
	tokens := l.Tokenize()
	for _, msg := range l.Errors() {
		t.parseError(msg)
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	// Structural pre-scan catches refusals the legacy parser would otherwise
	// turn into a generic parse error (multiple build roots, decorators that the
	// parser silently reclassifies as state, bare `prop`).
	scan := scanComponent(tokens)
	if scan != nil {
		t.checkScan(scan)
		if t.failed() {
			return "", t.diagnostics, t.err()
		}
	}

	p := parser.New(filename, tokens)
	program := p.Parse()
	for _, msg := range p.Errors() {
		t.parseError(msg)
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	var components []*ast.ComponentDecl
	for _, stmt := range program.Statements {
		if component, ok := stmt.(*ast.ComponentDecl); ok {
			components = append(components, component)
			continue
		}
		t.add(CodeTopLevelUnsupported,
			fmt.Sprintf("top-level %T is not supported in slice 1; only a single component declaration is translated", stmt),
			stmt.NodePos())
	}
	if len(components) == 0 {
		t.add(CodeComponentMissing, "expected a single `component Name { ... }` declaration", lexer.Position{Filename: filename, Line: 1, Column: 1})
	}
	if len(components) > 1 {
		t.add(CodeMultipleComponents, "slice 1 translates exactly one component declaration", components[1].Pos)
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	component := components[0]
	if component.IsEntry {
		t.add(CodeEntryUnsupported, "@Entry components are not supported in slice 1; translate the component and choose an entry point separately", component.Pos)
	}
	if len(component.PropFields) > 0 {
		t.add(CodePropUnsupported, "@Prop/prop fields are not supported in slice 1", component.PropFields[0].Pos)
	}
	if len(component.Lifecycle) > 0 {
		t.add(CodeLifecycleUnsupported, "lifecycle and function members are not supported inside a component in slice 1", component.Lifecycle[0].Pos)
	}
	if len(component.Methods) > 0 {
		t.add(CodeLifecycleUnsupported, "component methods are not supported in slice 1", component.Methods[0].Pos)
	}
	if component.BuildBody == nil {
		t.add(CodeBuildSignature, "component must declare exactly one build() block with a single root widget", component.Pos)
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	states := make([]stateDef, 0, len(component.StateFields))
	for _, field := range component.StateFields {
		typ, ok := typeText(field.Type)
		if !ok {
			t.add(CodeStateUnsupported, fmt.Sprintf("state %q uses a type annotation that slice 1 cannot translate", field.Name), field.Pos)
			continue
		}
		init := ""
		if field.Init != nil {
			value, ok := t.emitExpression(field.Init)
			if !ok {
				t.add(CodeStateUnsupported, fmt.Sprintf("state %q has an initializer that slice 1 cannot translate", field.Name), field.Pos)
				continue
			}
			init = value
		}
		states = append(states, stateDef{name: field.Name, typ: typ, init: init})
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	root, ok := t.emitNode(component.BuildBody)
	if !ok || t.failed() {
		return "", t.diagnostics, t.err()
	}

	return t.renderComponent(component.Name, states, root, t.events), nil, nil
}

// CheckTranslated translates legacy source and, only if translation succeeds,
// runs the canonical frontend gate on the emitted source. The returned error is
// a translation failure; when it is non-nil the canonical gate was not called
// and the zero Result is returned. A canonical rejection after a successful
// translation is reported through Result.OK/Result.Diagnostics, not through
// the error.
func CheckTranslated(source, filename string) (canonical.Result, []Diagnostic, error) {
	translated, diagnostics, err := Translate(source, filename)
	if err != nil {
		return canonical.Result{}, diagnostics, err
	}
	return canonical.CheckSource(translated, filename), diagnostics, nil
}

// ─── translator state ─────────────────────────────────────────────────────────

type translator struct {
	source   string
	filename string

	diagnostics []Diagnostic
	events      []eventDef
}

type stateDef struct {
	name string
	typ  string
	init string
}

type eventDef struct {
	name string
	body string
}

func (t *translator) add(code, message string, pos lexer.Position) {
	filename := pos.Filename
	if filename == "" {
		filename = t.filename
	}
	diag := Diagnostic{Code: code, Message: message, Filename: filename, Line: pos.Line, Column: pos.Column}
	for _, existing := range t.diagnostics {
		if existing.Code == diag.Code && existing.Filename == diag.Filename && existing.Line == diag.Line && existing.Column == diag.Column {
			return
		}
	}
	t.diagnostics = append(t.diagnostics, diag)
}

func (t *translator) failed() bool { return len(t.diagnostics) > 0 }

func (t *translator) err() error {
	if len(t.diagnostics) == 0 {
		return nil
	}
	first := t.diagnostics[0]
	return fmt.Errorf("uibridge: translation refused (%d diagnostic(s)); first: %s: %s", len(t.diagnostics), first.Code, first.Message)
}

func (t *translator) parseError(message string) {
	line, column, ok := lineColumnFromMessage(message)
	pos := lexer.Position{Filename: t.filename, Line: line, Column: column}
	if !ok {
		pos.Line, pos.Column = 1, 1
	}
	t.add(CodeParse, message, pos)
}

func lineColumnFromMessage(message string) (line, column int, ok bool) {
	for i := 0; i < len(message); i++ {
		if message[i] != ':' {
			continue
		}
		lineStart := i + 1
		lineEnd := lineStart
		for lineEnd < len(message) && message[lineEnd] >= '0' && message[lineEnd] <= '9' {
			lineEnd++
		}
		if lineEnd == lineStart || lineEnd >= len(message) || message[lineEnd] != ':' {
			continue
		}
		colStart := lineEnd + 1
		colEnd := colStart
		for colEnd < len(message) && message[colEnd] >= '0' && message[colEnd] <= '9' {
			colEnd++
		}
		if colEnd == colStart {
			continue
		}
		line, _ = strconv.Atoi(message[lineStart:lineEnd])
		column, _ = strconv.Atoi(message[colStart:colEnd])
		return line, column, true
	}
	return 0, 0, false
}

// ─── token pre-scan ───────────────────────────────────────────────────────────

type scannedBlock struct {
	open  int
	close int
	pos   lexer.Position
}

type scannedDecorator struct {
	name string
	pos  lexer.Position
}

type scannedComponent struct {
	name             string
	namePos          lexer.Position
	bodyOpen         int
	bodyClose        int
	prefixDecorators []scannedDecorator
	decorators       []scannedDecorator
	propPos          *lexer.Position
	builds           []scannedBlock
	buildSigPos      *lexer.Position
	rootPositions    []lexer.Position
}

func scanComponent(tokens []lexer.Token) *scannedComponent {
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].Type != lexer.TOKEN_COMPONENT || tokens[i+1].Type != lexer.TOKEN_IDENT || tokens[i+2].Type != lexer.TOKEN_LBRACE {
			continue
		}
		sc := &scannedComponent{name: tokens[i+1].Literal, namePos: tokens[i+1].Pos, bodyOpen: i + 2}
		sc.prefixDecorators = collectPrefixDecorators(tokens, i)
		depth := 0
		closeIndex := -1
		for j := i + 2; j < len(tokens); j++ {
			switch tokens[j].Type {
			case lexer.TOKEN_LBRACE:
				depth++
			case lexer.TOKEN_RBRACE:
				depth--
				if depth == 0 {
					closeIndex = j
				}
			}
			if closeIndex >= 0 {
				break
			}
			if depth != 1 {
				continue
			}
			switch tokens[j].Type {
			case lexer.TOKEN_AT:
				if j+1 < len(tokens) {
					sc.decorators = append(sc.decorators, scannedDecorator{name: tokens[j+1].Literal, pos: tokens[j+1].Pos})
				}
			case lexer.TOKEN_PROP:
				if j == 0 || tokens[j-1].Type != lexer.TOKEN_AT {
					pos := tokens[j].Pos
					if sc.propPos == nil {
						sc.propPos = &pos
					}
				}
			case lexer.TOKEN_BUILD:
				if j+3 < len(tokens) && tokens[j+1].Type == lexer.TOKEN_LPAREN && tokens[j+2].Type == lexer.TOKEN_RPAREN && tokens[j+3].Type == lexer.TOKEN_LBRACE {
					open := j + 3
					sc.builds = append(sc.builds, scannedBlock{open: open, close: matchingBrace(tokens, open), pos: tokens[j].Pos})
				} else {
					pos := tokens[j].Pos
					if sc.buildSigPos == nil {
						sc.buildSigPos = &pos
					}
				}
			}
		}
		if closeIndex < 0 {
			return nil
		}
		sc.bodyClose = closeIndex
		if len(sc.builds) > 0 && sc.builds[0].close > sc.builds[0].open {
			sc.rootPositions = countRoots(tokens, sc.builds[0].open, sc.builds[0].close)
		}
		return sc
	}
	return nil
}

// collectPrefixDecorators finds decorators that precede the component keyword at
// top level. The legacy parser keeps only @Entry from this list, so an unknown
// declaration decorator would otherwise disappear without a diagnostic.
func collectPrefixDecorators(tokens []lexer.Token, limit int) []scannedDecorator {
	var decorators []scannedDecorator
	depth := 0
	for i := 0; i < limit; i++ {
		switch tokens[i].Type {
		case lexer.TOKEN_LBRACE:
			depth++
			continue
		case lexer.TOKEN_RBRACE:
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth != 0 || tokens[i].Type != lexer.TOKEN_AT {
			continue
		}
		if i+1 < limit {
			decorators = append(decorators, scannedDecorator{name: tokens[i+1].Literal, pos: tokens[i+1].Pos})
		}
	}
	return decorators
}

func matchingBrace(tokens []lexer.Token, open int) int {
	if open < 0 || open >= len(tokens) || tokens[open].Type != lexer.TOKEN_LBRACE {
		return -1
	}
	depth := 0
	for i := open; i < len(tokens); i++ {
		switch tokens[i].Type {
		case lexer.TOKEN_LBRACE:
			depth++
		case lexer.TOKEN_RBRACE:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// countRoots counts widget starts at the immediate child level of a build
// block. Widget names are identifiers; modifier names are identifiers preceded
// by a dot; argument identifiers sit inside parentheses. Counting only
// depth-zero, paren-zero identifiers that are not preceded by a dot therefore
// recognises multiple roots even though the legacy parser only keeps the first.
func countRoots(tokens []lexer.Token, open, close int) []lexer.Position {
	if open < 0 || close <= open {
		return nil
	}
	var positions []lexer.Position
	depth := 0
	paren := 0
	for i := open + 1; i < close; i++ {
		switch tokens[i].Type {
		case lexer.TOKEN_LBRACE:
			depth++
			continue
		case lexer.TOKEN_RBRACE:
			if depth > 0 {
				depth--
			}
			continue
		case lexer.TOKEN_LPAREN:
			paren++
			continue
		case lexer.TOKEN_RPAREN:
			if paren > 0 {
				paren--
			}
			continue
		}
		if depth != 0 || paren != 0 {
			continue
		}
		if tokens[i].Type != lexer.TOKEN_IDENT {
			continue
		}
		if i > open+1 && tokens[i-1].Type == lexer.TOKEN_DOT {
			continue
		}
		positions = append(positions, tokens[i].Pos)
	}
	return positions
}

func (t *translator) checkScan(sc *scannedComponent) {
	for _, decorator := range sc.prefixDecorators {
		switch strings.ToLower(decorator.name) {
		case "component", "entry":
			// @Component is inert; @Entry is reported from the parsed AST.
		default:
			t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s on the component declaration is not supported in slice 1", decorator.name), decorator.pos)
		}
	}
	for _, decorator := range sc.decorators {
		switch strings.ToLower(decorator.name) {
		case "state":
			// Supported field decorator.
		case "prop":
			t.add(CodePropUnsupported, "@Prop fields are not supported in slice 1", decorator.pos)
		case "entry":
			t.add(CodeEntryUnsupported, "@Entry components are not supported in slice 1", decorator.pos)
		default:
			t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s is not supported in slice 1", decorator.name), decorator.pos)
		}
	}
	if sc.propPos != nil {
		t.add(CodePropUnsupported, "prop fields are not supported in slice 1", *sc.propPos)
	}
	if sc.buildSigPos != nil {
		t.add(CodeBuildSignature, "build must be written as `build() { ... }`", *sc.buildSigPos)
	}
	switch len(sc.builds) {
	case 0:
		t.add(CodeBuildSignature, "component must declare exactly one build() block", sc.namePos)
	case 1:
		switch {
		case len(sc.rootPositions) == 0:
			t.add(CodeBuildSignature, "build() must contain exactly one root widget", sc.namePos)
		case len(sc.rootPositions) > 1:
			t.add(CodeMultipleRoots, "build() must contain exactly one root widget; found multiple roots", sc.rootPositions[1])
		}
	default:
		t.add(CodeBuildSignature, "component must declare exactly one build() block", sc.builds[1].pos)
	}
}

// ─── widget translation ───────────────────────────────────────────────────────

func (t *translator) emitNode(node *ast.UINode) (string, bool) {
	if node == nil {
		return "", false
	}
	widget, ok := canonicalWidget(node.Widget)
	if !ok {
		t.add(CodeWidgetUnsupported, fmt.Sprintf("widget %q is not supported in slice 1", node.Widget), node.Pos)
		return "", false
	}

	positional := ""
	switch widget {
	case "Text", "Button", "Image":
		if len(node.Args) != 1 {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s requires exactly one positional string/number expression in slice 1", widget), node.Pos)
			return "", false
		}
		value, ok := t.emitExpression(node.Args[0])
		if !ok {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s argument is not a supported string/number expression in slice 1", widget), node.Args[0].NodePos())
			return "", false
		}
		positional = value
	default:
		if len(node.Args) != 0 {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s does not accept positional arguments in slice 1", widget), node.Pos)
			return "", false
		}
	}

	modifiers := make([]string, 0, len(node.Modifiers))
	for _, modifier := range node.Modifiers {
		key, value, ok := t.emitModifier(modifier, node.Pos)
		if !ok {
			return "", false
		}
		modifiers = append(modifiers, quoteString(key)+":"+value)
	}

	children := make([]string, 0, len(node.Children))
	for _, child := range node.Children {
		childHash, ok := t.emitNode(child)
		if !ok {
			return "", false
		}
		children = append(children, childHash)
	}

	eventName := ""
	if len(node.EventHandlers) > 0 {
		if widget != "Button" {
			t.add(CodeEventUnsupported, "events are only supported on Button in slice 1", node.Pos)
			return "", false
		}
		if len(node.EventHandlers) > 1 {
			t.add(CodeEventUnsupported, "Button accepts exactly one onClick handler in slice 1", node.Pos)
			return "", false
		}
		event := node.EventHandlers[0]
		if event.Name != "onClick" {
			t.add(CodeEventUnsupported, fmt.Sprintf("event %q is not supported in slice 1; only onClick is translated", event.Name), node.Pos)
			return "", false
		}
		body, ok := t.eventBody(event.Handler, node.Pos)
		if !ok {
			return "", false
		}
		eventName = fmt.Sprintf("click%d", len(t.events))
		t.events = append(t.events, eventDef{name: eventName, body: body})
	}

	parts := []string{`"type":` + quoteString(widget)}
	switch widget {
	case "Text":
		parts = append(parts, `"content":`+positional)
	case "Button":
		parts = append(parts, `"label":`+positional)
	case "Image":
		parts = append(parts, `"src":`+positional)
	}
	if len(children) > 0 {
		parts = append(parts, `"children":[`+strings.Join(children, ",")+`]`)
	}
	parts = append(parts, modifiers...)
	if eventName != "" {
		parts = append(parts, `"event":`+quoteString(eventName))
	}
	return "{" + strings.Join(parts, ",") + "}", true
}

func canonicalWidget(name string) (string, bool) {
	switch name {
	case "Column", "Row", "Text", "Button", "Spacer", "Divider", "Image", "Card":
		return name, true
	}
	return "", false
}

func (t *translator) emitModifier(modifier *ast.UIModifier, owner lexer.Position) (key, value string, ok bool) {
	name := modifier.Name
	args := modifier.Args

	requireOne := func() (ast.Expression, bool) {
		if len(args) != 1 {
			t.add(CodeModifierUnsupported, fmt.Sprintf("modifier %s requires exactly one argument in slice 1", name), owner)
			return nil, false
		}
		return args[0], true
	}

	switch name {
	case "fontSize":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		expr, ok := t.emitExpression(arg)
		if !ok || !isNumberExpression(arg) {
			t.add(CodeModifierUnsupported, "fontSize expects a numeric literal in slice 1", arg.NodePos())
			return "", "", false
		}
		return "fontSize", expr, true
	case "color", "backgroundColor":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		expr, ok := t.emitExpression(arg)
		if !ok || !isStringExpression(arg) {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s expects a string literal in slice 1", name), arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "padding":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		if !isNumberExpression(arg) {
			if _, isObject := arg.(*ast.ObjectLiteral); !isObject {
				t.add(CodeModifierUnsupported, "padding expects a number or object literal in slice 1", arg.NodePos())
				return "", "", false
			}
		}
		expr, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeModifierUnsupported, "padding argument is not translatable in slice 1", arg.NodePos())
			return "", "", false
		}
		return "padding", expr, true
	case "width", "height":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		if !isNumberExpression(arg) && !isStringExpression(arg) {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s expects a number or string literal in slice 1", name), arg.NodePos())
			return "", "", false
		}
		expr, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s argument is not translatable in slice 1", name), arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "bold":
		if len(args) != 0 {
			t.add(CodeModifierUnsupported, "bold takes no arguments in slice 1", owner)
			return "", "", false
		}
		return "bold", "true", true
	case "fontWeight":
		if len(args) == 0 {
			return "bold", "true", true
		}
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		literal, isString := arg.(*ast.StringLiteral)
		if !isString || literal.Value != "bold" {
			t.add(CodeModifierUnsupported, "fontWeight supports only \"bold\" in slice 1", arg.NodePos())
			return "", "", false
		}
		return "bold", "true", true
	default:
		t.add(CodeModifierUnsupported, fmt.Sprintf("modifier %q is not supported in slice 1", name), owner)
		return "", "", false
	}
}

func isNumberExpression(expression ast.Expression) bool {
	switch expression.(type) {
	case *ast.IntLiteral, *ast.FloatLiteral:
		return true
	}
	return false
}

func isStringExpression(expression ast.Expression) bool {
	_, ok := expression.(*ast.StringLiteral)
	return ok
}

// ─── events ───────────────────────────────────────────────────────────────────

func (t *translator) eventBody(handler ast.Expression, owner lexer.Position) (string, bool) {
	arrow, ok := handler.(*ast.ArrowFuncExpr)
	if !ok {
		t.add(CodeEventUnsupported, "onClick must use a block handler (`onClick => { ... }`) in slice 1", owner)
		return "", false
	}
	block, ok := arrow.Body.(*ast.BlockStatement)
	if !ok {
		t.add(CodeEventUnsupported, "onClick must use a block handler (`onClick => { ... }`) in slice 1", owner)
		return "", false
	}
	for _, statement := range block.Body {
		if !t.eventStatement(statement) {
			return "", false
		}
	}
	body, ok := extractBlockBody(t.source, block.Pos)
	if !ok {
		return "", false
	}
	return body, true
}

func (t *translator) eventStatement(statement ast.Statement) bool {
	switch statement := statement.(type) {
	case *ast.VarDecl:
		if statement.Kind == "var" {
			t.add(CodeEventUnsupported, "event handlers support let/const declarations only in slice 1", statement.Pos)
			return false
		}
		if statement.Type != nil {
			if _, ok := typeText(statement.Type); !ok {
				t.add(CodeEventUnsupported, "event handler declares a type annotation that slice 1 cannot translate", statement.Pos)
				return false
			}
		}
		if statement.Init != nil {
			if _, ok := t.emitExpression(statement.Init); !ok {
				t.add(CodeEventUnsupported, "event handler initializer is not translatable in slice 1", statement.Pos)
				return false
			}
		}
		return true
	case *ast.ExprStatement:
		switch expression := statement.Expr.(type) {
		case *ast.AssignExpr:
			if _, ok := expression.Left.(*ast.Identifier); !ok {
				t.add(CodeEventUnsupported, "event handler assignments must target a state name in slice 1", statement.Pos)
				return false
			}
			if expression.Op != "=" && expression.Op != "+=" && expression.Op != "-=" {
				t.add(CodeEventUnsupported, fmt.Sprintf("assignment operator %q is not supported in event handlers in slice 1", expression.Op), statement.Pos)
				return false
			}
			if _, ok := t.emitExpression(expression.Right); !ok {
				t.add(CodeEventUnsupported, "event handler expression is not translatable in slice 1", statement.Pos)
				return false
			}
			return true
		case *ast.CallExpr:
			if _, ok := expression.Callee.(*ast.Identifier); !ok {
				t.add(CodeEventUnsupported, "event handler calls must name a function directly in slice 1", statement.Pos)
				return false
			}
			for _, argument := range expression.Arguments {
				if _, ok := t.emitExpression(argument); !ok {
					t.add(CodeEventUnsupported, "event handler call argument is not translatable in slice 1", argument.NodePos())
					return false
				}
			}
			return true
		}
	}
	t.add(CodeEventUnsupported, fmt.Sprintf("event handler statement %T is not supported in slice 1", statement), statement.NodePos())
	return false
}

// extractBlockBody returns the source between a block's braces, verbatim. The
// caller has already checked the block's statements against the canonical-safe
// subset, so copying the text avoids re-printing the user's code.
func extractBlockBody(source string, pos lexer.Position) (string, bool) {
	offset, ok := offsetAt(source, pos)
	if !ok || offset >= len(source) || source[offset] != '{' {
		return "", false
	}
	depth := 0
	for i := offset; i < len(source); {
		switch source[i] {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
			if depth == 0 {
				return strings.TrimSpace(source[offset+1 : i-1]), true
			}
		case '"', '\'', '`':
			i = skipStringLiteral(source, i)
		case '/':
			if i+1 < len(source) && source[i+1] == '/' {
				for i < len(source) && source[i] != '\n' {
					i++
				}
			} else if i+1 < len(source) && source[i+1] == '*' {
				i += 2
				for i+1 < len(source) && !(source[i] == '*' && source[i+1] == '/') {
					i++
				}
				i += 2
			} else {
				i++
			}
		default:
			i++
		}
	}
	// The caller's position should have come from the legacy parser; reaching
	// here means a malformed block, which is still a named refusal.
	return "", false
}

func skipStringLiteral(source string, start int) int {
	quote := source[start]
	i := start + 1
	for i < len(source) {
		if source[i] == '\\' {
			i += 2
			continue
		}
		if source[i] == quote {
			return i + 1
		}
		i++
	}
	return i
}

func offsetAt(source string, pos lexer.Position) (int, bool) {
	if pos.Line < 1 || pos.Column < 1 {
		return 0, false
	}
	line, column := 1, 1
	for index, r := range source {
		if line == pos.Line && column == pos.Column {
			return index, true
		}
		if r == '\n' {
			line++
			column = 1
		} else {
			column++
		}
	}
	return 0, false
}

// ─── expressions and types ────────────────────────────────────────────────────

func (t *translator) emitExpression(expression ast.Expression) (string, bool) {
	switch expression := expression.(type) {
	case *ast.IntLiteral:
		return expression.Value, true
	case *ast.FloatLiteral:
		return expression.Value, true
	case *ast.StringLiteral:
		return quoteString(expression.Value), true
	case *ast.BoolLiteral:
		if expression.Value {
			return "true", true
		}
		return "false", true
	case *ast.NullLiteral:
		return "null", true
	case *ast.Identifier:
		return expression.Name, true
	case *ast.UnaryExpr:
		if !expression.Prefix || !supportedUnaryOp(expression.Op) {
			return "", false
		}
		operand, ok := t.emitExpression(expression.Operand)
		if !ok {
			return "", false
		}
		return expression.Op + operand, true
	case *ast.BinaryExpr:
		if !supportedBinaryOp(expression.Op) {
			return "", false
		}
		left, ok := t.emitExpression(expression.Left)
		if !ok {
			return "", false
		}
		right, ok := t.emitExpression(expression.Right)
		if !ok {
			return "", false
		}
		return "(" + left + " " + expression.Op + " " + right + ")", true
	case *ast.ObjectLiteral:
		parts := make([]string, 0, len(expression.Fields))
		for _, field := range expression.Fields {
			value, ok := t.emitExpression(field.Value)
			if !ok {
				return "", false
			}
			parts = append(parts, quoteString(field.Name)+":"+value)
		}
		return "{" + strings.Join(parts, ",") + "}", true
	case *ast.ArrayLiteral:
		parts := make([]string, 0, len(expression.Elements))
		for _, element := range expression.Elements {
			value, ok := t.emitExpression(element)
			if !ok {
				return "", false
			}
			parts = append(parts, value)
		}
		return "[" + strings.Join(parts, ",") + "]", true
	}
	return "", false
}

func supportedUnaryOp(op string) bool {
	switch op {
	case "!", "-", "+", "~":
		return true
	}
	return false
}

func supportedBinaryOp(op string) bool {
	switch op {
	case "+", "-", "*", "/", "%", "==", "!=", "<", "<=", ">", ">=", "&&", "||", "??", "&", "|", "^", "<<", ">>":
		return true
	}
	return false
}

func typeText(annotation *ast.TypeAnnotation) (string, bool) {
	if annotation == nil {
		return "", true
	}
	if annotation.Func != nil || len(annotation.Generic) > 0 || len(annotation.Union) > 0 || len(annotation.Tuple) > 0 || annotation.Array || annotation.Nullable {
		return "", false
	}
	if annotation.Name == "" {
		return "", false
	}
	return annotation.Name, true
}

func quoteString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '"':
			builder.WriteString(`\"`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(r)
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

// ─── canonical rendering ──────────────────────────────────────────────────────

func (t *translator) renderComponent(name string, states []stateDef, root string, events []eventDef) string {
	var builder strings.Builder
	builder.WriteString("component ")
	builder.WriteString(name)
	builder.WriteString(" {\n")
	for _, state := range states {
		builder.WriteString("  state ")
		builder.WriteString(state.name)
		if state.typ != "" {
			builder.WriteString(": ")
			builder.WriteString(state.typ)
		}
		if state.init != "" {
			builder.WriteString(" = ")
			builder.WriteString(state.init)
		}
		builder.WriteString(";\n")
	}
	builder.WriteString("  render {\n")
	builder.WriteString("    return {\"type\":\"Page\",\"title\":")
	builder.WriteString(quoteString(name))
	builder.WriteString(",\"content\":[")
	builder.WriteString(root)
	builder.WriteString("]};\n")
	builder.WriteString("  }\n")
	for _, event := range events {
		builder.WriteString("  on ")
		builder.WriteString(event.name)
		builder.WriteString("(payload) {\n")
		if body := dedent(event.body); body != "" {
			for _, line := range strings.Split(body, "\n") {
				builder.WriteString("    ")
				builder.WriteString(line)
				builder.WriteString("\n")
			}
		}
		builder.WriteString("  }\n")
	}
	builder.WriteString("}\n")
	return builder.String()
}

func dedent(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	minimum := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
			indent++
		}
		if minimum < 0 || indent < minimum {
			minimum = indent
		}
	}
	if minimum <= 0 {
		return body
	}
	for i, line := range lines {
		if len(line) >= minimum {
			lines[i] = line[minimum:]
		}
	}
	return strings.Join(lines, "\n")
}
