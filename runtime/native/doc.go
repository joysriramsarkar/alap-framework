// Package native contains a host-side native NABC v1 runner experiment.
//
// The runner is deliberately a documented subset (integers, strings, locals,
// arithmetic, comparisons, jumps, PRINT/HALT). It does not implement function
// calls, arrays, maps, objects, floats, channels, UI opcodes, or the Alap
// stdlib, and it is not the canonical NilLang VM. It exists to prove a real
// native decoder/executor slice against the Go VM via `go test`.
//
// The C source lives in testdata/ so the package does not require cgo; the test
// compiles it with the host C compiler when one is available.
package native
