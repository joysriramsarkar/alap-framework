package log

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// capture runs fn with os.Stdout redirected to a temporary file and returns
// everything written. The package writes through fmt.Printf, which resolves
// os.Stdout at call time, so swapping the variable is sufficient. Tests in
// this package must not run in parallel because both os.Stdout and
// CurrentLevel are process-wide.
func capture(t *testing.T, level Level, fn func()) string {
	t.Helper()

	oldLevel := CurrentLevel
	oldStdout := os.Stdout
	CurrentLevel = level
	t.Cleanup(func() {
		CurrentLevel = oldLevel
		os.Stdout = oldStdout
	})

	f, err := os.CreateTemp(t.TempDir(), "log-stdout-*")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	os.Stdout = f
	fn()
	os.Stdout = oldStdout
	if err := f.Close(); err != nil {
		t.Fatalf("close captured stdout: %v", err)
	}

	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return string(data)
}

func TestLevelOrdering(t *testing.T) {
	if !(LevelDebug < LevelInfo && LevelInfo < LevelWarn && LevelWarn < LevelError) {
		t.Fatalf("levels are not ordered Debug < Info < Warn < Error: %v %v %v %v",
			LevelDebug, LevelInfo, LevelWarn, LevelError)
	}
}

func TestFormatting(t *testing.T) {
	out := capture(t, LevelInfo, func() { Info("hello world") })

	re := regexp.MustCompile(`^\[\d{2}:\d{2}:\d{2}\.\d{3}\] \[INFO\] hello world\n$`)
	if !re.MatchString(out) {
		t.Errorf("log output = %q, want [HH:MM:SS.mmm] [INFO] message", out)
	}
}

func TestAllLevelsEmittedAtDebug(t *testing.T) {
	out := capture(t, LevelDebug, func() {
		Debug("d")
		Info("i")
		Warn("w")
		Error("e")
	})

	for _, want := range []string{"[DEBUG] d", "[INFO] i", "[WARN] w", "[ERROR] e"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "\n") != 4 {
		t.Errorf("expected 4 log lines, got %d:\n%s", strings.Count(out, "\n"), out)
	}
}

func TestLevelFiltering(t *testing.T) {
	tests := []struct {
		level   Level
		present []string
		absent  []string
	}{
		{LevelInfo, []string{"[INFO] i", "[WARN] w", "[ERROR] e"}, []string{"[DEBUG] d"}},
		{LevelWarn, []string{"[WARN] w", "[ERROR] e"}, []string{"[DEBUG] d", "[INFO] i"}},
		{LevelError, []string{"[ERROR] e"}, []string{"[DEBUG] d", "[INFO] i", "[WARN] w"}},
	}
	for _, tc := range tests {
		out := capture(t, tc.level, func() {
			Debug("d")
			Info("i")
			Warn("w")
			Error("e")
		})
		for _, want := range tc.present {
			if !strings.Contains(out, want) {
				t.Errorf("level %v output missing %q:\n%s", tc.level, want, out)
			}
		}
		for _, absent := range tc.absent {
			if strings.Contains(out, absent) {
				t.Errorf("level %v output unexpectedly contains %q:\n%s", tc.level, absent, out)
			}
		}
	}
}

func TestOutOfRangeLevels(t *testing.T) {
	// Above the highest named level: nothing is emitted.
	out := capture(t, Level(99), func() {
		Debug("d")
		Info("i")
		Warn("w")
		Error("e")
	})
	if out != "" {
		t.Errorf("Level(99) emitted output: %q", out)
	}

	// Below the lowest named level: everything is emitted.
	out = capture(t, Level(-1), func() {
		Debug("d")
		Info("i")
		Warn("w")
		Error("e")
	})
	if strings.Count(out, "\n") != 4 {
		t.Errorf("Level(-1) emitted %d lines, want 4:\n%s", strings.Count(out, "\n"), out)
	}
}

func TestMessageContentPreserved(t *testing.T) {
	msg := "héllo 世界\nsecond line"
	out := capture(t, LevelInfo, func() { Info(msg) })
	if !strings.Contains(out, msg) {
		t.Errorf("message content not preserved:\n%q", out)
	}
}
