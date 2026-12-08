// alapc — NilLang Compiler CLI
// Usage:
//
//	alapc -in program.nil -out program.nabc   # compile to bytecode
//	alapc -run program.nil                     # compile & run immediately
//	alapc -check program.nil                   # type-check only
//	alapc -dump program.nil                    # print AST + disassembly
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	alapcanonical "github.com/joysriramsarkar/alap-framework/compiler/canonical"
	"github.com/joysriramsarkar/alap-framework/compiler/codegen"
	"github.com/joysriramsarkar/alap-framework/compiler/lexer"
	"github.com/joysriramsarkar/alap-framework/compiler/parser"
	"github.com/joysriramsarkar/alap-framework/compiler/types"
	"github.com/joysriramsarkar/alap-framework/runtime/vm"
)

var canonicalCapabilities []string

var (
	inFile    = flag.String("in", "", "Input .nil source file")
	outFile   = flag.String("out", "", "Output .nabc bytecode file")
	runFlag   = flag.Bool("run", false, "Compile and run immediately")
	checkFlag = flag.Bool("check", false, "Type-check only")
	dumpFlag  = flag.Bool("dump", false, "Print AST and bytecode disassembly")
	nabcFlag  = flag.Bool("nabc", false, "Run serialized NABC bytecode instead of compiling NilLang source")

	// canonicalFlag selects canonical NilLang frontend + VM explicitly. There
	// is no silent fallback to the legacy Alap compiler for canonical-only
	// source. UI/component and other Alap extensions remain on legacy Alap.
	canonicalFlag = flag.Bool("canonical", false, "Use canonical NilLang frontend and VM (feature-tagged; no Alap extensions)")
)

func main() {
	flag.Func("capability", "Grant canonical NilLang capability; repeat as needed", func(value string) error { canonicalCapabilities = append(canonicalCapabilities, value); return nil })
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `alapc — NilLang Compiler (Alap Framework)

Usage:
  alapc -in <file.nil> [options]

Options:
`)
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, `
Examples:
  alapc -in hello.nil -run
  alapc -in hello.nil -out hello.nabc
  alapc -in hello.nil -check
  alapc -in hello.nil -dump
`)
	}
	flag.Parse()

	// Allow positional: alapc program.nil
	if *inFile == "" && flag.NArg() > 0 {
		*inFile = flag.Arg(0)
		if *outFile == "" && flag.NArg() > 1 {
			*outFile = flag.Arg(1)
		}
	}

	if *inFile == "" {
		fmt.Fprintln(os.Stderr, "alapc: no input file specified (-in or positional)")
		flag.Usage()
		os.Exit(1)
	}

	if *nabcFlag {
		if !*runFlag {
			fmt.Fprintln(os.Stderr, "alapc: -nabc requires -run")
			os.Exit(1)
		}
		serialized, err := os.ReadFile(*inFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "alapc: cannot read %q: %v\n", *inFile, err)
			os.Exit(1)
		}
		module, err := codegen.Deserialize(serialized)
		if err != nil {
			fmt.Fprintf(os.Stderr, "alapc: cannot deserialize %q: %v\n", *inFile, err)
			os.Exit(1)
		}
		runner := vm.New(module)
		if err := runner.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "alapc: runtime error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	src, err := os.ReadFile(*inFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "alapc: cannot read %q: %v\n", *inFile, err)
		os.Exit(1)
	}

	if *canonicalFlag || os.Getenv("ALAP_CANONICAL_FRONTEND") == "1" {
		runCanonical(*inFile, string(src))
		return
	}

	result := compile(*inFile, string(src))
	if result == nil {
		os.Exit(1)
	}

	if *checkFlag {
		fmt.Printf("✓ %s type-checks OK\n", *inFile)
		return
	}

	if *dumpFlag {
		for _, fn := range result.Functions {
			fmt.Print(fn.Disassemble())
		}
		return
	}

	if *runFlag || *outFile == "" {
		runner := vm.New(result)
		if err := runner.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "alapc: runtime error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	out := *outFile
	if out == "" {
		base := strings.TrimSuffix(filepath.Base(*inFile), filepath.Ext(*inFile))
		out = base + ".nabc"
	}
	bytes := codegen.Serialize(result)
	if err := os.WriteFile(out, bytes, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "alapc: cannot write %q: %v\n", out, err)
		os.Exit(1)
	}
	fmt.Printf("✓ compiled %s → %s (%d bytes)\n", *inFile, out, len(bytes))
}

func runCanonical(filename, src string) {
	options := alapcanonical.Options{Filename: filename, SourceDir: filepath.Dir(filename), Capabilities: canonicalCapabilities}
	if *checkFlag {
		result := alapcanonical.Check(src, options)
		if !result.OK {
			printCanonicalDiagnostics(result)
			os.Exit(1)
		}
		fmt.Printf("✓ %s canonical NilLang type-checks OK\n", filename)
		return
	}
	if *dumpFlag {
		fmt.Fprintln(os.Stderr, "alapc: -canonical does not expose legacy NABC disassembly; use canonical NilLang tooling")
		os.Exit(1)
	}
	if *runFlag || *outFile == "" {
		if err := alapcanonical.Run(src, options); err != nil {
			fmt.Fprintf(os.Stderr, "alapc: canonical runtime error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "alapc: -canonical currently supports -check and -run; canonical bytecode output is not silently emitted in NABC format")
	os.Exit(1)
}

func printCanonicalDiagnostics(result alapcanonical.Result) {
	for _, diagnostic := range result.Diagnostics {
		fmt.Fprintln(os.Stderr, diagnostic)
	}
	for _, parseError := range result.ParseErrors {
		fmt.Fprintln(os.Stderr, "parse:", parseError)
	}
	if len(result.Diagnostics) == 0 && len(result.ParseErrors) == 0 {
		fmt.Fprintln(os.Stderr, result.ErrSummary())
	}
}

// compile runs the full pipeline: lex → parse → typecheck → codegen.
func compile(filename, src string) *codegen.Module {
	// 1. Lex
	l := lexer.New(filename, src)
	tokens := l.Tokenize()
	if len(l.Errors()) > 0 {
		for _, e := range l.Errors() {
			fmt.Fprintln(os.Stderr, "lex:", e)
		}
		return nil
	}

	// 2. Parse
	p := parser.New(filename, tokens)
	prog := p.Parse()
	if len(p.Errors()) > 0 {
		for _, e := range p.Errors() {
			fmt.Fprintln(os.Stderr, "parse:", e)
		}
		return nil
	}

	// 3. Type check
	checker := types.New()
	checker.CheckProgram(prog)
	if len(checker.Errors()) > 0 {
		for _, e := range checker.Errors() {
			fmt.Fprintln(os.Stderr, "type:", e)
		}
		return nil // type errors are fatal: abort before codegen
	}

	// 4. Code generation
	gen := codegen.New(strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename)))
	gen.GenerateProgram(prog)
	if len(gen.Errors()) > 0 {
		for _, e := range gen.Errors() {
			fmt.Fprintln(os.Stderr, "codegen:", e)
		}
		return nil
	}

	return gen.Module()
}
