package uibridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

// TestTranslateSlice3Fixture proves the slice-3 shape in one place: multiple
// components, props lowered to function parameters, a positional child call, an
// unused prop-only component that is still emitted, a stateful entry component,
// a dropped UI import, a struct declaration, ScrollView, borderRadius and an
// event body preserved as a canonical handler.
func TestTranslateSlice3Fixture(t *testing.T) {
	source := readFixture(t, "testdata/pos_slice3.nil")

	strict, strictDiagnostics, strictErr := Translate(source, "pos_slice3.nil")
	if strictErr == nil {
		t.Fatalf("default Translate accepted @Entry:\n%s", strict)
	}
	if !hasCode(strictDiagnostics, CodeEntryUnsupported) {
		t.Fatalf("strict diagnostics = %v, want %s", strictDiagnostics, CodeEntryUnsupported)
	}

	translated, diagnostics, err := TranslateWithOptions(source, "pos_slice3.nil", TranslateOptions{AllowEntry: true})
	if err != nil {
		t.Fatalf("TranslateWithOptions returned error: %v\ndiagnostics: %v", err, diagnostics)
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.IsError() {
			t.Fatalf("translation succeeded with an error diagnostic: %v", diagnostic)
		}
	}
	for _, code := range []string{CodeEntryMetadata, CodeImportDropped, CodeUnusedComponent} {
		if !hasCode(diagnostics, code) {
			t.Errorf("diagnostics = %v, want warning %s", diagnostics, code)
		}
	}

	result := canonical.CheckSource(translated, "pos_slice3.nil")
	if !result.OK {
		t.Fatalf("translated slice-3 fixture failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}
	if result.Lowered == nil {
		t.Fatal("canonical check produced no lowered program")
	}

	mustContain := []string{
		"struct Post",
		"id: String,",
		"likes: Int,",
		"fn Greeting(name: String) -> Any",
		"fn UnusedBadge(label: String) -> Any",
		"fn Decorated(title: String) -> Any",
		"component Slice3App",
		`Greeting("Joy")`,
		`Decorated("Slice 3")`,
		`"type":"ScrollView"`,
		`"borderRadius":8`,
		`"borderRadius":6`,
		"on click0(payload)",
		`print((`,
		`"count " + str(count)`,
	}
	for _, want := range mustContain {
		if !strings.Contains(translated, want) {
			t.Errorf("translated output missing %q\n---\n%s", want, translated)
		}
	}

	forbidden := []string{"@Entry", "@Component", "@State", "build()", "onClick", ".toString()", "from \"alap/web\""}
	for _, unwanted := range forbidden {
		if strings.Contains(translated, unwanted) {
			t.Errorf("translated output still contains legacy syntax %q\n---\n%s", unwanted, translated)
		}
	}
}

func TestSlice3NegativeTable(t *testing.T) {
	tests := []struct {
		name string
		code string
		src  string
	}{
		{
			name: "named child argument",
			code: CodeNamedArgUnsupported,
			src: `component Greeting {
    prop name: String
    build() { Text(name) }
}

component Bad {
    build() { Column { Greeting(name: "Joy") } }
}`,
		},
		{
			name: "prop with state",
			code: CodePropUnsupported,
			src: `component Bad {
    prop title: String
    @State n: Int = 0
    build() { Text(title) }
}`,
		},
		{
			name: "non UI import",
			code: CodeImportUnsupported,
			src: `import { readFile } from "std/io"

component App {
    build() { Text("x") }
}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			translated, diagnostics, err := Translate(test.src, "negative_slice3.nil")
			if err == nil {
				t.Fatalf("expected failure, got source:\n%s", translated)
			}
			if translated != "" {
				t.Fatalf("refused translation must not return partial source, got:\n%s", translated)
			}
			if !hasCode(diagnostics, test.code) {
				t.Fatalf("expected diagnostic code %s, got %v", test.code, diagnostics)
			}
		})
	}
}

// TestTranslateRealSocialSource is read-only evidence against the shipped social
// example. It asserts source-level success only: canonical parsing, checking and
// lowering. It does not execute the program and does not claim that the social UI
// renders.
func TestTranslateRealSocialSource(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "social", "main.nil")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read real social source: %v", err)
	}

	strict, strictDiagnostics, strictErr := Translate(string(data), "main.nil")
	if strictErr == nil {
		t.Fatalf("default Translate accepted the social @Entry source:\n%s", strict)
	}
	if !hasCode(strictDiagnostics, CodeEntryUnsupported) {
		t.Fatalf("strict diagnostics = %v, want %s", strictDiagnostics, CodeEntryUnsupported)
	}

	translated, diagnostics, err := TranslateWithOptions(string(data), "main.nil", TranslateOptions{AllowEntry: true})
	if err != nil {
		t.Fatalf("real social source was refused: %v\ndiagnostics: %v", err, diagnostics)
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity != SeverityWarning {
			t.Fatalf("social translation produced a non-warning diagnostic: %v", diagnostic)
		}
	}

	result := canonical.CheckSource(translated, "main.nil")
	if !result.OK {
		t.Fatalf("social translation failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}
	if result.Lowered == nil {
		t.Fatal("canonical check produced no lowered social program")
	}

	mustContain := []string{
		"struct Post",
		"fn Header() -> Any",
		"fn Header_click0(payload: Any) -> Void",
		"fn FeedCard(post: Post) -> Any",
		"fn FeedCard_click0(post: Post, payload: Any) -> Void",
		"component App",
		"Header()",
		`"type":"ScrollView"`,
		`"borderRadius":8`,
	}
	for _, want := range mustContain {
		if !strings.Contains(translated, want) {
			t.Errorf("social translation missing %q\n---\n%s", want, translated)
		}
	}
	for _, forbidden := range []string{"@Entry", "@Component", "@State", "build()", "onClick"} {
		if strings.Contains(translated, forbidden) {
			t.Errorf("social translation still contains legacy syntax %q\n---\n%s", forbidden, translated)
		}
	}
	if !strings.Contains(translated, "print(") {
		t.Errorf("event bodies should retain print() when canonical accepts it\n---\n%s", translated)
	}
}
