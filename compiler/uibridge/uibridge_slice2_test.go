package uibridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

// TestTranslatePOSSlice2Fixture proves the slice-2 constructs individually:
// @Entry metadata, margin, toString -> str, .length -> len, string
// concatenation, a state read as a Text argument, and if/else event bodies.
func TestTranslatePOSSlice2Fixture(t *testing.T) {
	source := readFixture(t, "testdata/pos_slice2.nil")

	translated, diagnostics, err := TranslateWithOptions(source, "pos_slice2.nil", TranslateOptions{AllowEntry: true})
	if err != nil {
		t.Fatalf("TranslateWithOptions returned error: %v\ndiagnostics: %v", err, diagnostics)
	}
	assertOnlyEntryMetadataWarning(t, diagnostics)

	result := canonical.CheckSource(translated, "pos_slice2.nil")
	if !result.OK {
		t.Fatalf("translated source failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}
	if result.Lowered == nil {
		t.Fatal("canonical check produced no lowered program")
	}

	mustContain := []string{
		"component POSSlice2",
		`"margin":{"bottom":8}`,
		`"margin":4`,
		`"content":("Items: " + str(itemCount))`,
		`"content":("Cashier name length: " + str(len(cashier)))`,
		`"label":("Add for " + cashier)`,
		"if (itemCount > 0) {",
		"} else {",
		`statusMsg = ("Added " + str(itemCount));`,
		"on click0(payload)",
	}
	for _, want := range mustContain {
		if !strings.Contains(translated, want) {
			t.Errorf("translated output missing %q\n---\n%s", want, translated)
		}
	}

	forbidden := []string{"@Entry", "@State", "build()", "onClick", ".toString()", ".length"}
	for _, unwanted := range forbidden {
		if strings.Contains(translated, unwanted) {
			t.Errorf("translated output still contains legacy syntax %q\n---\n%s", unwanted, translated)
		}
	}
}

// TestTranslateRealPOSApp is read-only evidence against the shipped POS source.
// It asserts the exact remaining diagnostic set and, because translation
// succeeds, that the emitted source really passes canonical.CheckSource.
func TestTranslateRealPOSApp(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "pos", "src", "pos_app.nil")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read real POS source: %v", err)
	}

	// The strict default still refuses @Entry, and that is the only refusal:
	// nothing else in the real POS source is unsupported in slice 2.
	refused, strictDiagnostics, strictErr := Translate(string(data), "pos_app.nil")
	if strictErr == nil {
		t.Fatalf("default Translate accepted the real POS source:\n%s", refused)
	}
	if got, want := diagnosticCodes(strictDiagnostics), []string{CodeEntryUnsupported}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("strict diagnostic codes = %v, want exactly %v\ndiagnostics: %v", got, want, strictDiagnostics)
	}

	translated, diagnostics, err := TranslateWithOptions(string(data), "pos_app.nil", TranslateOptions{AllowEntry: true})
	if err != nil {
		t.Fatalf("real POS source was refused: %v\ndiagnostics: %v", err, diagnostics)
	}

	gotCodes := diagnosticCodes(diagnostics)
	wantCodes := []string{CodeEntryMetadata}
	if strings.Join(gotCodes, ",") != strings.Join(wantCodes, ",") {
		t.Fatalf("remaining diagnostic codes = %v, want exactly %v\ndiagnostics: %v", gotCodes, wantCodes, diagnostics)
	}
	assertOnlyEntryMetadataWarning(t, diagnostics)

	result := canonical.CheckSource(translated, "pos_app.nil")
	if !result.OK {
		t.Fatalf("real POS translation failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}
	if result.Lowered == nil {
		t.Fatal("canonical check produced no lowered program")
	}
}

// TestEntryPolicy pins both sides of the @Entry policy: strict by default,
// metadata (a warning, not an error) when explicitly allowed.
func TestEntryPolicy(t *testing.T) {
	source := `@Entry
@Component
component EntryScreen {
    @State n: i32 = 0
    build() { Text("hi") }
}`

	translated, diagnostics, err := Translate(source, "entry.nil")
	if err == nil {
		t.Fatalf("default Translate accepted @Entry: %s", translated)
	}
	if !hasCode(diagnostics, CodeEntryUnsupported) {
		t.Fatalf("default Translate diagnostics = %v, want %s", diagnostics, CodeEntryUnsupported)
	}

	translated, diagnostics, err = TranslateWithOptions(source, "entry.nil", TranslateOptions{AllowEntry: true})
	if err != nil {
		t.Fatalf("AllowEntry refused @Entry: %v\ndiagnostics: %v", err, diagnostics)
	}
	assertOnlyEntryMetadataWarning(t, diagnostics)
	if strings.Contains(translated, "@Entry") {
		t.Fatalf("translated output leaked @Entry:\n%s", translated)
	}
	if result := canonical.CheckSource(translated, "entry.nil"); !result.OK {
		t.Fatalf("entry translation failed canonical check: %s\n---\n%s", canonical.Summary(result), translated)
	}
}

func TestSlice2NegativeTable(t *testing.T) {
	tests := []struct {
		name string
		code string
		src  string
	}{
		{
			name: "unsupported method",
			code: CodeMethodUnsupported,
			src: `component BadMethod {
    @State label: string = "x"
    build() { Text(label.toUpperCase()) }
}`,
		},
		{
			name: "toString arguments",
			code: CodeMethodUnsupported,
			src: `component BadToString {
    @State n: i32 = 0
    build() { Text(n.toString(10)) }
}`,
		},
		{
			name: "unsupported property",
			code: CodePropertyUnsupported,
			src: `component BadProperty {
    @State label: string = "x"
    build() { Text(label.size) }
}`,
		},
		{
			name: "optional property",
			code: CodePropertyUnsupported,
			src: `component OptionalProperty {
    @State label: string = "x"
    build() { Text(label?.length) }
}`,
		},
		{
			name: "loop in event",
			code: CodeEventUnsupported,
			src: `component LoopEvent {
    @State n: i32 = 0
    build() {
        Button("go") {
            onClick => {
                while n < 3 {
                    n = n + 1
                }
            }
        }
    }
}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			translated, diagnostics, err := Translate(test.src, "negative_slice2.nil")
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

func assertOnlyEntryMetadataWarning(t *testing.T, diagnostics []Diagnostic) {
	t.Helper()
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %v, want exactly one @Entry metadata warning", diagnostics)
	}
	diagnostic := diagnostics[0]
	if diagnostic.Code != CodeEntryMetadata {
		t.Fatalf("diagnostic code = %s, want %s", diagnostic.Code, CodeEntryMetadata)
	}
	if diagnostic.Severity != SeverityWarning {
		t.Fatalf("diagnostic severity = %s, want warning", diagnostic.Severity)
	}
	if diagnostic.IsError() {
		t.Fatal("metadata warning must not be treated as an error")
	}
}

func diagnosticCodes(diagnostics []Diagnostic) []string {
	codes := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}
