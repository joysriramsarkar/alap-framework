package tests

// Dual-run conformance evidence for the canonical convergence path. The legacy
// frontend is the current default; canonical is opt-in. These tests compare the
// two pipelines directly instead of trusting the migration inventory's
// "canonical-accepted" rows, which only run canonical Check (parse + type
// check), not canonical Run.
//
// The harness is deterministic and intentionally non-parallel:
// RunCapturingStdout swaps the process-global os.Stdout.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	alapcanonical "github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

// canonicalEntrypoint appends the explicit top-level main() invocation that
// canonical NilLang requires. The legacy Alap pipeline auto-invokes a defined
// main(); canonical Run executes top-level statements only. This is a harness
// normalization, not a divergence: without it canonical executes no user code.
func canonicalEntrypoint(source string) string {
	return source + "\n\nmain();\n"
}

func TestCoreExamplesDualRunConformance(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		file string
		// knownDivergence is empty when legacy and canonical stdout must match.
		// When set, it names a real observed difference instead of hiding it.
		knownDivergence string
		// canonicalRunFails records whether the known divergence is a canonical
		// Run error rather than a different successful stdout.
		canonicalRunFails bool
		// canonicalCheckFails records a divergence that begins at Check, before
		// Run is reached.
		canonicalCheckFails bool
		// canonicalErrorContains pins the failure reason for failing cases.
		canonicalErrorContains string
	}{
		{
			file: "examples/hello/main.nil",
			knownDivergence: "canonical `print` emits no trailing newline while legacy Alap `print` " +
				"emits one; the concatenated text is identical",
			canonicalRunFails: false,
		},
		{
			file: "examples/calculator/main.nil",
			knownDivergence: "canonical Check accepts the example, but canonical Run fails when the " +
				"program reads `.length` on an array; legacy Alap supports that property",
			canonicalRunFails:      true,
			canonicalErrorContains: "property access .length not supported on type ARRAY",
		},
		{
			file: "examples/counter/main.nil",
			knownDivergence: "canonical Check accepts the example, but canonical Run fails when the " +
				"program calls `.toString()` on an integer; legacy Alap supports that method",
			canonicalRunFails:      true,
			canonicalErrorContains: "property access .toString not supported on type INTEGER",
		},
		{
			file: "examples/todo/main.nil",
			knownDivergence: "canonical Check already rejects `tags: []` as List<Any> for an " +
				"Array<string> field; legacy Alap infers the empty list. The migration " +
				"inventory row is corrected to wantOK=false",
			canonicalRunFails:      true,
			canonicalCheckFails:    true,
			canonicalErrorContains: `field "tags" of Todo expects Array<String>, got List<Any>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join(root, tc.file))
			if err != nil {
				t.Fatal(err)
			}

			// Check is the inventory's acceptance boundary. For the examples
			// it accepts, pin that here; for a known Check-level divergence,
			// pin the exact rejection instead of pretending Run can compare.
			result := alapcanonical.Check(string(source), alapcanonical.Options{Filename: tc.file})
			if tc.canonicalCheckFails {
				if result.OK {
					t.Fatalf("known divergence is stale: canonical Check now accepts %s. "+
						"Remove the knownDivergence entry and compare stdout.", tc.file)
				}
				if !strings.Contains(result.ErrSummary(), tc.canonicalErrorContains) {
					t.Fatalf("canonical Check rejection drifted:\nwant substring: %q\ngot: %s",
						tc.canonicalErrorContains, result.ErrSummary())
				}
			} else if !result.OK {
				t.Fatalf("canonical Check rejected a core example that inventory calls accepted: %s", result.ErrSummary())
			}

			legacyOutput := strings.TrimRight(compile(t, string(source)), " \t\r\n")

			canonicalRaw, runErr := alapcanonical.RunCapturingStdout(
				canonicalEntrypoint(string(source)),
				alapcanonical.Options{Filename: tc.file, Capabilities: []string{"stdout"}},
			)
			canonicalOutput := strings.TrimRight(canonicalRaw, " \t\r\n")

			if tc.knownDivergence == "" {
				if runErr != nil {
					t.Fatalf("canonical Run failed:\nlegacy output: %q\ncanonical output: %q\nerror: %v",
						legacyOutput, canonicalOutput, runErr)
				}
				if canonicalOutput != legacyOutput {
					t.Fatalf("legacy and canonical stdout diverged:\nlegacy:    %q\ncanonical: %q",
						legacyOutput, canonicalOutput)
				}
				return
			}

			t.Logf("known divergence: %s", tc.knownDivergence)
			t.Logf("canonical Check OK: %v", result.OK)
			t.Logf("legacy stdout:    %q", legacyOutput)
			t.Logf("canonical stdout: %q", canonicalOutput)
			if runErr != nil {
				t.Logf("canonical error:  %v", runErr)
			}

			if tc.canonicalRunFails || tc.canonicalCheckFails {
				if runErr == nil {
					t.Fatalf("known divergence is stale: canonical Run now succeeds. "+
						"Remove the knownDivergence entry or compare stdout.\nlegacy: %q\ncanonical: %q",
						legacyOutput, canonicalOutput)
				}
				if !strings.Contains(runErr.Error(), tc.canonicalErrorContains) {
					t.Fatalf("canonical failure reason drifted:\nwant substring: %q\ngot error: %v\n"+
						"legacy: %q\ncanonical output: %q",
						tc.canonicalErrorContains, runErr, legacyOutput, canonicalOutput)
				}
				return
			}

			if runErr != nil {
				t.Fatalf("unexpected canonical Run error for a known stdout-only divergence: %v", runErr)
			}
			if canonicalOutput == legacyOutput {
				t.Fatalf("known divergence is stale: stdout now matches. Remove the knownDivergence entry.\noutput: %q",
					legacyOutput)
			}
			// Pin the observed newline-only shape so a different divergence
			// fails loudly instead of being absorbed by the entry.
			if canonicalOutput != strings.ReplaceAll(legacyOutput, "\n", "") {
				t.Fatalf("known divergence shape changed:\nlegacy:    %q\ncanonical: %q",
					legacyOutput, canonicalOutput)
			}
		})
	}
}

// TestUIExamplesRemainLegacyOnly is the negative half of the evidence: the UI
// examples are intentionally Alap-only. Canonical Check must reject them and
// the legacy helper must still run (or compile, for the entrypoint-free ArkUI
// file) them. The migration inventory owns the detailed diagnostic codes.
func TestUIExamplesRemainLegacyOnly(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		file   string
		marker string
	}{
		{"examples/social/main.nil", "=== Alap Social Feed ==="},
		{"examples/web-app/main.nil", "Alap Web Client App Booted"},
		{"examples/pos/src/pos_app.nil", ""},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join(root, tc.file))
			if err != nil {
				t.Fatal(err)
			}

			if result := alapcanonical.Check(string(source), alapcanonical.Options{Filename: tc.file}); result.OK {
				t.Fatal("canonical Check accepted a UI example that must stay on the legacy pipeline")
			}

			legacyOutput := compile(t, string(source))
			if tc.marker != "" && !strings.Contains(legacyOutput, tc.marker) {
				t.Fatalf("legacy pipeline no longer runs %s: missing %q in output:\n%s",
					tc.file, tc.marker, legacyOutput)
			}
		})
	}
}
