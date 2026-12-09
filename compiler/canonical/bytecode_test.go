package canonical

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/compiler/codegen"
	nilpkgcompiler "github.com/joysriramsarkar/nilLang/pkg/compiler"
)

func TestBytecodeEmitsCanonicalV2(t *testing.T) {
	source := `fn main() -> Void { let answer: i32 = 42; }`
	image, err := Bytecode(source, Options{Filename: "main.nil"})
	if err != nil {
		t.Fatalf("Bytecode: %v", err)
	}
	if len(image) < 6 || string(image[:4]) != "NABC" {
		t.Fatalf("image header = %x, want NABC", image[:min(6, len(image))])
	}
	if got := binary.BigEndian.Uint16(image[4:6]); got != 2 {
		t.Fatalf("canonical version = %d, want 2 (big-endian)", got)
	}
	if _, err := nilpkgcompiler.DecodeBytecode(image); err != nil {
		t.Fatalf("canonical decoder rejected emitted image: %v", err)
	}
	// The legacy Alap decoder must reject canonical v2 rather than execute it
	// under the wrong layout.
	if _, err := codegen.Deserialize(image); err == nil {
		t.Fatal("legacy codegen.Deserialize accepted canonical v2 bytes")
	} else if !strings.Contains(err.Error(), "unsupported NABC bytecode version") {
		t.Fatalf("legacy decoder error = %v", err)
	}

	second, err := Bytecode(source, Options{Filename: "main.nil"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(image, second) {
		t.Fatal("canonical bytecode output is not deterministic")
	}
}

func TestBytecodeRejectsInvalidSource(t *testing.T) {
	if _, err := Bytecode(`fn main( -> Void {`, Options{Filename: "bad.nil"}); err == nil {
		t.Fatal("expected invalid source to fail")
	}
}

func TestWriteBytecodeFile(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "main.nil")
	if err := os.WriteFile(sourcePath, []byte(`fn main() -> Void { let x: i32 = 1; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(dir, "main.nabc")
	if err := WriteBytecodeFile(sourcePath, outputPath, Options{}); err != nil {
		t.Fatalf("WriteBytecodeFile: %v", err)
	}
	image, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nilpkgcompiler.DecodeBytecode(image); err != nil {
		t.Fatalf("written image does not decode canonically: %v", err)
	}
}
