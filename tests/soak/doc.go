// Package soak contains reproducible benchmarks and bounded stress tests for
// the hardened Alap web/runtime components.
//
// The suite has two layers. Micro-benchmarks measure the cost of individual
// operations (route matching, rate-limiter admission, websocket fan-out,
// scheduler enqueue/await, session store CRUD). End-to-end benchmarks drive
// real loopback HTTP, TLS, Server-Sent Events and RFC 6455 WebSocket traffic
// through httptest servers backed by web/server, so they include HTTP parsing,
// response rendering, TLS handshakes, socket reads/writes and client overhead.
//
// Everything runs in-process: httptest selects ephemeral ports on the loopback
// interface and no external service, external load generator or off-host
// network path is contacted. Traffic still crosses the kernel loopback stack,
// so the numbers are regression and comparative tools, not a proof of
// production capacity. Absolute values depend heavily on CPU count, Go version,
// WSL/virtualisation, loopback scheduling and background load.
//
// Long-running invariants skip under -short so the package can still be used
// in a quick race-detector pass. Tests use only bounded timeouts; none of the
// assertions rely on sleeping for a fixed duration, and network tests always
// set deadlines and close bodies/connections.
package soak
