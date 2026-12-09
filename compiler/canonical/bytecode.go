package canonical

import (
	"errors"
	"os"
	"path/filepath"

	nilcompiler "github.com/joysriramsarkar/nilLang/compiler/compiler"
	nilpkgcompiler "github.com/joysriramsarkar/nilLang/pkg/compiler"
)

// Bytecode checks canonical NilLang source and encodes the canonical NilLang
// bytecode image (NABC v2, big-endian). It never emits the legacy Alap v1
// encoding: the two formats share a magic but use incompatible layouts, and
// silently writing one under the other's name would be dangerous.
//
// The returned bytes are exactly what nilLang/pkg/compiler.EncodeBytecode
// produces; use the canonical decoder to read them. Alap's legacy
// codegen.Deserialize intentionally rejects this image.
func Bytecode(source string, options Options) ([]byte, error) {
	result := Check(source, options)
	if !result.OK {
		return nil, errors.New(Summary(result))
	}
	if result.Lowered == nil {
		return nil, errors.New("canonical NilLang lowering produced no program")
	}
	compilerInstance := nilcompiler.New()
	if err := compilerInstance.Compile(result.Lowered); err != nil {
		return nil, err
	}
	image, err := nilpkgcompiler.EncodeBytecode(compilerInstance.Bytecode())
	if err != nil {
		return nil, err
	}
	return image, nil
}

// BytecodeFile is Bytecode for a source file. It fills Filename and SourceDir
// when the caller left them empty, matching RunFile/CheckFile.
func BytecodeFile(filename string, options Options) ([]byte, error) {
	source, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	if options.Filename == "" {
		options.Filename = filename
	}
	if options.SourceDir == "" {
		options.SourceDir = filepath.Dir(filename)
	}
	return Bytecode(string(source), options)
}

// WriteBytecodeFile emits canonical NABC v2 bytes to outputPath atomically
// enough for a build artifact: write a sibling temporary file, then rename.
func WriteBytecodeFile(filename, outputPath string, options Options) error {
	image, err := BytecodeFile(filename, options)
	if err != nil {
		return err
	}
	if outputPath == "" {
		return errors.New("canonical bytecode: empty output path")
	}
	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".canonical-nabc-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	moved := false
	defer func() {
		if !moved {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(image); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, outputPath); err != nil {
		// Windows cannot replace an existing file with Rename.
		if removeErr := os.Remove(outputPath); removeErr == nil {
			err = os.Rename(tmpPath, outputPath)
		}
		if err != nil {
			return err
		}
	}
	moved = true
	return nil
}
