package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	alapcanonical "github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

// frontendMode identifies which NilLang pipeline an `alap` command drives.
// Legacy stays the default; canonical NilLang is opt-in.
type frontendMode int

const (
	frontendLegacy frontendMode = iota
	frontendCanonical
)

func (m frontendMode) String() string {
	if m == frontendCanonical {
		return "canonical"
	}
	return "legacy"
}

const legacyFrontendWarning = "alap: warning: using the deprecated legacy Alap frontend (explicitly selected); canonical NilLang is the convergence target"

// frontendArgs is the parsed frontend selection plus positional files for a
// command. Keeping flag parsing pure (no os.Exit) makes the "refuse, never
// fall back" rules directly testable.
type frontendArgs struct {
	mode         frontendMode
	warning      string
	files        []string
	capabilities []string
}

// parseFrontendArgs parses the shared frontend selectors for `alap run` and
// `alap check`:
//
//	--canonical/-canonical
//	--legacy/-legacy
//	--frontend=canonical|legacy (also --frontend canonical)
//	--capability/-capability <name> (repeatable; canonical only)
//
// The boolean selectors and --frontend are mutually exclusive. No selector
// stays on the silent legacy default. maxPositional < 0 means unlimited
// positional arguments (used by `check`); otherwise extra arguments are a
// usage error instead of being silently ignored. Capabilities are only valid
// with canonical selection: the legacy pipeline has no grant mechanism, so
// combining --capability with legacy is a usage error rather than a silent
// no-op.
func parseFrontendArgs(command string, args []string, maxPositional int) (frontendArgs, error) {
	var (
		canonicalFlag bool
		legacyFlag    bool
		selectorSet   bool
		selector      frontendMode
		files         []string
		capabilities  []string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			files = append(files, arg)
			continue
		}

		name, value, hasValue := splitFrontendFlag(arg)
		switch name {
		case "canonical":
			if hasValue {
				return frontendArgs{}, fmt.Errorf("%s: --canonical does not take a value", command)
			}
			canonicalFlag = true
		case "legacy":
			if hasValue {
				return frontendArgs{}, fmt.Errorf("%s: --legacy does not take a value", command)
			}
			legacyFlag = true
		case "frontend":
			if !hasValue {
				if i+1 >= len(args) {
					return frontendArgs{}, fmt.Errorf("%s: --frontend requires a value (canonical or legacy)", command)
				}
				i++
				value = args[i]
			}
			mode, ok := parseFrontendName(value)
			if !ok {
				return frontendArgs{}, fmt.Errorf("%s: invalid --frontend value %q (want canonical or legacy)", command, value)
			}
			selectorSet = true
			selector = mode
		case "capability":
			if !hasValue {
				if i+1 >= len(args) {
					return frontendArgs{}, fmt.Errorf("%s: --capability requires a value", command)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return frontendArgs{}, fmt.Errorf("%s: --capability requires a non-empty value", command)
			}
			capabilities = append(capabilities, value)
		default:
			return frontendArgs{}, fmt.Errorf("%s: unknown flag %q (see 'alap help')", command, arg)
		}
	}

	if canonicalFlag && legacyFlag {
		return frontendArgs{}, fmt.Errorf("%s: --canonical and --legacy are mutually exclusive", command)
	}
	if selectorSet && (canonicalFlag || legacyFlag) {
		return frontendArgs{}, fmt.Errorf("%s: --frontend cannot be combined with --canonical or --legacy", command)
	}
	if maxPositional >= 0 && len(files) > maxPositional {
		return frontendArgs{}, fmt.Errorf("%s: unexpected argument %q (accepts at most %d positional argument(s))", command, files[maxPositional], maxPositional)
	}

	result := frontendArgs{files: files, capabilities: capabilities}
	explicitLegacy := legacyFlag
	switch {
	case canonicalFlag:
		result.mode = frontendCanonical
	case selectorSet:
		result.mode = selector
		explicitLegacy = selector == frontendLegacy
	default:
		result.mode = frontendLegacy
	}
	if result.mode == frontendLegacy && len(capabilities) > 0 {
		return frontendArgs{}, fmt.Errorf("%s: --capability requires --canonical (the legacy pipeline has no canonical capability grants)", command)
	}
	if explicitLegacy {
		result.warning = legacyFrontendWarning
	}
	return result, nil
}

// splitFrontendFlag accepts both -flag and --flag spellings and an optional
// =value. Triple-dash spellings remain unknown flags rather than being
// normalised into a supported one.
func splitFrontendFlag(arg string) (name, value string, hasValue bool) {
	name = strings.TrimPrefix(arg, "--")
	if name == arg {
		name = strings.TrimPrefix(arg, "-")
	}
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		return name[:idx], name[idx+1:], true
	}
	return name, "", false
}

func parseFrontendName(value string) (frontendMode, bool) {
	switch value {
	case "canonical":
		return frontendCanonical, true
	case "legacy":
		return frontendLegacy, true
	default:
		return frontendLegacy, false
	}
}

// runCanonicalFile checks and executes canonical NilLang source as written. It
// never appends `main();` and never invokes the legacy Alap VM. With no
// capabilities the run stays fail-closed; only explicitly repeated
// --capability grants reach canonical Options.Capabilities.
func runCanonicalFile(filename string, capabilities []string) error {
	src, err := os.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("alap run: read error: %w", err)
	}

	options := alapcanonical.Options{Filename: filename, SourceDir: filepath.Dir(filename), Capabilities: capabilities}
	result := alapcanonical.Check(string(src), options)
	if !result.OK {
		printCanonicalDiagnostics(os.Stderr, result)
		return fmt.Errorf("alap run: canonical NilLang check failed for %s", filename)
	}
	if err := alapcanonical.Run(string(src), options); err != nil {
		return fmt.Errorf("alap run: canonical runtime error: %w", err)
	}
	return nil
}

// checkCanonicalFiles checks each file with the canonical frontend and
// aggregates failures. A canonical rejection is never retried through the
// legacy checker. With no files it discovers .nil sources the same way the
// default `alap check` does.
func checkCanonicalFiles(files []string, capabilities []string) error {
	if len(files) == 0 {
		files = findNilFiles("src")
		if len(files) == 0 {
			files = findNilFiles(".")
		}
	}

	ok := true
	for _, file := range files {
		result, err := alapcanonical.CheckFile(file, alapcanonical.Options{Capabilities: capabilities})
		if err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %s (read error: %v)\n", file, err)
			ok = false
			continue
		}
		if !result.OK {
			fmt.Printf("  ✗ %s (canonical NilLang errors)\n", file)
			printCanonicalDiagnostics(os.Stderr, result)
			ok = false
			continue
		}
		fmt.Printf("  ✓ %s (canonical NilLang)\n", file)
	}

	if !ok {
		fmt.Println("\n✗ Canonical NilLang type check failed")
		return fmt.Errorf("alap check: canonical NilLang check failed")
	}
	fmt.Println("\n✓ Project type-checks OK with canonical NilLang (0 fatal errors)")
	return nil
}

func printCanonicalDiagnostics(w io.Writer, result alapcanonical.Result) {
	for _, diagnostic := range result.Diagnostics {
		fmt.Fprintln(w, diagnostic)
	}
	for _, parseError := range result.ParseErrors {
		fmt.Fprintln(w, "parse:", parseError)
	}
	if len(result.Diagnostics) == 0 && len(result.ParseErrors) == 0 {
		fmt.Fprintln(w, result.ErrSummary())
	}
}
