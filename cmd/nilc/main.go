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

	// legacyFlag names the default pipeline explicitly. It exists so the
	// deprecated path has a rollback switch, not so the default changes: when
	// neither -canonical nor -legacy is set, legacy remains the default.
	legacyFlag = flag.Bool("legacy", false, "Explicitly use the deprecated legacy Alap frontend (the default unless -canonical is set)")
)

// frontendMode identifies which frontend pipeline alapc drives.
type frontendMode int

const (
	frontendLegacy frontendMode = iota
	frontendCanonical
)

const legacyFrontendWarning = "alapc: warning: using the deprecated legacy Alap frontend (explicitly selected); canonical NilLang is the convergence target"

// selectFrontend resolves the frontend selection without touching process
// state so callers and tests do not need to call os.Exit.
//
// Precedence:
//  1. -canonical (explicit flag)
//  2. -legacy (explicit flag)
//  3. ALAP_CANONICAL_FRONTEND=1
//  4. ALAP_LEGACY_FRONTEND=1
//  5. legacy default (no warning: it is still the default pipeline)
//
// -canonical and -legacy together are a usage error. A warning is returned only
// when legacy was explicitly selected; the silent legacy default stays silent.
func selectFrontend(canonicalFlag, legacyFlag bool, getenv func(string) string) (frontendMode, string, error) {
	if canonicalFlag && legacyFlag {
		return frontendLegacy, "", fmt.Errorf("alapc: -canonical and -legacy are mutually exclusive")
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	switch {
	case canonicalFlag:
		return frontendCanonical, "", nil
	case legacyFlag:
		return frontendLegacy, legacyFrontendWarning, nil
	case getenv("ALAP_CANONICAL_FRONTEND") == "1":
		return frontendCanonical, "", nil
	case getenv("ALAP_LEGACY_FRONTEND") == "1":
		return frontendLegacy, legacyFrontendWarning, nil
	default:
		return frontendLegacy, "", nil
	}
}

// canonicalAction is the operation runCanonical performs. Keeping the decision
// pure makes the "refuse, never fall back" behavior testable without os.Exit.
type canonicalAction int

const (
	canonicalCheck canonicalAction = iota
	canonicalRun
	canonicalEmit
)

// selectCanonicalAction rejects flags canonical cannot honor instead of
// silently interpreting them through the legacy Alap pipeline.
func selectCanonicalAction(check, dump, run bool, outFile string) (canonicalAction, error) {
	if check {
		return canonicalCheck, nil
	}
	if dump {
		return canonicalCheck, fmt.Errorf("alapc: -canonical does not expose legacy NABC disassembly; use canonical NilLang tooling")
	}
	if run {
		return canonicalRun, nil
	}
	if outFile != "" {
		return canonicalEmit, nil
	}
	return canonicalRun, nil
}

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

	mode, warning, err := selectFrontend(*canonicalFlag, *legacyFlag, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		flag.Usage()
		os.Exit(2)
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

	if warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}

	src, err := os.ReadFile(*inFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "alapc: cannot read %q: %v\n", *inFile, err)
		os.Exit(1)
	}

	if mode == frontendCanonical {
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

	action, err := selectCanonicalAction(*checkFlag, *dumpFlag, *runFlag, *outFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	switch action {
	case canonicalCheck:
		result := alapcanonical.Check(src, options)
		if !result.OK {
			printCanonicalDiagnostics(result)
			os.Exit(1)
		}
		fmt.Printf("✓ %s canonical NilLang type-checks OK\n", filename)
	case canonicalRun:
		if err := alapcanonical.Run(src, options); err != nil {
			fmt.Fprintf(os.Stderr, "alapc: canonical runtime error: %v\n", err)
			os.Exit(1)
		}
	case canonicalEmit:
		if err := alapcanonical.WriteBytecodeFile(filename, *outFile, options); err != nil {
			fmt.Fprintf(os.Stderr, "alapc: canonical bytecode error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✓ %s canonical NABC v2 bytecode written to %s\n", filename, *outFile)
	}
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
