package canonical

import (
	"io"
	"os"
)

// RunCapturingStdout runs source on canonical NilLang's VM exactly like Run,
// but temporarily redirects os.Stdout through a pipe and returns everything
// written to it.
//
// This is a process-global operation: it swaps os.Stdout and therefore must not
// be called concurrently with any other code that writes to standard output or
// with another RunCapturingStdout call. Callers should use it for deterministic
// single-threaded conformance/evidence runs only. os.Stdout is restored on all
// return paths, including when Run fails.
func RunCapturingStdout(source string, options Options) (string, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return "", err
	}

	original := os.Stdout
	writerClosed := false
	defer func() {
		os.Stdout = original
		if !writerClosed {
			_ = writer.Close()
		}
		_ = reader.Close()
	}()

	captured := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		captured <- data
	}()

	os.Stdout = writer
	runErr := Run(source, options)
	os.Stdout = original

	closeErr := writer.Close()
	writerClosed = true
	output := <-captured

	if runErr != nil {
		return string(output), runErr
	}
	if closeErr != nil {
		return string(output), closeErr
	}
	return string(output), nil
}
