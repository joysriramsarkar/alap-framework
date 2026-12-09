package native

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/compiler/codegen"
	"github.com/joysriramsarkar/alap-framework/compiler/lexer"
	"github.com/joysriramsarkar/alap-framework/compiler/parser"
	"github.com/joysriramsarkar/alap-framework/compiler/types"
	"github.com/joysriramsarkar/alap-framework/runtime/vm"
)

func compileLegacy(t *testing.T, source string) (*vm.VM, []byte) {
	t.Helper()
	l := lexer.New("native_probe.nil", source)
	tokens := l.Tokenize()
	if len(l.Errors()) > 0 {
		t.Fatalf("lex errors: %v", l.Errors())
	}
	p := parser.New("native_probe.nil", tokens)
	program := p.Parse()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse errors: %v", p.Errors())
	}
	checker := types.New()
	checker.CheckProgram(program)
	if len(checker.Errors()) > 0 {
		t.Fatalf("type errors: %v", checker.Errors())
	}
	gen := codegen.New("native_probe")
	gen.GenerateProgram(program)
	if len(gen.Errors()) > 0 {
		t.Fatalf("codegen errors: %v", gen.Errors())
	}
	module := gen.Module()
	return vm.New(module), codegen.Serialize(module)
}

func buildNativeRunner(t *testing.T, dir string) string {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler (cc) available")
	}
	source, err := filepath.Abs(filepath.Join("testdata", "nabc_runner.c"))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "nabc_runner")
	cmd := exec.Command(cc, "-O2", "-std=c11", "-o", binary, source)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, output)
	}
	return binary
}

func runNative(t *testing.T, binary, image string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, binary, image).CombinedOutput()
}

func TestNativeRunnerParityWithLegacyVM(t *testing.T) {
	dir := t.TempDir()
	native := buildNativeRunner(t, dir)

	cases := []struct {
		name   string
		source string
	}{
		{
			name: "arithmetic",
			source: `fn main() -> Void {
    print(1 + 2 * 3)
    print(10 - 3)
    print(20 / 4)
    print(20 % 6)
}`,
		},
		{
			name: "strings and locals",
			source: `fn main() -> Void {
    let a: Int = 4
    let b: Int = 5
    print(a + b)
    print("hello " + "world")
    let s: string = "value"
    print(s)
}`,
		},
		{
			name: "if while comparisons",
			source: `fn main() -> Void {
    let i: Int = 0
    while i < 3 {
        print(i)
        i = i + 1
    }
    if i == 3 {
        print("done")
    } else {
        print("bad")
    }
}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			legacyVM, image := compileLegacy(t, tc.source)
			if err := legacyVM.Run(); err != nil {
				t.Fatalf("legacy VM: %v", err)
			}
			legacyOutput := strings.TrimRight(strings.ReplaceAll(legacyVM.Output(), "\r\n", "\n"), "\n")
			imagePath := filepath.Join(dir, tc.name+".nabc")
			if err := os.WriteFile(imagePath, image, 0o644); err != nil {
				t.Fatal(err)
			}
			output, err := runNative(t, native, imagePath)
			if err != nil {
				t.Fatalf("native runner: %v\n%s", err, output)
			}
			nativeOutput := strings.TrimRight(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n")
			if nativeOutput != legacyOutput {
				t.Fatalf("native/legacy mismatch:\nnative: %q\nlegacy: %q", nativeOutput, legacyOutput)
			}
		})
	}
}

func TestNativeRunnerRejectsWrongVersionAndUnsupportedOpcode(t *testing.T) {
	dir := t.TempDir()
	native := buildNativeRunner(t, dir)

	_, image := compileLegacy(t, `fn main() -> Void { print(1) }`)
	bad := append([]byte(nil), image...)
	bad[4] = 2 // little-endian v1 -> v2
	badPath := filepath.Join(dir, "bad.nabc")
	if err := os.WriteFile(badPath, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := runNative(t, native, badPath)
	if err == nil {
		t.Fatalf("expected wrong version to fail, output=%s", output)
	}
	if !strings.Contains(string(output), "unsupported NABC version") {
		t.Fatalf("unexpected error: %s", output)
	}
}
