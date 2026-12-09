package uibridge

import (
	"os"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

func TestTranslatePOSLikeFixture(t *testing.T) {
	source := readFixture(t, "testdata/pos_like.nil")

	translated, diagnostics, err := Translate(source, "pos_like.nil")
	if err != nil {
		t.Fatalf("Translate returned error: %v\ndiagnostics: %v", err, diagnostics)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got %v", diagnostics)
	}

	// The emitted source must pass the canonical frontend gate. This is the
	// whole point of the bridge: canonical checking happens after translation.
	result := canonical.CheckSource(translated, "pos_like.nil")
	if !result.OK {
		t.Fatalf("translated source failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}

	mustContain := []string{
		"component POS",
		"state cashier: string",
		"state itemCount: i32",
		"render {",
		`"type":"Page"`,
		`"content":[`,
		`"type":"Column"`,
		`"type":"Row"`,
		`"type":"Text"`,
		`"type":"Button"`,
		`"children":[`,
		`"fontSize":14`,
		`"fontSize":16`,
		`"backgroundColor":"#176BFF"`,
		`"padding":{"horizontal":16,"vertical":12}`,
		`"bold":true`,
		`"label":"Add Apple"`,
		`"event":"click0"`,
		"on click0(payload)",
	}
	for _, want := range mustContain {
		if !strings.Contains(translated, want) {
			t.Errorf("translated output missing %q\n---\n%s", want, translated)
		}
	}

	// Translation must not leave legacy-only syntax in the output.
	forbidden := []string{"@State", "build()", "onClick", "@Component"}
	for _, unwanted := range forbidden {
		if strings.Contains(translated, unwanted) {
			t.Errorf("translated output still contains legacy syntax %q\n---\n%s", unwanted, translated)
		}
	}
}

func TestTranslateIsDeterministic(t *testing.T) {
	source := readFixture(t, "testdata/pos_like.nil")
	first, _, err := Translate(source, "pos_like.nil")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		next, _, err := Translate(source, "pos_like.nil")
		if err != nil {
			t.Fatal(err)
		}
		if next != first {
			t.Fatalf("translation %d differs from the first run", i+2)
		}
	}
}

func TestCheckTranslatedPositive(t *testing.T) {
	source := readFixture(t, "testdata/pos_like.nil")
	result, diagnostics, err := CheckTranslated(source, "pos_like.nil")
	if err != nil {
		t.Fatalf("CheckTranslated returned error: %v diagnostics: %v", err, diagnostics)
	}
	if !result.OK {
		t.Fatalf("canonical gate rejected translated source: %s", canonical.Summary(result))
	}
	if result.Lowered == nil {
		t.Fatal("expected canonical lowering to produce a program")
	}
}

func TestTranslateNegativeTable(t *testing.T) {
	tests := []struct {
		name string
		code string
		src  string
	}{
		{
			name: "entry component",
			code: CodeEntryUnsupported,
			src: `@Component
@Entry
component EntryScreen {
    @State n: i32 = 0
    build() { Column { Text("hi") } }
}`,
		},
		{
			name: "prop decorator",
			code: CodePropUnsupported,
			src: `@Component
component WithProp {
    @Prop title: string = "x"
    @State n: i32 = 0
    build() { Text("hi") }
}`,
		},
		{
			name: "bare prop field",
			code: CodePropUnsupported,
			src: `component WithProp {
    prop title: string = "x"
    @State n: i32 = 0
    build() { Text("hi") }
}`,
		},
		{
			name: "unknown decorator",
			code: CodeDecoratorUnsupported,
			src: `component WithComputed {
    @Computed total: i32 = 1
    @State n: i32 = 0
    build() { Text("hi") }
}`,
		},
		{
			name: "unknown declaration decorator",
			code: CodeDecoratorUnsupported,
			src: `@Widget
component WithWidgetDecorator {
    @State n: i32 = 0
    build() { Text("hi") }
}`,
		},
		{
			name: "unsupported widget",
			code: CodeWidgetUnsupported,
			src: `component WithSlider {
    @State n: i32 = 0
    build() { Slider(1) }
}`,
		},
		{
			name: "unsupported modifier",
			code: CodeModifierUnsupported,
			src: `component WithShadow {
    @State n: i32 = 0
    build() { Text("hi").shadow(2) }
}`,
		},
		{
			name: "multiple roots",
			code: CodeMultipleRoots,
			src: `component TwoRoots {
    build() {
        Column { Text("a") }
        Row { Text("b") }
    }
}`,
		},
		{
			name: "event expression",
			code: CodeEventUnsupported,
			src: `component ExpressionEvent {
    @State n: i32 = 0
    build() { Button("bump") { onClick => bump() } }
}`,
		},
		{
			name: "event on container",
			code: CodeEventUnsupported,
			src: `component ContainerEvent {
    @State n: i32 = 0
    build() { Column { onClick => { n = n + 1 } } }
}`,
		},
		{
			name: "lifecycle method",
			code: CodeLifecycleUnsupported,
			src: `component WithLifecycle {
    @State n: i32 = 0
    build() { Text("hi") }
    fn onMount() { }
}`,
		},
		{
			name: "async lifecycle",
			code: CodeLifecycleUnsupported,
			src: `component WithAsyncLifecycle {
    @State n: i32 = 0
    build() { Text("hi") }
    async fn refresh() { }
}`,
		},
		{
			name: "bad button arguments",
			code: CodeArgUnsupported,
			src: `component BadArgs {
    build() { Button() }
}`,
		},
		{
			name: "too many text arguments",
			code: CodeArgUnsupported,
			src: `component TooManyArgs {
    build() { Text("a", "b") }
}`,
		},
		{
			name: "container positional argument",
			code: CodeArgUnsupported,
			src: `component ContainerArg {
    build() { Column("x") { Text("a") } }
}`,
		},
		{
			name: "parse error",
			code: CodeParse,
			src:  `component Broken { state n: i32 = 0 build() { Text("x") }`,
		},
		{
			name: "missing component",
			code: CodeComponentMissing,
			src:  `fn main() -> Void { print("hi") }`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			translated, diagnostics, err := Translate(test.src, "negative.nil")
			if err == nil {
				t.Fatalf("expected Translate to fail, got source:\n%s", translated)
			}
			if translated != "" {
				t.Fatalf("refused translation must not return partial source, got:\n%s", translated)
			}
			if !hasCode(diagnostics, test.code) {
				t.Fatalf("expected diagnostic code %s, got %v", test.code, diagnostics)
			}

			// CheckTranslated must not run the canonical gate after a failed
			// translation, so the returned Result is the zero value.
			result, gateDiagnostics, gateErr := CheckTranslated(test.src, "negative.nil")
			if gateErr == nil {
				t.Fatal("expected CheckTranslated to fail")
			}
			if result.OK || result.Lowered != nil || result.Program != nil {
				t.Fatalf("canonical gate ran after translation failure: %+v", result)
			}
			if !hasCode(gateDiagnostics, test.code) {
				t.Fatalf("expected diagnostic code %s from CheckTranslated, got %v", test.code, gateDiagnostics)
			}
		})
	}
}

func TestTranslateEmptySource(t *testing.T) {
	for _, source := range []string{"", "   \n\t\n"} {
		translated, diagnostics, err := Translate(source, "empty.nil")
		if err == nil {
			t.Fatal("expected empty source to be refused")
		}
		if translated != "" {
			t.Fatalf("expected empty output, got %q", translated)
		}
		if !hasCode(diagnostics, CodeComponentMissing) {
			t.Fatalf("expected %s, got %v", CodeComponentMissing, diagnostics)
		}
	}
}

func TestDiagnosticsCarryPositions(t *testing.T) {
	source := `component C {
    @State n: i32 = 0
    build() { Text("hi").shadow(2) }
}`
	_, diagnostics, err := Translate(source, "positions.nil")
	if err == nil {
		t.Fatal("expected failure")
	}
	if len(diagnostics) == 0 {
		t.Fatal("expected at least one diagnostic")
	}
	found := false
	for _, diagnostic := range diagnostics {
		if diagnostic.Code != CodeModifierUnsupported {
			continue
		}
		found = true
		if diagnostic.Filename != "positions.nil" {
			t.Errorf("filename = %q, want positions.nil", diagnostic.Filename)
		}
		if diagnostic.Line != 3 {
			t.Errorf("line = %d, want 3", diagnostic.Line)
		}
		if diagnostic.Column <= 0 {
			t.Errorf("column = %d, want a positive source column", diagnostic.Column)
		}
		if !strings.Contains(diagnostic.String(), CodeModifierUnsupported) {
			t.Errorf("Diagnostic.String missing code: %s", diagnostic.String())
		}
	}
	if !found {
		t.Fatalf("no modifier diagnostic in %v", diagnostics)
	}
}

func hasCode(diagnostics []Diagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
