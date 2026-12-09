package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempNil(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.nil")
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatalf("write temp .nil: %v", err)
	}
	return path
}

func TestParseFrontendArgsDefaultsToLegacy(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "no arguments"},
		{name: "positional file only", args: []string{"src/main.nil"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFrontendArgs("alap run", tc.args, 1)
			if err != nil {
				t.Fatalf("parseFrontendArgs() error = %v", err)
			}
			if got.mode != frontendLegacy {
				t.Fatalf("mode = %v, want legacy", got.mode)
			}
			if got.warning != "" {
				t.Fatalf("the silent legacy default must not warn, got %q", got.warning)
			}
		})
	}
}

func TestParseFrontendArgsCanonicalVariants(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "double dash", args: []string{"--canonical", "app.nil"}, want: []string{"app.nil"}},
		{name: "single dash", args: []string{"-canonical", "app.nil"}, want: []string{"app.nil"}},
		{name: "flag after positional", args: []string{"app.nil", "--canonical"}, want: []string{"app.nil"}},
		{name: "no positional", args: []string{"--canonical"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFrontendArgs("alap run", tc.args, 1)
			if err != nil {
				t.Fatalf("parseFrontendArgs() error = %v", err)
			}
			if got.mode != frontendCanonical {
				t.Fatalf("mode = %v, want canonical", got.mode)
			}
			if got.warning != "" {
				t.Fatalf("canonical selection must not warn, got %q", got.warning)
			}
			if strings.Join(got.files, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("files = %v, want %v", got.files, tc.want)
			}
		})
	}
}

func TestParseFrontendArgsLegacyWarns(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "double dash", args: []string{"--legacy"}},
		{name: "single dash", args: []string{"-legacy"}},
		{name: "frontend equals", args: []string{"--frontend=legacy"}},
		{name: "frontend separate", args: []string{"--frontend", "legacy"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFrontendArgs("alap run", tc.args, 1)
			if err != nil {
				t.Fatalf("parseFrontendArgs() error = %v", err)
			}
			if got.mode != frontendLegacy {
				t.Fatalf("mode = %v, want legacy", got.mode)
			}
			if !strings.Contains(got.warning, "deprecated") || !strings.Contains(got.warning, "legacy") {
				t.Fatalf("warning must name the deprecated legacy pipeline, got %q", got.warning)
			}
		})
	}
}

func TestParseFrontendArgsFrontendSelector(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantMode frontendMode
	}{
		{name: "canonical equals double dash", args: []string{"--frontend=canonical"}, wantMode: frontendCanonical},
		{name: "canonical equals single dash", args: []string{"-frontend=canonical"}, wantMode: frontendCanonical},
		{name: "canonical separate", args: []string{"--frontend", "canonical", "app.nil"}, wantMode: frontendCanonical},
		{name: "legacy equals", args: []string{"--frontend=legacy"}, wantMode: frontendLegacy},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFrontendArgs("alap run", tc.args, 1)
			if err != nil {
				t.Fatalf("parseFrontendArgs() error = %v", err)
			}
			if got.mode != tc.wantMode {
				t.Fatalf("mode = %v, want %v", got.mode, tc.wantMode)
			}
			if tc.wantMode == frontendLegacy && got.warning == "" {
				t.Fatal("explicit --frontend=legacy must warn")
			}
			if tc.wantMode == frontendCanonical && got.warning != "" {
				t.Fatalf("--frontend=canonical must not warn, got %q", got.warning)
			}
		})
	}
}

func TestParseFrontendArgsRejectsConflicts(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "canonical and legacy", args: []string{"--canonical", "--legacy"}},
		{name: "canonical with frontend", args: []string{"--canonical", "--frontend=legacy"}},
		{name: "legacy with frontend", args: []string{"--legacy", "--frontend=canonical"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFrontendArgs("alap run", tc.args, 1)
			if err == nil {
				t.Fatal("expected a usage error, got nil")
			}
			if !strings.Contains(err.Error(), "mutually exclusive") && !strings.Contains(err.Error(), "cannot be combined") {
				t.Fatalf("error = %q, want it to explain the conflict", err)
			}
		})
	}
}

func TestParseFrontendArgsRejectsUnknownFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "unknown long flag", args: []string{"--bogus"}},
		{name: "unknown short flag", args: []string{"-x"}},
		{name: "triple dash", args: []string{"---canonical"}},
		{name: "canonical with value", args: []string{"--canonical=true"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFrontendArgs("alap run", tc.args, 1)
			if err == nil {
				t.Fatal("expected unknown flag error, got nil")
			}
			if !strings.Contains(err.Error(), "unknown flag") && !strings.Contains(err.Error(), "does not take a value") {
				t.Fatalf("error = %q, want a clear flag error", err)
			}
		})
	}
}

func TestParseFrontendArgsRejectsBadFrontendValue(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing value", args: []string{"--frontend"}},
		{name: "invalid value", args: []string{"--frontend=nil"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFrontendArgs("alap run", tc.args, 1)
			if err == nil {
				t.Fatal("expected a --frontend usage error, got nil")
			}
			if !strings.Contains(err.Error(), "--frontend") {
				t.Fatalf("error = %q, want it to mention --frontend", err)
			}
		})
	}
}

func TestParseFrontendArgsRejectsExtraPositionals(t *testing.T) {
	if _, err := parseFrontendArgs("alap run", []string{"a.nil", "b.nil"}, 1); err == nil {
		t.Fatal("expected extra positional arguments to be rejected for run")
	} else if !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("error = %q, want an unexpected-argument usage error", err)
	}

	got, err := parseFrontendArgs("alap check", []string{"a.nil", "b.nil"}, -1)
	if err != nil {
		t.Fatalf("check should accept multiple files: %v", err)
	}
	if len(got.files) != 2 {
		t.Fatalf("files = %v, want both positional files", got.files)
	}
}

func TestParseFrontendArgsDoubleDashStopsFlagParsing(t *testing.T) {
	got, err := parseFrontendArgs("alap run", []string{"--canonical", "--", "--not-a-flag.nil"}, 1)
	if err != nil {
		t.Fatalf("parseFrontendArgs() error = %v", err)
	}
	if got.mode != frontendCanonical {
		t.Fatalf("mode = %v, want canonical", got.mode)
	}
	if len(got.files) != 1 || got.files[0] != "--not-a-flag.nil" {
		t.Fatalf("files = %v, want the file after --", got.files)
	}
}

func TestCanonicalRunSuccessWithTempFile(t *testing.T) {
	path := writeTempNil(t, "fn main() -> Void { let answer: i32 = 42; }\nmain();\n")
	if err := runCanonicalFile(path, nil); err != nil {
		t.Fatalf("canonical run failed: %v", err)
	}
}

// TestCanonicalRunFailureDoesNotFallBack proves a canonical-only rejection is
// terminal: the legacy Alap VM is never invoked as a fallback. The marker would
// be printed if the source were retried through the legacy pipeline.
func TestCanonicalRunFailureDoesNotFallBack(t *testing.T) {
	path := writeTempNil(t, `@Component
component Counter {
    @State count: i32 = 0
    build() {
        Column {
            Text("Legacy UI")
        }
    }
}

fn main() -> Void {
    print("LEGACY_FALLBACK_EXECUTED")
}

main();
`)

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := runCanonicalFile(path, nil)
	_ = writer.Close()
	os.Stdout = original
	output, _ := io.ReadAll(reader)
	_ = reader.Close()

	if runErr == nil {
		t.Fatal("canonical run accepted legacy UI source")
	}
	if !strings.Contains(runErr.Error(), "canonical") {
		t.Fatalf("error = %q, want a canonical diagnostic/error", runErr)
	}
	if strings.Contains(string(output), "LEGACY_FALLBACK_EXECUTED") {
		t.Fatalf("legacy Alap VM ran after canonical rejection: %q", output)
	}
}

func TestParseFrontendArgsCapabilities(t *testing.T) {
	got, err := parseFrontendArgs("alap run", []string{
		"--canonical",
		"--capability", "stdout",
		"-capability=filesystem",
		"app.nil",
	}, 1)
	if err != nil {
		t.Fatalf("parseFrontendArgs() error = %v", err)
	}
	if got.mode != frontendCanonical {
		t.Fatalf("mode = %v, want canonical", got.mode)
	}
	if strings.Join(got.capabilities, ",") != "stdout,filesystem" {
		t.Fatalf("capabilities = %v, want [stdout filesystem] in order", got.capabilities)
	}
	if len(got.files) != 1 || got.files[0] != "app.nil" {
		t.Fatalf("files = %v, want [app.nil]", got.files)
	}

	// Flags may precede the selector: parsing collects capabilities, then
	// resolves the mode.
	got, err = parseFrontendArgs("alap run", []string{"--capability", "stdout", "--canonical"}, 1)
	if err != nil {
		t.Fatalf("capability before selector: %v", err)
	}
	if got.mode != frontendCanonical || strings.Join(got.capabilities, ",") != "stdout" {
		t.Fatalf("got mode=%v capabilities=%v, want canonical [stdout]", got.mode, got.capabilities)
	}
}

func TestParseFrontendArgsRejectsEmptyCapability(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "empty equals value", args: []string{"--canonical", "--capability="}},
		{name: "explicit empty argument", args: []string{"--canonical", "--capability", ""}},
		{name: "missing value", args: []string{"--canonical", "--capability"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFrontendArgs("alap run", tc.args, 1)
			if err == nil {
				t.Fatal("expected an empty/missing capability usage error, got nil")
			}
			if !strings.Contains(err.Error(), "--capability") {
				t.Fatalf("error = %q, want it to mention --capability", err)
			}
		})
	}
}

func TestParseFrontendArgsRejectsCapabilityOnLegacy(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "implicit legacy default", args: []string{"--capability", "stdout", "app.nil"}},
		{name: "explicit legacy flag", args: []string{"--legacy", "--capability", "stdout"}},
		{name: "frontend legacy", args: []string{"--frontend=legacy", "--capability=stdout"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFrontendArgs("alap run", tc.args, 1)
			if err == nil {
				t.Fatal("expected --capability with legacy to be rejected")
			}
			if !strings.Contains(err.Error(), "requires --canonical") {
				t.Fatalf("error = %q, want it to require --canonical", err)
			}
		})
	}
}

func TestCanonicalRunWithStdoutCapability(t *testing.T) {
	path := writeTempNil(t, `fn main() -> Void {
    print("CANONICAL_CAPABILITY_OK");
}
main();
`)

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := runCanonicalFile(path, []string{"stdout"})
	_ = writer.Close()
	os.Stdout = original
	output, _ := io.ReadAll(reader)
	_ = reader.Close()

	if runErr != nil {
		t.Fatalf("canonical run with stdout capability failed: %v", runErr)
	}
	if !strings.Contains(string(output), "CANONICAL_CAPABILITY_OK") {
		t.Fatalf("output = %q, want the capability-gated print", output)
	}
}

func TestCanonicalRunWithoutCapabilityStaysFailClosed(t *testing.T) {
	path := writeTempNil(t, `fn main() -> Void {
    print("MUST_NOT_PRINT");
}
main();
`)

	err := runCanonicalFile(path, nil)
	if err == nil {
		t.Fatal("canonical print ran without the stdout capability")
	}
	if !strings.Contains(err.Error(), "capability denied") {
		t.Fatalf("error = %v, want the canonical capability denial", err)
	}
}

func TestCanonicalCheckAggregatesAndDoesNotFallBack(t *testing.T) {
	good := writeTempNil(t, "fn main() -> Void { let answer: i32 = 42; }\nmain();\n")
	bad := writeTempNil(t, `component Widget {
    build() {
        Text("canonical cannot check this")
    }
}
`)

	if err := checkCanonicalFiles([]string{good}, nil); err != nil {
		t.Fatalf("canonical check of a valid file failed: %v", err)
	}
	if err := checkCanonicalFiles([]string{good, bad}, nil); err == nil {
		t.Fatal("expected aggregation to fail when one canonical check fails")
	}
}
