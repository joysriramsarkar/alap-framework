package repl

import (
	"os"
	"strings"
	"testing"
)

// run feeds stdin to the REPL and returns everything written to the REPL's
// own output writer as well as anything the VM printed to os.Stdout.
//
// The VM's print opcode currently writes to the process stdout, so tests that
// execute code capture os.Stdout through a temporary file. Tests in this file
// must not run in parallel.
func run(t *testing.T, stdin string) (sessionOut, programOut string) {
	t.Helper()

	old := os.Stdout
	f, err := os.CreateTemp(t.TempDir(), "repl-stdout-*")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	os.Stdout = f
	t.Cleanup(func() { os.Stdout = old })

	var out strings.Builder
	Start(strings.NewReader(stdin), &out)

	if err := f.Close(); err != nil {
		t.Fatalf("close captured stdout: %v", err)
	}
	os.Stdout = old

	captured, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return out.String(), string(captured)
}

func TestStartPrintsBannerAndPromptThenEOF(t *testing.T) {
	out, prog := run(t, "")

	if !strings.Contains(out, "NilLang Interactive REPL") {
		t.Errorf("banner missing from output:\n%s", out)
	}
	if !strings.Contains(out, "nil[1]> ") {
		t.Errorf("initial prompt missing from output:\n%s", out)
	}
	if strings.Count(out, "nil[1]> ") != 1 {
		t.Errorf("expected exactly one prompt at EOF, got:\n%s", out)
	}
	if prog != "" {
		t.Errorf("program output = %q, want empty at EOF", prog)
	}
}

func TestExpressionIsEvaluatedAndPrinted(t *testing.T) {
	out, prog := run(t, "2 + 3\n")

	if got, want := strings.TrimSpace(prog), "5"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if !strings.Contains(out, "nil[2]> ") {
		t.Errorf("second prompt missing after evaluated line:\n%s", out)
	}
	if strings.Contains(out, "error") {
		t.Errorf("unexpected error in output:\n%s", out)
	}
}

func TestStringExpressionEcho(t *testing.T) {
	_, prog := run(t, "\"hello\"\n")

	if got, want := strings.TrimSpace(prog), "hello"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestStatementExecutesWithoutError(t *testing.T) {
	out, _ := run(t, "let x: Int = 7\n")

	if strings.Contains(out, "error") {
		t.Errorf("unexpected error for valid statement:\n%s", out)
	}
	if !strings.Contains(out, "nil[2]> ") {
		t.Errorf("line counter did not advance:\n%s", out)
	}
}

func TestQuitCommands(t *testing.T) {
	for _, cmd := range []string{":quit", ":exit", ":q"} {
		t.Run(cmd, func(t *testing.T) {
			out, _ := run(t, cmd+"\n")
			if !strings.Contains(out, "Goodbye!") {
				t.Errorf("missing goodbye message for %q:\n%s", cmd, out)
			}
			if !strings.HasSuffix(out, "Goodbye! 👋\n") {
				t.Errorf("session did not end immediately after %q:\n%q", cmd, out)
			}
		})
	}
}

func TestHelpCommand(t *testing.T) {
	out, _ := run(t, ":help\n")

	for _, want := range []string{"REPL Commands:", ":help, :h", ":clear, :c", ":exit, :q"} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %q:\n%s", want, out)
		}
	}
}

func TestCommandAliases(t *testing.T) {
	helpOut, _ := run(t, ":h\n")
	if !strings.Contains(helpOut, "REPL Commands:") {
		t.Errorf(":h alias did not show help:\n%s", helpOut)
	}

	clearOut, _ := run(t, ":c\n")
	if !strings.Contains(clearOut, "\033[H\033[2J") {
		t.Errorf(":c alias did not clear the screen:\n%q", clearOut)
	}
}

func TestClearCommand(t *testing.T) {
	out, _ := run(t, ":clear\n")

	if !strings.Contains(out, "\033[H\033[2J") {
		t.Errorf("clear command did not emit ANSI clear sequence:\n%q", out)
	}
}

func TestUnknownCommand(t *testing.T) {
	out, _ := run(t, ":bogus\n")

	if !strings.Contains(out, "unknown command: :bogus") {
		t.Errorf("unknown command not reported:\n%s", out)
	}
	if !strings.Contains(out, "type :help") {
		t.Errorf("unknown command hint missing:\n%s", out)
	}
}

func TestParseErrorReported(t *testing.T) {
	out, _ := run(t, "let = \n")

	if !strings.Contains(out, "error:") {
		t.Errorf("parse error not reported:\n%s", out)
	}
	if !strings.Contains(out, "nil[2]> ") {
		t.Errorf("prompt did not advance after parse error:\n%s", out)
	}
}

func TestTypeErrorReported(t *testing.T) {
	out, _ := run(t, "let x: Int = \"not an int\"\n")

	if !strings.Contains(out, "type error:") {
		t.Errorf("type error not reported:\n%s", out)
	}
}

func TestRuntimeErrorReported(t *testing.T) {
	out, _ := run(t, "1 / 0\n")

	if !strings.Contains(out, "runtime error:") {
		t.Errorf("runtime error not reported:\n%s", out)
	}
	if !strings.Contains(out, "division by zero") {
		t.Errorf("runtime error message missing detail:\n%s", out)
	}
}

func TestMultilineBlockUsesContinuationPrompt(t *testing.T) {
	out, prog := run(t, "if true {\nprint(\"inside\")\n}\n")

	if !strings.Contains(out, "...   > ") {
		t.Errorf("continuation prompt missing:\n%s", out)
	}
	if !strings.Contains(prog, "inside") {
		t.Errorf("multiline block was not executed, stdout = %q", prog)
	}
	if strings.Contains(out, "error:") {
		t.Errorf("multiline block reported an error:\n%s", out)
	}
}

func TestMultilineBlockAtEOFIsNotExecuted(t *testing.T) {
	out, prog := run(t, "if true {\nprint(\"never\")\n")

	if strings.Contains(prog, "never") {
		t.Errorf("unterminated block executed, stdout = %q", prog)
	}
	if !strings.Contains(out, "...   > ") {
		t.Errorf("continuation prompt missing before EOF:\n%s", out)
	}
}

func TestEmptyLinesDoNotAdvanceLineNumber(t *testing.T) {
	out, prog := run(t, "\n\n")

	if prog != "" {
		t.Errorf("blank input produced program output %q", prog)
	}
	// Blank lines are skipped without advancing the line counter: one prompt
	// before each of the two blank lines plus the final EOF prompt.
	if strings.Count(out, "nil[1]> ") != 3 {
		t.Errorf("expected three nil[1] prompts for two blank lines, got:\n%q", out)
	}
	if strings.Contains(out, "nil[2]> ") {
		t.Errorf("blank lines advanced the line counter:\n%q", out)
	}
}
