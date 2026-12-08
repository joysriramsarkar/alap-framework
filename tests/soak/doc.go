// Package soak contains reproducible benchmarks and bounded stress tests for
// the hardened Alap web/runtime components.
//
// The benchmarks measure the cost of individual operations (route matching,
// rate-limiter admission, websocket fan-out, scheduler enqueue/await, session
// store CRUD) on the machine running the suite. They are regression and
// comparative tools, not a proof of production capacity: they do not exercise
// real sockets, TLS, HTTP parsing, disk, or a network stack, and absolute
// numbers depend heavily on CPU count, Go version, and background load.
//
// Long-running invariants skip under -short so the package can still be used
// in a quick race-detector pass. Tests use only bounded timeouts; none of the
// assertions rely on sleeping for a fixed duration.
package soak
