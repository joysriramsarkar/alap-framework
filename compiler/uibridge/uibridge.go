// Package uibridge translates a documented subset of legacy Alap
// `component`/`build()` UI source into canonical NilLang source.
//
// This is a source-level bridge: it runs before the canonical frontend gate and
// emits canonical NilLang declarations. It is not the render-tree bridge in
// `ui/bridge`, and it does not run the legacy Alap pipeline. Every construct it
// does not model is either accepted with an explicit warning or rejected with a
// named diagnostic instead of being silently dropped.
//
// # Accepted subset (slice 3)
//
//   - multiple top-level `component Name { ... }` declarations, with optional
//     `@Component`; unused components are still emitted
//   - `@Entry` as legacy entry metadata when TranslateOptions.AllowEntry is
//     set: it is reported as a non-fatal SeverityWarning (CodeEntryMetadata)
//     and is not emitted into canonical source. With the zero options Translate
//     keeps refusing it with CodeEntryUnsupported so existing callers do not
//     silently change behaviour.
//   - `@State name: Type = value` fields
//   - `prop name: Type` and `@Prop name: Type` fields (no initializer)
//   - exactly one `build() { <single root widget> }` per component
//   - widgets: Column, Row, Text, Button, Spacer, Divider, Image, Card and
//     ScrollView. ScrollView is emitted as a `"type":"ScrollView"` hash: it is
//     source-level translation only and canonical renderers may ignore it.
//   - modifiers: fontSize, color, backgroundColor, padding, margin, width,
//     height, bold, fontWeight and borderRadius, mapped to canonical hash
//     props. Canonical hash literals accept arbitrary keys, so the bridge does
//     not invent canonical grammar for layout-only props.
//   - `onClick => { ... }` on Button only. Event bodies are re-rendered from the
//     parsed AST so the expression rewrites apply inside them; `if`/`else`,
//     let/const declarations and field assignments are accepted.
//   - positional child component calls such as `Header()` or `Greeting("x")`.
//     Named arguments are refused (CodeNamedArgUnsupported).
//   - `import { ... } from "<path>"` for the documented UI-only allowlist
//     (`alap/web`, `alap/ui`, `alap/ui/widgets`, `alap/ui/modifiers`). These are
//     dropped with a warning because canonical NilLang does not need the legacy
//     widget import. Every other module path is refused.
//   - canonical-compatible `struct` declarations, emitted with their name,
//     fields and types.
//   - top-level `fn` declarations whose bodies stay inside the statement and
//     expression subset (no loops, async, generics, default/rest parameters or
//     decorators).
//   - POS expressions with a proven canonical equivalent: `value.toString()`
//     becomes `str(value)`, `value.length` becomes `len(value)`, and
//     `array.push(x)` becomes `array = push(array, x)` in statement position so
//     the mutation still happens. `+` is emitted as canonical `+`.
//   - legacy `crypto_uuid()` and `time_now()` become
//     `native("crypto_uuid")` / `native("time_now")` with a warning. That keeps
//     the host symbol rather than inventing a different value; a host that does
//     not provide the native symbol is outside this source-level bridge.
//
// # Lowering strategy
//
// A component with at least one state field becomes a canonical
// `component Name { state ... render { return <tree>; } on ... }`. A stateless
// component becomes a canonical `fn Name(<props>) -> Any { return <tree>; }`.
// Props become ordinary parameters, which is the only way to express inputs
// without canonical prop grammar. Build-tree event handlers in a function
// component are emitted as top-level helper functions named
// `<Component>_clickN`, and the tree's `"event"` field names that helper. This
// is source-level preservation, not runtime event dispatch: canonical has no
// prop grammar and no component-level handler for a function.
//
// A component that combines props with state cannot be represented without
// canonical prop grammar and is refused (CodePropUnsupported). A prop with an
// initializer is refused for the same reason: a function parameter cannot
// carry a default. Child component usage is emitted as a canonical call
// expression with positional arguments only.
//
// # Slice-3 limitations
//
// This is still not full POS, social or UI convergence. It does not translate
// async/lifecycle methods, loops, arbitrary nested expressions, slots, keys,
// disposal, or runtime event dispatch for function components. It does not
// execute the emitted social program or claim that the social UI renders; the
// evidence is that the social source translates and passes canonical
// CheckSource with a lowered program. `.length` becomes canonical `len`, whose
// type is `Int`; assigning it directly to a narrower state type is left to the
// canonical gate. `.push` is rewritten only when its result is not used.
package uibridge

import (
	"fmt"
	"sort"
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
	CodeEntryMetadata        = "UI_BRIDGE_ENTRY_METADATA"
	CodePropUnsupported      = "UI_BRIDGE_PROP_UNSUPPORTED"
	CodeBuildSignature       = "UI_BRIDGE_BUILD_SIGNATURE"
	CodeMultipleRoots        = "UI_BRIDGE_MULTIPLE_ROOTS"
	CodeWidgetUnsupported    = "UI_BRIDGE_WIDGET_UNSUPPORTED"
	CodeModifierUnsupported  = "UI_BRIDGE_MODIFIER_UNSUPPORTED"
	CodeMethodUnsupported    = "UI_BRIDGE_METHOD_UNSUPPORTED"
	CodePropertyUnsupported  = "UI_BRIDGE_PROPERTY_UNSUPPORTED"
	CodeEventUnsupported     = "UI_BRIDGE_EVENT_UNSUPPORTED"
	CodeArgUnsupported       = "UI_BRIDGE_ARG_UNSUPPORTED"
	CodeLifecycleUnsupported = "UI_BRIDGE_LIFECYCLE_UNSUPPORTED"
	CodeParse                = "UI_BRIDGE_PARSE"
	CodeComponentMissing     = "UI_BRIDGE_COMPONENT_MISSING"
	CodeMultipleComponents   = "UI_BRIDGE_MULTIPLE_COMPONENTS"
	CodeTopLevelUnsupported  = "UI_BRIDGE_TOPLEVEL_UNSUPPORTED"
	CodeDecoratorUnsupported = "UI_BRIDGE_DECORATOR_UNSUPPORTED"
	CodeStateUnsupported     = "UI_BRIDGE_STATE_UNSUPPORTED"

	// Slice-3 codes. CodePropUnsupported remains the stable code for a prop
	// that cannot be represented (a prop with state, or a prop initializer).
	CodeImportDropped        = "UI_BRIDGE_IMPORT_DROPPED"
	CodeImportUnsupported    = "UI_BRIDGE_IMPORT_UNSUPPORTED"
	CodeNamedArgUnsupported  = "UI_BRIDGE_NAMED_ARG_UNSUPPORTED"
	CodeStructUnsupported    = "UI_BRIDGE_STRUCT_UNSUPPORTED"
	CodeFunctionUnsupported  = "UI_BRIDGE_FUNCTION_UNSUPPORTED"
	CodeBuiltinNativeRewrite = "UI_BRIDGE_BUILTIN_NATIVE_REWRITE"
	CodeUnusedComponent      = "UI_BRIDGE_UNUSED_COMPONENT"
)

// Severity distinguishes a refusal from accepted-with-metadata information.
// The zero value is SeverityError so every existing diagnostic stays an error.
type Severity int

const (
	SeverityError Severity = iota
	SeverityWarning
)

func (s Severity) String() string {
	if s == SeverityWarning {
		return "warning"
	}
	return "error"
}

// TranslateOptions selects optional translation policies. The zero value keeps
// the strict `@Entry` refusal, so adding options cannot change a caller that
// does not opt in.
type TranslateOptions struct {
	// AllowEntry accepts a legacy `@Entry` decorator as metadata. It is not
	// emitted into canonical source; instead translation succeeds and records
	// a SeverityWarning with CodeEntryMetadata. Canonical NilLang has no
	// `@Entry`, and dropping the decorator does not change the component body
	// or render tree, so this does not pretend the decorator exists. Choosing
	// and wiring an entry point remains the caller's responsibility.
	AllowEntry bool
}

// Diagnostic is a single translation result, positioned against the input
// source where the legacy AST or token stream still carries a position.
//
// SeverityWarning diagnostics are informational: they are returned alongside a
// successful translation and never make Translate return an error.
type Diagnostic struct {
	Code     string
	Message  string
	Filename string
	Line     int
	Column   int
	Severity Severity
}

// IsError reports whether the diagnostic refuses translation.
func (d Diagnostic) IsError() bool { return d.Severity != SeverityWarning }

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
// the supported slice with the strict default policy (no `@Entry`). It is
// TranslateWithOptions with the zero options.
func Translate(source, filename string) (string, []Diagnostic, error) {
	return TranslateWithOptions(source, filename, TranslateOptions{})
}

// TranslateWithOptions is Translate with explicit policies. On any
// error-severity refusal it returns an empty canonical source, the diagnostics
// that explain the refusal, and a non-nil error. Warnings are returned with a
// successful translation. It never returns partial output: a caller must not
// feed a half-translated program to the canonical gate.
func TranslateWithOptions(source, filename string, options TranslateOptions) (string, []Diagnostic, error) {
	t := &translator{
		source:         source,
		filename:       filename,
		options:        options,
		structs:        make(map[string]*ast.StructDecl),
		structNames:    make(map[string]bool),
		componentNames: make(map[string]bool),
		structured:     make(map[string]bool),
	}

	if strings.TrimSpace(source) == "" {
		t.add(CodeComponentMissing, "empty source: expected at least one `component Name { ... }` declaration", lexer.Position{Filename: filename, Line: 1, Column: 1})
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
	// parser silently reclassifies as state, bare `prop`, named UI arguments).
	scans := scanComponents(tokens)
	for _, scan := range scans {
		t.checkScan(scan)
	}
	t.checkNamedUIArguments(tokens, scans)
	if t.failed() {
		return "", t.diagnostics, t.err()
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
	var functions []*ast.FunctionDecl
	for _, stmt := range program.Statements {
		switch stmt := stmt.(type) {
		case *ast.ComponentDecl:
			components = append(components, stmt)
			t.componentNames[stmt.Name] = true
		case *ast.FunctionDecl:
			functions = append(functions, stmt)
		case *ast.StructDecl:
			if err := t.collectStruct(stmt); err != nil {
				// collectStruct has already emitted the named diagnostic.
				continue
			}
		case *ast.ImportDecl:
			t.checkImport(stmt)
		default:
			t.add(CodeTopLevelUnsupported,
				fmt.Sprintf("top-level %T is not supported by the UI bridge", stmt),
				stmt.NodePos())
		}
	}
	if len(components) == 0 {
		t.add(CodeComponentMissing, "expected at least one `component Name { ... }` declaration", lexer.Position{Filename: filename, Line: 1, Column: 1})
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	// Validate every component before emitting anything. This keeps the
	// all-or-nothing contract: a refusal never returns a partly translated file.
	scansByName := make(map[string]*scannedComponent, len(scans))
	for _, scan := range scans {
		scansByName[scan.name] = scan
	}
	plans := make([]*componentPlan, 0, len(components))
	for _, component := range components {
		plan, ok := t.planComponent(component, scansByName[component.Name])
		if !ok {
			continue
		}
		plans = append(plans, plan)
	}
	t.warnUnusedComponents(components)
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	// Functions are validated before emission too, so a bad function body cannot
	// leave structs/components half written.
	for _, fn := range functions {
		if !t.validateFunction(fn) {
			continue
		}
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	plansByName := make(map[string]*componentPlan, len(plans))
	for _, plan := range plans {
		plansByName[plan.name] = plan
	}

	var chunks []string
	for _, stmt := range program.Statements {
		switch stmt := stmt.(type) {
		case *ast.ImportDecl:
			// Accepted UI import: dropped with a warning during checkImport.
			continue
		case *ast.StructDecl:
			if chunk, ok := t.renderStruct(stmt); ok {
				chunks = append(chunks, chunk)
			}
		case *ast.FunctionDecl:
			if chunk, ok := t.renderFunction(stmt); ok {
				chunks = append(chunks, chunk)
			}
		case *ast.ComponentDecl:
			plan := plansByName[stmt.Name]
			if plan == nil {
				continue
			}
			if chunk, ok := t.renderComponentPlan(plan); ok {
				chunks = append(chunks, chunk)
			}
		}
	}
	if t.failed() {
		return "", t.diagnostics, t.err()
	}

	return strings.Join(chunks, "\n"), t.diagnostics, nil
}

// CheckTranslated translates legacy source and, only if translation succeeds,
// runs the canonical frontend gate on the emitted source. The returned error is
// a translation failure; when it is non-nil the canonical gate was not called
// and the zero Result is returned. A canonical rejection after a successful
// translation is reported through Result.OK/Result.Diagnostics, not through
// the error.
func CheckTranslated(source, filename string) (canonical.Result, []Diagnostic, error) {
	return CheckTranslatedWithOptions(source, filename, TranslateOptions{})
}

// CheckTranslatedWithOptions is CheckTranslated with explicit TranslateOptions.
func CheckTranslatedWithOptions(source, filename string, options TranslateOptions) (canonical.Result, []Diagnostic, error) {
	translated, diagnostics, err := TranslateWithOptions(source, filename, options)
	if err != nil {
		return canonical.Result{}, diagnostics, err
	}
	return canonical.CheckSource(translated, filename), diagnostics, nil
}

// ─── translator state ─────────────────────────────────────────────────────────

type translator struct {
	source   string
	filename string
	options  TranslateOptions

	diagnostics []Diagnostic
	events      []eventDef

	structs        map[string]*ast.StructDecl
	structNames    map[string]bool
	componentNames map[string]bool
	structured     map[string]bool

	eventPrefix         string
	statementCode       string
	currentReturnStruct string
	emptyCounter        int
}

type stateDef struct {
	name string
	typ  string
	init string
}

type propDef struct {
	name string
	typ  string
	pos  lexer.Position
}

type eventDef struct {
	name string
	body string
}

type componentPlan struct {
	name    string
	isEntry bool
	props   []propDef
	states  []stateDef
	decl    *ast.ComponentDecl
}

func (t *translator) add(code, message string, pos lexer.Position) {
	t.addSeverity(SeverityError, code, message, pos)
}

func (t *translator) warn(code, message string, pos lexer.Position) {
	t.addSeverity(SeverityWarning, code, message, pos)
}

func (t *translator) addSeverity(severity Severity, code, message string, pos lexer.Position) {
	filename := pos.Filename
	if filename == "" {
		filename = t.filename
	}
	diag := Diagnostic{Code: code, Message: message, Filename: filename, Line: pos.Line, Column: pos.Column, Severity: severity}
	for _, existing := range t.diagnostics {
		if existing.Code == diag.Code && existing.Filename == diag.Filename && existing.Line == diag.Line && existing.Column == diag.Column {
			return
		}
	}
	t.diagnostics = append(t.diagnostics, diag)
}

func (t *translator) failed() bool { return t.errorCount() > 0 }

func (t *translator) errorCount() int {
	count := 0
	for _, diagnostic := range t.diagnostics {
		if diagnostic.IsError() {
			count++
		}
	}
	return count
}

func (t *translator) err() error {
	if !t.failed() {
		return nil
	}
	var first Diagnostic
	for _, diagnostic := range t.diagnostics {
		if diagnostic.IsError() {
			first = diagnostic
			break
		}
	}
	return fmt.Errorf("uibridge: translation refused (%d diagnostic(s)); first: %s: %s", t.errorCount(), first.Code, first.Message)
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

type scannedProp struct {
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
	props            []scannedProp
	builds           []scannedBlock
	buildSigPos      *lexer.Position
	rootPositions    []lexer.Position
}

// scanComponents returns every top-level component in source order. The legacy
// parser keeps only the first component's build tree when several are present,
// so the pre-scan is also what makes multiple components a supported input.
func scanComponents(tokens []lexer.Token) []*scannedComponent {
	var components []*scannedComponent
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
					if j+1 < len(tokens) && tokens[j+1].Type == lexer.TOKEN_IDENT {
						sc.props = append(sc.props, scannedProp{name: tokens[j+1].Literal, pos: tokens[j+1].Pos})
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
			break
		}
		sc.bodyClose = closeIndex
		if len(sc.builds) > 0 && sc.builds[0].close > sc.builds[0].open {
			sc.rootPositions = countRoots(tokens, sc.builds[0].open, sc.builds[0].close)
		}
		components = append(components, sc)
		i = closeIndex
	}
	return components
}

// collectPrefixDecorators finds the contiguous decorators immediately before the
// component keyword. Scanning backwards is what keeps a previous component's
// @Entry from being attributed to the next component.
func collectPrefixDecorators(tokens []lexer.Token, limit int) []scannedDecorator {
	var decorators []scannedDecorator
	for j := limit - 1; j >= 1; j -= 2 {
		if tokens[j].Type != lexer.TOKEN_IDENT || tokens[j-1].Type != lexer.TOKEN_AT {
			break
		}
		decorators = append([]scannedDecorator{{name: tokens[j].Literal, pos: tokens[j].Pos}}, decorators...)
	}
	return decorators
}

// checkNamedUIArguments refuses `Name(label: value)` inside a build tree. The
// legacy parser only understands positional widget arguments, so a named
// argument otherwise surfaces as a generic parse error or is silently skipped.
func (t *translator) checkNamedUIArguments(tokens []lexer.Token, scans []*scannedComponent) {
	for _, sc := range scans {
		for _, build := range sc.builds {
			t.scanNamedArguments(tokens, build.open, build.close)
		}
	}
}

func (t *translator) scanNamedArguments(tokens []lexer.Token, open, close int) {
	if open < 0 || close <= open {
		return
	}
	for i := open + 1; i < close; i++ {
		if tokens[i].Type != lexer.TOKEN_LPAREN {
			continue
		}
		if i == 0 || tokens[i-1].Type != lexer.TOKEN_IDENT {
			continue
		}
		t.scanCallArguments(tokens, i+1, matchingParen(tokens, i))
	}
}

func (t *translator) scanCallArguments(tokens []lexer.Token, start, close int) {
	if close <= start {
		return
	}
	braceDepth := 0
	parenDepth := 0
	for i := start; i < close; i++ {
		switch tokens[i].Type {
		case lexer.TOKEN_LBRACE:
			braceDepth++
			continue
		case lexer.TOKEN_RBRACE:
			if braceDepth > 0 {
				braceDepth--
			}
			continue
		case lexer.TOKEN_LPAREN:
			parenDepth++
			continue
		case lexer.TOKEN_RPAREN:
			if parenDepth > 0 {
				parenDepth--
			}
			continue
		}
		if braceDepth != 0 || parenDepth != 0 || tokens[i].Type != lexer.TOKEN_IDENT {
			continue
		}
		if i+1 < close && tokens[i+1].Type == lexer.TOKEN_COLON {
			t.add(CodeNamedArgUnsupported, fmt.Sprintf("named UI argument %q is not supported; pass widget and component arguments positionally", tokens[i].Literal), tokens[i].Pos)
		}
	}
}

func matchingParen(tokens []lexer.Token, open int) int {
	if open < 0 || open >= len(tokens) || tokens[open].Type != lexer.TOKEN_LPAREN {
		return -1
	}
	depth := 0
	for i := open; i < len(tokens); i++ {
		switch tokens[i].Type {
		case lexer.TOKEN_LPAREN:
			depth++
		case lexer.TOKEN_RPAREN:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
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
			t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s on the component declaration is not supported", decorator.name), decorator.pos)
		}
	}
	for _, decorator := range sc.decorators {
		switch strings.ToLower(decorator.name) {
		case "state", "prop":
			// Supported field decorators.
		case "entry":
			t.add(CodeEntryUnsupported, "@Entry is only supported on the component declaration", decorator.pos)
		default:
			t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s is not supported", decorator.name), decorator.pos)
		}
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

// ─── top-level declarations and component plans ───────────────────────────────

// uiImportAllowlist is deliberately exact rather than prefix-based. Dropping an
// import is only safe for a module whose names are legacy UI vocabulary and
// whose runtime meaning canonical NilLang does not need to import.
var uiImportAllowlist = map[string]bool{
	"alap/web":          true,
	"alap/ui":           true,
	"alap/ui/widgets":   true,
	"alap/ui/modifiers": true,
}

func (t *translator) checkImport(decl *ast.ImportDecl) {
	if uiImportAllowlist[decl.From] {
		t.warn(CodeImportDropped, fmt.Sprintf("UI-only import from %q is dropped; canonical NilLang does not need the legacy widget import", decl.From), decl.Pos)
		return
	}
	t.add(CodeImportUnsupported, fmt.Sprintf("import from %q is not a UI-only module; only %s are dropped", decl.From, importAllowlistText()), decl.Pos)
}

func importAllowlistText() string {
	paths := make([]string, 0, len(uiImportAllowlist))
	for path := range uiImportAllowlist {
		paths = append(paths, strconv.Quote(path))
	}
	sort.Strings(paths)
	return strings.Join(paths, ", ")
}

func (t *translator) collectStruct(decl *ast.StructDecl) error {
	if len(decl.Decorators) > 0 {
		t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s on struct %s is not supported", decl.Decorators[0].Name, decl.Name), decl.Decorators[0].Pos)
		return fmt.Errorf("unsupported struct decorator")
	}
	if len(decl.TypeParams) > 0 {
		t.add(CodeStructUnsupported, fmt.Sprintf("generic struct %s is not supported", decl.Name), decl.Pos)
		return fmt.Errorf("unsupported generic struct")
	}
	for _, field := range decl.Fields {
		if field.Optional {
			t.add(CodeStructUnsupported, fmt.Sprintf("optional field %q in struct %s is not supported", field.Name, decl.Name), field.Pos)
			return fmt.Errorf("unsupported optional struct field")
		}
		if _, ok := typeText(field.Type); !ok {
			t.add(CodeStructUnsupported, fmt.Sprintf("field %q in struct %s uses a type the bridge cannot translate", field.Name, decl.Name), field.Pos)
			return fmt.Errorf("unsupported struct field type")
		}
	}
	t.structs[decl.Name] = decl
	t.structNames[decl.Name] = true
	return nil
}

func (t *translator) renderStruct(decl *ast.StructDecl) (string, bool) {
	if decl == nil {
		return "", false
	}
	var builder strings.Builder
	builder.WriteString("struct ")
	builder.WriteString(decl.Name)
	builder.WriteString(" {\n")
	for _, field := range decl.Fields {
		typ, ok := typeText(field.Type)
		if !ok {
			return "", false
		}
		builder.WriteString("  ")
		builder.WriteString(field.Name)
		builder.WriteString(": ")
		builder.WriteString(typ)
		builder.WriteString(",\n")
	}
	builder.WriteString("}\n")
	return builder.String(), true
}

func (t *translator) planComponent(component *ast.ComponentDecl, scan *scannedComponent) (*componentPlan, bool) {
	if component.IsEntry {
		if t.options.AllowEntry {
			t.warn(CodeEntryMetadata, "@Entry is accepted as legacy entry metadata; it has no canonical NilLang equivalent and is not emitted", component.Pos)
		} else {
			t.add(CodeEntryUnsupported, "@Entry components are not supported by default; pass TranslateOptions{AllowEntry: true} to treat @Entry as metadata, or choose an entry point separately", component.Pos)
		}
	}
	if len(component.Lifecycle) > 0 {
		t.add(CodeLifecycleUnsupported, "lifecycle and function members are not supported inside a component", component.Lifecycle[0].Pos)
	}
	if len(component.Methods) > 0 {
		t.add(CodeLifecycleUnsupported, "component methods are not supported", component.Methods[0].Pos)
	}
	if component.BuildBody == nil {
		t.add(CodeBuildSignature, "component must declare exactly one build() block with a single root widget", component.Pos)
	}

	plan := &componentPlan{name: component.Name, isEntry: component.IsEntry, decl: component}

	propFields := make(map[string]*ast.UIPropField)
	for _, field := range component.PropFields {
		propFields[field.Name] = field
	}
	propPositions := make(map[string]lexer.Position)
	for _, prop := range scanProps(scan) {
		propPositions[prop.name] = prop.pos
	}
	stateFields := make([]*ast.UIStateField, 0, len(component.StateFields))
	for _, field := range component.StateFields {
		if _, isProp := propPositions[field.Name]; isProp {
			continue
		}
		stateFields = append(stateFields, field)
	}

	// @Prop fields are already separated by the parser; bare `prop name: T`
	// fields are reclassified by the legacy parser as state, so move them back
	// using the token scan's positions.
	for _, prop := range scanProps(scan) {
		if field, ok := propFields[prop.name]; ok {
			plan.props = append(plan.props, t.makePropDef(prop.name, field.Type, field.Init, field.Pos))
			delete(propFields, prop.name)
			continue
		}
		var matched *ast.UIStateField
		for _, field := range component.StateFields {
			if field.Name == prop.name {
				matched = field
				break
			}
		}
		if matched != nil {
			plan.props = append(plan.props, t.makePropDef(matched.Name, matched.Type, matched.Init, matched.Pos))
		} else {
			plan.props = append(plan.props, t.makePropDef(prop.name, nil, nil, prop.pos))
		}
	}
	for _, field := range propFields {
		plan.props = append(plan.props, t.makePropDef(field.Name, field.Type, field.Init, field.Pos))
	}
	sort.SliceStable(plan.props, func(i, j int) bool {
		if plan.props[i].pos.Line != plan.props[j].pos.Line {
			return plan.props[i].pos.Line < plan.props[j].pos.Line
		}
		return plan.props[i].pos.Column < plan.props[j].pos.Column
	})

	if len(plan.props) > 0 && len(stateFields) > 0 {
		t.add(CodePropUnsupported, fmt.Sprintf("component %s combines props with @State fields; canonical NilLang has no prop grammar, so this cannot be represented without dropping one side", component.Name), plan.props[0].pos)
	}
	for _, field := range stateFields {
		typ, ok := typeText(field.Type)
		if !ok {
			t.add(CodeStateUnsupported, fmt.Sprintf("state %q uses a type annotation the bridge cannot translate", field.Name), field.Pos)
			continue
		}
		plan.states = append(plan.states, stateDef{name: field.Name, typ: typ})
	}
	if t.failed() {
		return nil, false
	}

	// State initializers are translated once, with state/prop names available for
	// member reads. The build tree is translated later, in source order.
	savedStructured := t.structured
	t.structured = make(map[string]bool)
	for _, prop := range plan.props {
		if t.structNames[prop.typ] {
			t.structured[prop.name] = true
		}
	}
	for _, state := range plan.states {
		if t.structNames[state.typ] {
			t.structured[state.name] = true
		}
	}
	for i, field := range stateFields {
		if field.Init == nil || i >= len(plan.states) {
			continue
		}
		value, ok := t.emitExpression(field.Init)
		if !ok {
			t.add(CodeStateUnsupported, fmt.Sprintf("state %q has an initializer the bridge cannot translate", field.Name), field.Pos)
			continue
		}
		plan.states[i].init = value
	}
	t.structured = savedStructured
	if t.failed() {
		return nil, false
	}
	return plan, true
}

func scanProps(scan *scannedComponent) []scannedProp {
	if scan == nil {
		return nil
	}
	return scan.props
}

func (t *translator) makePropDef(name string, annotation *ast.TypeAnnotation, init ast.Expression, pos lexer.Position) propDef {
	prop := propDef{name: name, pos: pos}
	if init != nil {
		t.add(CodePropUnsupported, fmt.Sprintf("prop %q has an initializer; canonical function parameters cannot carry a default, so the prop is refused instead of dropping the default", name), pos)
	}
	typ, ok := typeText(annotation)
	if !ok {
		t.add(CodePropUnsupported, fmt.Sprintf("prop %q uses a type annotation the bridge cannot translate", name), pos)
	} else {
		prop.typ = typ
	}
	return prop
}

func (t *translator) warnUnusedComponents(components []*ast.ComponentDecl) {
	if len(components) < 2 {
		return
	}
	used := make(map[string]bool)
	var walk func(node *ast.UINode)
	walk = func(node *ast.UINode) {
		if node == nil {
			return
		}
		if t.componentNames[node.Widget] {
			used[node.Widget] = true
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	for _, component := range components {
		walk(component.BuildBody)
	}
	for _, component := range components {
		if component.IsEntry || used[component.Name] {
			continue
		}
		t.warn(CodeUnusedComponent, fmt.Sprintf("component %s is not used by another component; it is still emitted so it is not silently dropped", component.Name), component.Pos)
	}
}

func (t *translator) validateFunction(fn *ast.FunctionDecl) bool {
	if len(fn.Decorators) > 0 {
		t.add(CodeDecoratorUnsupported, fmt.Sprintf("decorator @%s on function %s is not supported", fn.Decorators[0].Name, fn.Name), fn.Decorators[0].Pos)
		return false
	}
	if fn.Async {
		t.add(CodeFunctionUnsupported, fmt.Sprintf("async function %s is not supported", fn.Name), fn.Pos)
		return false
	}
	if len(fn.TypeParams) > 0 {
		t.add(CodeFunctionUnsupported, fmt.Sprintf("generic function %s is not supported", fn.Name), fn.Pos)
		return false
	}
	if fn.Body == nil {
		t.add(CodeFunctionUnsupported, fmt.Sprintf("function %s has no body", fn.Name), fn.Pos)
		return false
	}
	for _, param := range fn.Params {
		if param.Rest || param.Optional || param.DefaultValue != nil {
			t.add(CodeFunctionUnsupported, fmt.Sprintf("parameter %q of function %s has a rest/optional/default form the bridge cannot translate", param.Name, fn.Name), param.Pos)
			return false
		}
		if _, ok := typeText(param.Type); !ok {
			t.add(CodeFunctionUnsupported, fmt.Sprintf("parameter %q of function %s uses a type the bridge cannot translate", param.Name, fn.Name), param.Pos)
			return false
		}
	}
	if _, ok := typeText(fn.ReturnType); !ok {
		t.add(CodeFunctionUnsupported, fmt.Sprintf("return type of function %s cannot be translated", fn.Name), fn.Pos)
		return false
	}
	return true
}

func (t *translator) renderFunction(fn *ast.FunctionDecl) (string, bool) {
	if fn == nil || !t.validateFunction(fn) {
		return "", false
	}
	savedStructured := t.structured
	savedCode := t.statementCode
	savedReturn := t.currentReturnStruct
	t.structured = make(map[string]bool)
	t.statementCode = CodeFunctionUnsupported
	t.currentReturnStruct = ""
	if typ, ok := typeText(fn.ReturnType); ok && t.structNames[typ] {
		t.currentReturnStruct = typ
	}
	params := make([]string, 0, len(fn.Params))
	for _, param := range fn.Params {
		typ, _ := typeText(param.Type)
		rendered := param.Name
		if typ != "" {
			rendered += ": " + typ
		}
		if t.structNames[typ] {
			t.structured[param.Name] = true
		}
		params = append(params, rendered)
	}
	lines, ok := t.emitStatements(fn.Body.Body, 1)
	t.structured = savedStructured
	t.statementCode = savedCode
	t.currentReturnStruct = savedReturn
	if !ok {
		return "", false
	}

	var builder strings.Builder
	builder.WriteString("fn ")
	builder.WriteString(fn.Name)
	builder.WriteString("(")
	builder.WriteString(strings.Join(params, ", "))
	builder.WriteString(")")
	if ret, ok := typeText(fn.ReturnType); ok && ret != "" {
		builder.WriteString(" -> ")
		builder.WriteString(ret)
	}
	builder.WriteString(" {\n")
	for _, line := range lines {
		builder.WriteString(line)
		builder.WriteString("\n")
	}
	builder.WriteString("}\n")
	return builder.String(), true
}

// ─── widget translation ───────────────────────────────────────────────────────

func (t *translator) emitNode(node *ast.UINode) (string, bool) {
	if node == nil {
		return "", false
	}
	if t.componentNames[node.Widget] {
		return t.emitComponentCall(node)
	}
	widget, ok := canonicalWidget(node.Widget)
	if !ok {
		t.add(CodeWidgetUnsupported, fmt.Sprintf("widget %q is not supported by the UI bridge", node.Widget), node.Pos)
		return "", false
	}

	positional := ""
	switch widget {
	case "Text", "Button", "Image":
		if len(node.Args) != 1 {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s requires exactly one positional string/number expression", widget), node.Pos)
			return "", false
		}
		value, ok := t.emitExpression(node.Args[0])
		if !ok {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s argument is not a supported string/number expression", widget), node.Args[0].NodePos())
			return "", false
		}
		positional = value
	default:
		if len(node.Args) != 0 {
			t.add(CodeArgUnsupported, fmt.Sprintf("%s does not accept positional arguments", widget), node.Pos)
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
			t.add(CodeEventUnsupported, "events are only supported on Button", node.Pos)
			return "", false
		}
		if len(node.EventHandlers) > 1 {
			t.add(CodeEventUnsupported, "Button accepts exactly one onClick handler", node.Pos)
			return "", false
		}
		event := node.EventHandlers[0]
		if event.Name != "onClick" {
			t.add(CodeEventUnsupported, fmt.Sprintf("event %q is not supported; only onClick is translated", event.Name), node.Pos)
			return "", false
		}
		body, ok := t.eventBody(event.Handler, node.Pos)
		if !ok {
			return "", false
		}
		eventName = fmt.Sprintf("%sclick%d", t.eventPrefix, len(t.events))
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

// emitComponentCall lowers a child component use to a canonical call
// expression. Positional arguments only: canonical has no named-argument form
// for a call and the legacy parser does not retain names anyway.
func (t *translator) emitComponentCall(node *ast.UINode) (string, bool) {
	if len(node.Modifiers) > 0 {
		t.add(CodeModifierUnsupported, fmt.Sprintf("modifiers on child component call %s are not supported; apply them inside the child", node.Widget), node.Pos)
		return "", false
	}
	if len(node.EventHandlers) > 0 {
		t.add(CodeEventUnsupported, fmt.Sprintf("events on child component call %s are not supported", node.Widget), node.Pos)
		return "", false
	}
	if len(node.Children) > 0 {
		t.add(CodeArgUnsupported, fmt.Sprintf("child component call %s cannot contain child widgets in this bridge", node.Widget), node.Pos)
		return "", false
	}
	args := make([]string, 0, len(node.Args))
	for _, arg := range node.Args {
		value, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeArgUnsupported, fmt.Sprintf("argument to child component %s is not translatable", node.Widget), arg.NodePos())
			return "", false
		}
		args = append(args, value)
	}
	return node.Widget + "(" + strings.Join(args, ", ") + ")", true
}

func canonicalWidget(name string) (string, bool) {
	switch name {
	case "Column", "Row", "Text", "Button", "Spacer", "Divider", "Image", "Card", "ScrollView":
		return name, true
	}
	return "", false
}

func (t *translator) emitModifier(modifier *ast.UIModifier, owner lexer.Position) (key, value string, ok bool) {
	name := modifier.Name
	args := modifier.Args

	requireOne := func() (ast.Expression, bool) {
		if len(args) != 1 {
			t.add(CodeModifierUnsupported, fmt.Sprintf("modifier %s requires exactly one argument in slice 3", name), owner)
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
			t.add(CodeModifierUnsupported, "fontSize expects a numeric literal in slice 3", arg.NodePos())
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
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s expects a string literal in slice 3", name), arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "padding", "margin":
		// Canonical hash literals accept arbitrary keys. `margin` is therefore
		// a normal hash prop; cmd/nil/render.go ignores keys it does not read
		// rather than rejecting the component.
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		if !isNumberExpression(arg) {
			if _, isObject := arg.(*ast.ObjectLiteral); !isObject {
				t.add(CodeModifierUnsupported, fmt.Sprintf("%s expects a number or object literal in slice 3", name), arg.NodePos())
				return "", "", false
			}
		}
		expr, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s argument is not translatable in slice 3", name), arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "width", "height":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		if !isNumberExpression(arg) && !isStringExpression(arg) {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s expects a number or string literal", name), arg.NodePos())
			return "", "", false
		}
		expr, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeModifierUnsupported, fmt.Sprintf("%s argument is not translatable", name), arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "borderRadius":
		arg, ok := requireOne()
		if !ok {
			return "", "", false
		}
		if !isNumberExpression(arg) {
			t.add(CodeModifierUnsupported, "borderRadius expects a numeric literal", arg.NodePos())
			return "", "", false
		}
		expr, ok := t.emitExpression(arg)
		if !ok {
			t.add(CodeModifierUnsupported, "borderRadius argument is not translatable", arg.NodePos())
			return "", "", false
		}
		return name, expr, true
	case "bold":
		if len(args) != 0 {
			t.add(CodeModifierUnsupported, "bold takes no arguments in slice 3", owner)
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
			t.add(CodeModifierUnsupported, "fontWeight supports only \"bold\" in slice 3", arg.NodePos())
			return "", "", false
		}
		return "bold", "true", true
	default:
		t.add(CodeModifierUnsupported, fmt.Sprintf("modifier %q is not supported in slice 3", name), owner)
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

// eventBody re-renders a block handler from the parsed AST rather than copying
// its source text. Copying was safe for slice 1, where every statement was
// emitted verbatim, but slice 3 rewrites `x.toString()` to canonical `str(x)`
// and `x.length` to canonical `len(x)`; a verbatim copy would leak legacy-only
// syntax into the canonical gate.
func (t *translator) eventBody(handler ast.Expression, owner lexer.Position) (string, bool) {
	arrow, ok := handler.(*ast.ArrowFuncExpr)
	if !ok {
		t.add(CodeEventUnsupported, "onClick must use a block handler (`onClick => { ... }`)", owner)
		return "", false
	}
	block, ok := arrow.Body.(*ast.BlockStatement)
	if !ok {
		t.add(CodeEventUnsupported, "onClick must use a block handler (`onClick => { ... }`)", owner)
		return "", false
	}
	lines, ok := t.emitStatements(block.Body, 0)
	if !ok {
		return "", false
	}
	return strings.Join(lines, "\n"), true
}

// emitStatements renders a block's statements one per line. Indentation is
// relative: renderComponent prefixes every line with its own handler indent.
func (t *translator) emitStatements(statements []ast.Statement, depth int) ([]string, bool) {
	lines := make([]string, 0, len(statements))
	for _, statement := range statements {
		statementLines, ok := t.emitStatement(statement, depth)
		if !ok {
			return nil, false
		}
		lines = append(lines, statementLines...)
	}
	return lines, true
}

func (t *translator) statementErrorCode() string {
	if t.statementCode != "" {
		return t.statementCode
	}
	return CodeEventUnsupported
}

func (t *translator) emitStatement(statement ast.Statement, depth int) ([]string, bool) {
	indent := strings.Repeat("  ", depth)
	switch statement := statement.(type) {
	case *ast.VarDecl:
		if statement.Kind == "var" {
			t.add(t.statementErrorCode(), "only let/const declarations are supported", statement.Pos)
			return nil, false
		}
		typ := ""
		if statement.Type != nil {
			var ok bool
			typ, ok = typeText(statement.Type)
			if !ok {
				t.add(t.statementErrorCode(), "declaration type annotation cannot be translated", statement.Pos)
				return nil, false
			}
		}
		declaration := statement.Kind + " " + statement.Name
		if typ != "" {
			declaration += ": " + typ
		}
		var prelude []string
		if statement.Init != nil {
			value, extra, ok := t.emitValueForType(statement.Init, typ, depth)
			if !ok {
				t.add(t.statementErrorCode(), "initializer is not translatable", statement.Pos)
				return nil, false
			}
			prelude = extra
			declaration += " = " + value
		}
		if typ != "" && t.structNames[typ] {
			t.structured[statement.Name] = true
		}
		return append(prelude, indent+declaration+";"), true

	case *ast.ExprStatement:
		switch expression := statement.Expr.(type) {
		case *ast.AssignExpr:
			if expression.Op != "=" && expression.Op != "+=" && expression.Op != "-=" {
				t.add(t.statementErrorCode(), fmt.Sprintf("assignment operator %q is not supported", expression.Op), statement.Pos)
				return nil, false
			}
			target, ok := t.emitExpression(expression.Left)
			if !ok {
				t.add(t.statementErrorCode(), "assignment target must be a name or a field of a struct value", statement.Pos)
				return nil, false
			}
			value, ok := t.emitExpression(expression.Right)
			if !ok {
				t.add(t.statementErrorCode(), "assignment expression is not translatable", statement.Pos)
				return nil, false
			}
			return []string{indent + target + " " + expression.Op + " " + value + ";"}, true

		case *ast.CallExpr:
			if len(expression.TypeArgs) != 0 {
				t.add(t.statementErrorCode(), "generic calls are not supported", statement.Pos)
				return nil, false
			}
			if callee, ok := expression.Callee.(*ast.MemberExpr); ok && callee.Property == "push" {
				// Preserve mutation: legacy `a.push(x)` updates `a`, while the
				// canonical push builtin returns a new array. Assigning the
				// result back keeps the observable behaviour.
				if len(expression.Arguments) != 1 {
					t.add(t.statementErrorCode(), "push takes exactly one argument", statement.Pos)
					return nil, false
				}
				target, ok := t.emitExpression(callee.Object)
				if !ok {
					t.add(t.statementErrorCode(), "push receiver is not translatable", statement.Pos)
					return nil, false
				}
				value, ok := t.emitExpression(expression.Arguments[0])
				if !ok {
					t.add(t.statementErrorCode(), "push argument is not translatable", expression.Arguments[0].NodePos())
					return nil, false
				}
				return []string{indent + target + " = push(" + target + ", " + value + ");"}, true
			}
			callee, ok := expression.Callee.(*ast.Identifier)
			if !ok {
				t.add(t.statementErrorCode(), "call target must name a function directly", statement.Pos)
				return nil, false
			}
			arguments := make([]string, 0, len(expression.Arguments))
			for _, argument := range expression.Arguments {
				value, ok := t.emitExpression(argument)
				if !ok {
					t.add(t.statementErrorCode(), "call argument is not translatable", argument.NodePos())
					return nil, false
				}
				arguments = append(arguments, value)
			}
			return []string{indent + callee.Name + "(" + strings.Join(arguments, ", ") + ");"}, true
		}

	case *ast.ReturnStatement:
		if statement.Value == nil {
			return []string{indent + "return;"}, true
		}
		value, prelude, ok := t.emitValueForType(statement.Value, t.currentReturnStruct, depth)
		if !ok {
			t.add(t.statementErrorCode(), "return value is not translatable", statement.Pos)
			return nil, false
		}
		return append(prelude, indent+"return "+value+";"), true

	case *ast.IfStatement:
		return t.emitIfStatement(statement, depth)
	}
	t.add(t.statementErrorCode(), fmt.Sprintf("statement %T is not supported", statement), statement.NodePos())
	return nil, false
}

// emitValueForType emits a value and, when the target type is a declared struct
// and the value is a legacy object literal, reconstructs the canonical named
// struct literal (`Post { ... }`). It also hoists typed empty array literals:
// canonical infers `[]` as List<Any>, which is not assignable to Array<String>,
// and an annotated let is the one canonical form that pins the element type.
func (t *translator) emitValueForType(expression ast.Expression, typeName string, depth int) (value string, prelude []string, ok bool) {
	object, isObject := expression.(*ast.ObjectLiteral)
	if !isObject || typeName == "" || !t.structNames[typeName] {
		value, ok := t.emitExpression(expression)
		return value, nil, ok
	}
	decl := t.structs[typeName]
	fieldTypes := make(map[string]*ast.TypeAnnotation, len(decl.Fields))
	if decl != nil {
		for _, field := range decl.Fields {
			fieldTypes[field.Name] = field.Type
		}
	}
	indent := strings.Repeat("  ", depth)
	parts := make([]string, 0, len(object.Fields))
	for _, field := range object.Fields {
		fieldValue := ""
		if annotation, known := fieldTypes[field.Name]; known {
			if array, isArray := field.Value.(*ast.ArrayLiteral); isArray && len(array.Elements) == 0 {
				if typ, ok := typeText(annotation); ok && strings.HasPrefix(typ, "Array<") {
					name := fmt.Sprintf("__uibridge_empty_%d", t.emptyCounter)
					t.emptyCounter++
					prelude = append(prelude, indent+"let "+name+": "+typ+" = [];")
					fieldValue = name
				}
			}
		}
		if fieldValue == "" {
			emitted, ok := t.emitExpression(field.Value)
			if !ok {
				return "", nil, false
			}
			fieldValue = emitted
		}
		parts = append(parts, field.Name+": "+fieldValue)
	}
	return typeName + " {" + strings.Join(parts, ", ") + "}", prelude, true
}

// emitIfStatement renders canonical `if`/`else` from the legacy AST. POS uses a
// plain `if`; `else` and `else if` are accepted because they use the same
// canonical statement grammar and cost nothing extra to keep correct.
func (t *translator) emitIfStatement(statement *ast.IfStatement, depth int) ([]string, bool) {
	indent := strings.Repeat("  ", depth)
	condition, ok := t.emitExpression(statement.Condition)
	if !ok {
		t.add(t.statementErrorCode(), "if condition is not translatable", statement.Pos)
		return nil, false
	}
	if statement.Consequent == nil {
		t.add(t.statementErrorCode(), "if statement has no body", statement.Pos)
		return nil, false
	}

	lines := []string{indent + "if " + condition + " {"}
	body, ok := t.emitStatements(statement.Consequent.Body, depth+1)
	if !ok {
		return nil, false
	}
	lines = append(lines, body...)

	switch alternative := statement.Alternative.(type) {
	case nil:
		lines = append(lines, indent+"}")
	case *ast.BlockStatement:
		lines = append(lines, indent+"} else {")
		altBody, ok := t.emitStatements(alternative.Body, depth+1)
		if !ok {
			return nil, false
		}
		lines = append(lines, altBody...)
		lines = append(lines, indent+"}")
	case *ast.IfStatement:
		nested, ok := t.emitIfStatement(alternative, depth)
		if !ok {
			return nil, false
		}
		nested[0] = indent + "} else " + strings.TrimPrefix(nested[0], indent)
		lines = append(lines, nested...)
	default:
		t.add(t.statementErrorCode(), fmt.Sprintf("else branch %T is not supported", alternative), statement.Pos)
		return nil, false
	}
	return lines, true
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
	case *ast.CallExpr:
		return t.emitCallExpression(expression)
	case *ast.MemberExpr:
		return t.emitMemberExpression(expression)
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

// emitCallExpression translates only calls with a proven canonical
// equivalent. A plain `f(args)` is already canonical; `x.toString()` becomes
// `str(x)` because the canonical `str` builtin is registered as
// `str(Any) -> String` and evaluates with object.Inspect(), exactly the string
// the legacy `+` concatenation path used.
func (t *translator) emitCallExpression(call *ast.CallExpr) (string, bool) {
	if len(call.TypeArgs) != 0 {
		t.add(CodeMethodUnsupported, "generic call expressions are not supported", call.Pos)
		return "", false
	}
	switch callee := call.Callee.(type) {
	case *ast.MemberExpr:
		if callee.Optional {
			t.add(CodeMethodUnsupported, "optional method calls are not supported", call.Pos)
			return "", false
		}
		if callee.Property == "push" && len(call.Arguments) == 1 {
			object, ok := t.emitExpression(callee.Object)
			if !ok {
				return "", false
			}
			value, ok := t.emitExpression(call.Arguments[0])
			if !ok {
				return "", false
			}
			return "push(" + object + ", " + value + ")", true
		}
		if callee.Property != "toString" {
			t.add(CodeMethodUnsupported, fmt.Sprintf("method %q has no canonical equivalent; only toString() and push() are translated", callee.Property), call.Pos)
			return "", false
		}
		if len(call.Arguments) != 0 {
			t.add(CodeMethodUnsupported, "toString() takes no arguments", call.Pos)
			return "", false
		}
		object, ok := t.emitExpression(callee.Object)
		if !ok {
			return "", false
		}
		return "str(" + object + ")", true
	case *ast.Identifier:
		if len(call.Arguments) == 0 {
			switch callee.Name {
			case "crypto_uuid", "time_now":
				t.warn(CodeBuiltinNativeRewrite,
					fmt.Sprintf("%s() has no canonical NilLang builtin; emitted as native(%q) to keep the host symbol instead of inventing a value", callee.Name, callee.Name),
					call.Pos)
				return "native(" + quoteString(callee.Name) + ")", true
			}
		}
		arguments := make([]string, 0, len(call.Arguments))
		for _, argument := range call.Arguments {
			value, ok := t.emitExpression(argument)
			if !ok {
				return "", false
			}
			arguments = append(arguments, value)
		}
		return callee.Name + "(" + strings.Join(arguments, ", ") + ")", true
	default:
		t.add(CodeMethodUnsupported, fmt.Sprintf("call target %T has no canonical equivalent", call.Callee), call.Pos)
		return "", false
	}
}

// emitMemberExpression translates the legacy properties with a canonical
// equivalent. `x.length` becomes `len(x)`. Field access is passed through only
// for a value already known to be a declared struct (a prop, a state, a function
// parameter, or a local annotated with a struct type); canonical checks the
// field against that type. An unknown member on a string or primitive is still
// refused, so slice-2 diagnostics like `label.size` do not silently disappear.
func (t *translator) emitMemberExpression(member *ast.MemberExpr) (string, bool) {
	if member.Optional {
		t.add(CodePropertyUnsupported, "optional property access is not supported", member.Pos)
		return "", false
	}
	if member.Property == "length" {
		object, ok := t.emitExpression(member.Object)
		if !ok {
			return "", false
		}
		return "len(" + object + ")", true
	}
	if !t.isStructuredExpression(member.Object) {
		t.add(CodePropertyUnsupported, fmt.Sprintf("property %q has no canonical equivalent; only .length and fields of declared struct values are translated", member.Property), member.Pos)
		return "", false
	}
	object, ok := t.emitExpression(member.Object)
	if !ok {
		return "", false
	}
	return object + "." + member.Property, true
}

func (t *translator) isStructuredExpression(expression ast.Expression) bool {
	switch expression := expression.(type) {
	case *ast.Identifier:
		return t.structured[expression.Name]
	case *ast.MemberExpr:
		return t.isStructuredExpression(expression.Object)
	}
	return false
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
	if annotation.Func != nil || len(annotation.Union) > 0 || len(annotation.Tuple) > 0 || annotation.Array || annotation.Nullable {
		return "", false
	}
	if annotation.Name == "" {
		return "", false
	}
	if len(annotation.Generic) == 0 {
		return annotation.Name, true
	}
	parts := make([]string, 0, len(annotation.Generic))
	for _, generic := range annotation.Generic {
		text, ok := typeText(generic)
		if !ok {
			return "", false
		}
		parts = append(parts, text)
	}
	return annotation.Name + "<" + strings.Join(parts, ", ") + ">", true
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

// renderComponentPlan lowers one validated component according to its shape.
// Stateful components keep a canonical component; stateless components become a
// function with props as parameters, and their build-tree events become named
// top-level helper functions.
func (t *translator) renderComponentPlan(plan *componentPlan) (string, bool) {
	if plan == nil || plan.decl == nil || plan.decl.BuildBody == nil {
		return "", false
	}

	savedStructured := t.structured
	savedPrefix := t.eventPrefix
	savedCode := t.statementCode
	savedReturn := t.currentReturnStruct
	t.structured = make(map[string]bool)
	t.events = nil
	t.statementCode = CodeEventUnsupported
	t.currentReturnStruct = ""

	defer func() {
		t.structured = savedStructured
		t.eventPrefix = savedPrefix
		t.statementCode = savedCode
		t.currentReturnStruct = savedReturn
	}()

	if len(plan.states) > 0 {
		if len(plan.props) > 0 {
			return "", false
		}
		for _, state := range plan.states {
			if t.structNames[state.typ] {
				t.structured[state.name] = true
			}
		}
		t.eventPrefix = ""
		root, ok := t.emitNode(plan.decl.BuildBody)
		if !ok || t.failed() {
			return "", false
		}
		return t.renderComponent(plan.name, plan.states, root, t.events), true
	}

	for _, prop := range plan.props {
		if t.structNames[prop.typ] {
			t.structured[prop.name] = true
		}
	}
	t.eventPrefix = plan.name + "_"
	root, ok := t.emitNode(plan.decl.BuildBody)
	if !ok || t.failed() {
		return "", false
	}
	chunk := t.renderFunctionComponent(plan.name, plan.props, root)
	for _, event := range t.events {
		chunk += t.renderEventHelper(event.name, plan.props, event.body)
	}
	return chunk, true
}

func (t *translator) renderFunctionComponent(name string, props []propDef, root string) string {
	var builder strings.Builder
	builder.WriteString("fn ")
	builder.WriteString(name)
	builder.WriteString("(")
	builder.WriteString(renderProps(props))
	builder.WriteString(") -> Any {\n")
	builder.WriteString("  return {\"type\":\"Page\",\"title\":")
	builder.WriteString(quoteString(name))
	builder.WriteString(",\"content\":[")
	builder.WriteString(root)
	builder.WriteString("]};\n")
	builder.WriteString("}\n")
	return builder.String()
}

func (t *translator) renderEventHelper(name string, props []propDef, body string) string {
	params := renderProps(props)
	if params != "" {
		params += ", "
	}
	params += "payload: Any"

	var builder strings.Builder
	builder.WriteString("fn ")
	builder.WriteString(name)
	builder.WriteString("(")
	builder.WriteString(params)
	builder.WriteString(") -> Void {\n")
	if body := dedent(body); body != "" {
		for _, line := range strings.Split(body, "\n") {
			builder.WriteString("  ")
			builder.WriteString(line)
			builder.WriteString("\n")
		}
	}
	builder.WriteString("}\n")
	return builder.String()
}

func renderProps(props []propDef) string {
	rendered := make([]string, 0, len(props))
	for _, prop := range props {
		if prop.typ == "" {
			rendered = append(rendered, prop.name)
			continue
		}
		rendered = append(rendered, prop.name+": "+prop.typ)
	}
	return strings.Join(rendered, ", ")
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
