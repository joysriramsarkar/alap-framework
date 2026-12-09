package main

import (
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestSelectFrontendPrecedence(t *testing.T) {
	tests := []struct {
		name          string
		canonicalFlag bool
		legacyFlag    bool
		environment   map[string]string
		wantMode      frontendMode
		wantWarning   bool
	}{
		{
			name:          "canonical flag beats legacy environment",
			canonicalFlag: true,
			environment:   map[string]string{"ALAP_LEGACY_FRONTEND": "1"},
			wantMode:      frontendCanonical,
		},
		{
			name:        "legacy flag beats canonical environment",
			legacyFlag:  true,
			environment: map[string]string{"ALAP_CANONICAL_FRONTEND": "1"},
			wantMode:    frontendLegacy,
			wantWarning: true,
		},
		{
			name:        "canonical environment applies when flags are unset",
			environment: map[string]string{"ALAP_CANONICAL_FRONTEND": "1"},
			wantMode:    frontendCanonical,
		},
		{
			name:        "legacy environment is explicit and warns",
			environment: map[string]string{"ALAP_LEGACY_FRONTEND": "1"},
			wantMode:    frontendLegacy,
			wantWarning: true,
		},
		{
			name:        "neither flag nor environment stays on silent legacy default",
			environment: nil,
			wantMode:    frontendLegacy,
			wantWarning: false,
		},
		{
			name:        "canonical environment wins if both environments are set",
			environment: map[string]string{"ALAP_CANONICAL_FRONTEND": "1", "ALAP_LEGACY_FRONTEND": "1"},
			wantMode:    frontendCanonical,
			wantWarning: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mode, warning, err := selectFrontend(tc.canonicalFlag, tc.legacyFlag, env(tc.environment))
			if err != nil {
				t.Fatalf("selectFrontend() error = %v", err)
			}
			if mode != tc.wantMode {
				t.Fatalf("selectFrontend() mode = %v, want %v", mode, tc.wantMode)
			}
			if gotWarning := warning != ""; gotWarning != tc.wantWarning {
				t.Fatalf("selectFrontend() warning = %q, wantWarning=%v", warning, tc.wantWarning)
			}
			if tc.wantWarning {
				if !strings.Contains(warning, "deprecated") || !strings.Contains(warning, "legacy") {
					t.Fatalf("legacy warning must name the deprecated legacy pipeline, got %q", warning)
				}
			}
			if !tc.wantWarning && warning != "" {
				t.Fatalf("unexpected warning for %s: %q", tc.name, warning)
			}
		})
	}
}

func TestSelectFrontendRejectsConflictingFlags(t *testing.T) {
	mode, warning, err := selectFrontend(true, true, env(map[string]string{"ALAP_CANONICAL_FRONTEND": "1"}))
	if err == nil {
		t.Fatal("expected -canonical with -legacy to be a usage error")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("conflict error = %q, want it to explain mutual exclusion", err)
	}
	if mode != frontendLegacy {
		t.Fatalf("conflict mode = %v, want zero-value legacy (error is authoritative)", mode)
	}
	if warning != "" {
		t.Fatalf("conflict should not also warn, got %q", warning)
	}
}

func TestSelectFrontendDefaultDoesNotWarn(t *testing.T) {
	mode, warning, err := selectFrontend(false, false, nil)
	if err != nil {
		t.Fatalf("selectFrontend() error = %v", err)
	}
	if mode != frontendLegacy {
		t.Fatalf("default mode = %v, want legacy", mode)
	}
	if warning != "" {
		t.Fatalf("the silent default must not warn, got %q", warning)
	}
}

func TestSelectCanonicalActionRefusesLegacyOnlyOutputs(t *testing.T) {
	tests := []struct {
		name    string
		check   bool
		dump    bool
		run     bool
		outFile string
		want    canonicalAction
		wantErr string
	}{
		{
			name:    "dump is refused instead of falling back to legacy disassembly",
			dump:    true,
			want:    canonicalCheck,
			wantErr: "does not expose legacy NABC disassembly",
		},
		{
			name:    "explicit out is refused instead of silently writing NABC",
			outFile: "program.nabc",
			want:    canonicalCheck,
			wantErr: "not silently emitted in NABC format",
		},
		{
			name:  "check is honored",
			check: true,
			want:  canonicalCheck,
		},
		{
			name: "run is honored",
			run:  true,
			want: canonicalRun,
		},
		{
			name: "no output mode defaults to running",
			want: canonicalRun,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			action, err := selectCanonicalAction(tc.check, tc.dump, tc.run, tc.outFile)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("selectCanonicalAction() error = %v", err)
				}
			} else {
				if err == nil {
					t.Fatal("expected canonical to refuse the flag rather than fall back")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %q, want substring %q", err, tc.wantErr)
				}
			}
			if action != tc.want {
				t.Fatalf("action = %v, want %v", action, tc.want)
			}
		})
	}
}
