package canonical

import (
	"io"
	"os"
	"strings"
	"testing"

	nilcapability "github.com/joysriramsarkar/nilLang/compiler/capability"
)

func TestCanonicalCheckAndRunSource(t *testing.T) {
	source := `fn main() -> Void { let answer: i32 = 42; print(answer); }`
	if result := CheckSource(source, "main.nil"); !result.OK {
		t.Fatalf("check failed: %s", Summary(result))
	}
	if err := Run(source, Options{Filename: "main.nil"}); err != nil {
		t.Fatal(err)
	}
}

func TestCanonicalRunPrintlnWithExplicitStdoutCapability(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := Run("fn main() -> Void { println(\"HELLO\"); }\nmain();", Options{Capabilities: []string{"stdout"}})
	_ = writer.Close()
	os.Stdout = original
	if runErr != nil {
		t.Fatal(runErr)
	}
	output, _ := io.ReadAll(reader)
	_ = reader.Close()
	if !strings.Contains(string(output), "HELLO") {
		t.Fatalf("output=%q", output)
	}
}

func TestCanonicalBuildWasmAndBrowserBundle(t *testing.T) {
	source := `fn main() -> Void { let answer: i32 = 42; }` + "\nmain();"
	module, err := BuildWasm(source, Options{Filename: "main.nil"})
	if err != nil {
		t.Fatal(err)
	}
	if len(module.Binary) < 4 || string(module.Binary[:4]) != "\x00asm" {
		t.Fatalf("invalid wasm %x", module.Binary)
	}
	output := t.TempDir()
	if err := BuildWasmBundle(source, output, "app", Options{Filename: "main.nil"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.wasm", "app.wat", "nil_runtime.js", "index.html"} {
		if _, err := os.Stat(output + string(os.PathSeparator) + name); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestCanonicalRunRejectsLegacyAlapWithoutFallback(t *testing.T) {
	if err := Run(`component App { build() { Text("x") } }`, Options{}); err == nil {
		t.Fatal("legacy Alap source unexpectedly ran on canonical NilLang")
	}
}

// TestCanonicalRunDeniesStdoutWithoutCapability pins the security boundary:
// canonical code may check, but a privileged native call must fail explicitly
// at run time when the capability was not granted. Nothing is written before
// the refusal, and the refusal is the typed DeniedError rather than a stringly
// fallback to the Alap VM.
func TestCanonicalRunDeniesStdoutWithoutCapability(t *testing.T) {
	source := `fn main() -> Void { println("DENIED_OUTPUT"); }
main();`
	if result := CheckSource(source, "denied.nil"); !result.OK {
		t.Fatalf("check failed before runtime capability test: %s", Summary(result))
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := Run(source, Options{Filename: "denied.nil"})
	_ = writer.Close()
	os.Stdout = original
	output, _ := io.ReadAll(reader)
	_ = reader.Close()

	if runErr == nil {
		t.Fatal("println ran without the stdout capability")
	}
	denied, ok := nilcapability.AsDenied(runErr)
	if !ok {
		t.Fatalf("expected *capability.DeniedError, got %T: %v", runErr, runErr)
	}
	if denied.Operation != "println" {
		t.Fatalf("denied operation = %q, want println", denied.Operation)
	}
	if len(denied.Required) != 1 || denied.Required[0] != nilcapability.Stdout {
		t.Fatalf("required capabilities = %v, want [%s]", denied.Required, nilcapability.Stdout)
	}
	if strings.Contains(string(output), "DENIED_OUTPUT") {
		t.Fatalf("capability refusal still produced output: %q", output)
	}
}

// TestCanonicalRunDoesNotFallBackToLegacyUI proves the boundary is an error,
// not a fallback. This source is valid for the legacy Alap pipeline, where it
// would execute main and print the marker. Canonical Run must reject it before
// any Alap VM or UI bridge is consulted.
func TestCanonicalRunDoesNotFallBackToLegacyUI(t *testing.T) {
	source := `@Component
component Counter {
    @State count: i32 = 0

    build() {
        Column {
            Text("Legacy UI marker")
            Button("increment") {
                count = count + 1
            }
        }
    }
}

fn main() -> Void {
    print("LEGACY_FALLBACK_EXECUTED")
}
`
	result := CheckSource(source, "legacy_ui.nil")
	if result.OK {
		t.Fatal("canonical frontend accepted legacy Alap UI/component syntax")
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := Run(source, Options{Filename: "legacy_ui.nil"})
	_ = writer.Close()
	os.Stdout = original
	output, _ := io.ReadAll(reader)
	_ = reader.Close()

	if runErr == nil {
		t.Fatal("legacy Alap UI source ran on canonical NilLang")
	}
	if strings.Contains(string(output), "LEGACY_FALLBACK_EXECUTED") {
		t.Fatalf("legacy Alap VM executed after canonical rejection: %q", output)
	}
}
