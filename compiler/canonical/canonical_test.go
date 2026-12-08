package canonical

import (
	"io"
	"os"
	"strings"
	"testing"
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
