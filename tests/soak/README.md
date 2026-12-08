# Soak benchmarks

Reproducible micro-benchmarks, loopback end-to-end benchmarks and bounded
contention tests for the hardened Alap components. The package is hermetic:
`httptest` picks ephemeral loopback ports, no external service or load
generator is used, and nothing contacts the machine's external network.
It is suitable for manual runs and the weekly `Soak Benchmarks` workflow.

## Run

From the repository root, with the `nilLang` sibling checkout in place:

```sh
GOWORK=off go test ./tests/soak -count=1
GOWORK=off go test -run '^$' -bench . -benchtime=50ms ./tests/soak
GOWORK=off go test -race ./tests/soak -count=1
GOWORK=off go test -race -short ./tests/soak -count=1
GOWORK=off go vet ./tests/soak
```

`-short` skips the 10k-request HTTP middleware soak, the 100-client WebSocket
echo soak, the 10k-goroutine rate-limiter admission test, the websocket room
churn loop and other long invariants. Network tests use bounded deadlines and
`httptest` bodies are always drained and closed; none sleep for a fixed
duration to satisfy an assertion. `-benchtime=50ms` keeps the full benchmark
list under a minute on a typical CI runner.

## Coverage

| Area | Benchmarks / tests |
| --- | --- |
| Router (in-process) | `BenchmarkRouterMatchStatic`, `BenchmarkRouterMatchParam`, `BenchmarkRouterMatchWildcard`, `BenchmarkRouterMatch100Routes`, `BenchmarkRouterDispatchWithMiddleware`, `BenchmarkRouterDispatch100Routes` |
| Rate limiter (in-process) | `BenchmarkRateLimiterAllowAccept`, `BenchmarkRateLimiterAllowParallel`; `TestSoakRateLimiterExactlyNAllowed` asserts exactly N of 10k concurrent attempts |
| HTTP end-to-end | `BenchmarkHTTPJSONSmall`, `BenchmarkHTTPJSONLarge`, `BenchmarkHTTPHTML`, `BenchmarkHTTPStaticFile`, `BenchmarkHTTPGzipLargeJSON`, `BenchmarkHTTPMiddlewareChain`, `BenchmarkHTTPParallelSmallJSON` |
| TLS end-to-end | `BenchmarkTLSKeepAliveGET`, `BenchmarkTLSNewConnectionGET` |
| SSE end-to-end | `BenchmarkSSEStream64Events` |
| WebSocket over TCP | `BenchmarkWebSocketEcho1Client`, `BenchmarkWebSocketEcho8Clients`, `BenchmarkWebSocketHandshake`, `BenchmarkWebSocketPingPong`; `TestSoakWebSocket100ConcurrentEchoClients` |
| WebSocket manager (in-process) | `BenchmarkManagerBroadcast100Clients`, `BenchmarkManagerBroadcast100ClientsSlow`, `BenchmarkManagerBroadcastBlocking100Clients`, `BenchmarkManagerRoomJoinLeaveChurn` |
| Scheduler | `BenchmarkSchedulerSpawnAwait`, `BenchmarkSchedulerTrySpawnQueueFull`, `BenchmarkSchedulerShutdownWithQueuedTasks` |
| Session store | `BenchmarkSessionLifecycle`, `BenchmarkSessionCreateEviction` |
| HTTP soak invariants | `TestSoakHTTP10kMiddlewareRequests` with the rate limiter disabled and enabled |

The queue-full benchmarks fill the scheduler with `TrySpawn` until it reports
`ErrQueueFull` instead of hard-coding the internal queue capacity.

### What the end-to-end benchmarks include

- **HTTP** — a real `net/http` server on loopback, request parsing, router
  dispatch, the built-in recovery/request-id/security middleware, JSON or HTML
  rendering, static-file serving, optional gzip compression, and a complete
  client request/response cycle with body drain and close.
- **TLS** — `httptest.NewTLSServer` with a throwaway in-memory certificate. The
  keep-alive benchmark reuses the established session; the new-connection
  benchmark disables keep-alive so every iteration pays for TCP connect, TLS
  handshake and one request.
- **SSE** — a real event-stream response with 64 emitted events; the benchmark
  reads and parses every `data:` line and closes the body.
- **WebSocket** — a real TCP connection upgraded by `websocket.Upgrade`, masked
  client frames, an echo read/write loop, and a ping/pong control round trip.
  The handshake benchmark includes TCP connect plus the RFC 6455 upgrade.

### Soak invariants

- `TestSoakHTTP10kMiddlewareRequests` sends 10k requests through a 32-worker
  bounded pool and the real middleware chain. The enabled case rotates 100
  per-client keys through a `RateLimiter`. Both cases require every request to
  reach the handler and return 200, then wait (bounded) for transient server and
  transport goroutines to exit.
- `TestSoakWebSocket100ConcurrentEchoClients` opens 100 concurrent real
  connections and requires every echoed payload to match. Each connection has a
  deadline and is closed; the test is skipped under `-short`.

## Limitations

These numbers measure in-process behaviour on one machine:

- The "network" is the kernel loopback interface inside one process. There is
  no external load generator, separate client host, packet loss, WAN latency,
  connection churn at scale, proxy, or operating-system network stack tuning.
- HTTP sequential latency is sensitive to loopback scheduling and delayed-ACK
  effects; the parallel benchmark is a better throughput signal than the
  sequential ns/op value. Both include client allocation and body-drain cost.
- TLS uses Go's test certificate and loopback; it does not model certificate
  chains, OCSP/CRL, real cipher negotiation, session tickets across hosts,
  handshake floods, or production CPU budgets. Do not read these numbers as
  production TLS capacity.
- WebSocket benchmarks use a minimal in-test client and one server process.
  They measure loopback message round trips, not kernel write throughput, TLS
  WebSockets, proxy hops, or fan-out to thousands of remote clients.
- SSE numbers include the benchmark's scanner allocations as well as server
  flushing, so they are an upper bound on server-side emit cost.
- Rate-limiter and session benchmarks isolate in-memory structures; they do not
  model realistic per-client key cardinality, cleanup cadence, or a durable
  shared backend.
- Absolute values vary with CPU count, Go version, virtualisation (for example
  WSL), and CI load. Treat them as regression comparisons, not as production
  capacity proof. Run the same command on the same machine before and after a
  change to compare.
