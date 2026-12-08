# Soak benchmarks

Reproducible micro-benchmarks and bounded contention tests for the hardened
Alap components. The package has no external services and no real sockets; it
is hermetic and suitable for manual runs and the weekly `Soak Benchmarks`
workflow.

## Run

From the repository root, with the `nilLang` sibling checkout in place:

```sh
GOWORK=off go test ./tests/soak -count=1
GOWORK=off go test -run '^$' -bench . -benchtime=50ms ./tests/soak
GOWORK=off go test -race ./tests/soak -count=1
GOWORK=off go vet ./tests/soak
```

`-short` skips the 10k-goroutine rate-limiter test, the websocket room churn
loop, and other long invariants. Tests use bounded timeouts only; none sleep for
a fixed duration to satisfy an assertion.

## Coverage

| Area | Benchmarks |
| --- | --- |
| Router | `BenchmarkRouterMatchStatic`, `BenchmarkRouterMatchParam`, `BenchmarkRouterMatchWildcard`, `BenchmarkRouterMatch100Routes`, `BenchmarkRouterDispatchWithMiddleware`, `BenchmarkRouterDispatch100Routes` |
| Rate limiter | `BenchmarkRateLimiterAllowAccept`, `BenchmarkRateLimiterAllowParallel`; `TestSoakRateLimiterExactlyNAllowed` asserts exactly N of 10k concurrent attempts |
| WebSocket manager | `BenchmarkManagerBroadcast100Clients`, `BenchmarkManagerBroadcast100ClientsSlow`, `BenchmarkManagerBroadcastBlocking100Clients`, `BenchmarkManagerRoomJoinLeaveChurn` |
| Scheduler | `BenchmarkSchedulerSpawnAwait`, `BenchmarkSchedulerTrySpawnQueueFull`, `BenchmarkSchedulerShutdownWithQueuedTasks` |
| Session store | `BenchmarkSessionLifecycle`, `BenchmarkSessionCreateEviction` |

The queue-full benchmarks fill the scheduler with `TrySpawn` until it reports
`ErrQueueFull` instead of hard-coding the internal queue capacity.

## Limitations

These numbers measure in-process behaviour on one machine:

- No HTTP parsing, TLS, real websocket I/O, disk, or network is involved.
- WebSocket benchmarks measure fan-out/shutdown bookkeeping, not socket or
  kernel write throughput.
- Rate-limiter benchmarks isolate the limiter; they do not model realistic
  per-client key cardinality or cleanup cadence.
- Session benchmarks measure in-memory CRUD and LRU scans; they say nothing
  about a shared/durable backend.
- Absolute values vary with CPU count, Go version, and CI load. Treat them as
  regression comparisons, not as production capacity proof. Run the same
  command on the same machine before and after a change to compare.
