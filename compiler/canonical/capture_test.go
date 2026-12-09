package canonical

import (
	"os"
	"strings"
	"testing"
)

func TestRunCapturingStdoutCapturesAndRestores(t *testing.T) {
	original := os.Stdout

	output, err := RunCapturingStdout(
		`fn main() -> Void { println("CAPTURED_LINE"); } main();`,
		Options{Filename: "capture.nil", Capabilities: []string{"stdout"}},
	)
	if err != nil {
		t.Fatalf("RunCapturingStdout() error = %v", err)
	}
	if os.Stdout != original {
		t.Fatal("RunCapturingStdout did not restore os.Stdout")
	}
	if !strings.Contains(output, "CAPTURED_LINE") {
		t.Fatalf("captured output = %q, want CAPTURED_LINE", output)
	}
}

func TestRunCapturingStdoutRestoresOnError(t *testing.T) {
	original := os.Stdout

	output, err := RunCapturingStdout(
		`fn main() -> Void { println("DENIED_LINE"); } main();`,
		Options{Filename: "capture_denied.nil"},
	)
	if err == nil {
		t.Fatal("expected stdout capability denial")
	}
	if os.Stdout != original {
		t.Fatal("RunCapturingStdout did not restore os.Stdout after an error")
	}
	if strings.Contains(output, "DENIED_LINE") {
		t.Fatalf("denied output was captured: %q", output)
	}
}
