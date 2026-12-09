# Alap Framework — Testing

## Commands

```bash
go build ./...          # compile every package
go vet ./...            # static analysis (must be clean)
go test ./...           # unit + integration tests
go test -race ./...     # race detector (needs a C toolchain)
go test -cover ./...    # coverage summary
go test -fuzz=FuzzMatchNeverPanics ./web/router   # run one fuzz target
```

CI is hermetic; live services are separate workflows:

- `.github/workflows/postgres.yml` runs the PostgreSQL ORM integration test
  against a real PostgreSQL 16 service (`TEST_POSTGRES_DSN`).
- `.github/workflows/mysql.yml` runs the build-tagged MySQL/MariaDB integration
  test against MySQL 8 (`-tags mysql_integration`, `TEST_MYSQL_DSN`).
- `.github/workflows/platform-linux.yml` runs generated-project, shell-syntax
  and NABC-runner checks; `appimagetool` packaging is environment-gated.
- `.github/workflows/android.yml` generates the scaffold, builds APKs, and runs
  an API 35 emulator instrumentation smoke test for the explicit fallback UI;
  the native runtime is a stub.
- `.github/workflows/ios.yml` runs XcodeGen + unsigned `xcodebuild` simulator
  build on macOS; the native bridge is a stub.
- `.github/workflows/soak.yml` runs microbenchmarks plus loopback HTTP/TLS/SSE/
  WebSocket benchmarks, 10k-request and 100-client invariants. Still in-process,
  not production capacity proof.

CI (`.github/workflows/ci.yml`) runs, on Linux/macOS/Windows:

1. `go mod verify`
2. `go vet ./...`
3. a `gofmt -l .` check (any unformatted file fails the job)
4. `go test -v ./...`
5. a build of `bin/alap`, `bin/alapc`, `bin/alap-lsp`

`go vet` is a required gate: a new warning fails CI.

---

## Test layout

| Area | Test files |
|------|-----------|
| Compiler | `compiler/{lexer,parser,types,codegen,formatter,lsp,canonical,uibridge}/*_test.go` |
| Runtime | `runtime/{vm,actor,gc,scheduler}/*_test.go` |
| UI | `ui/{engine,layout,render,state,theme,widgets,a11y,bridge,animation}/*_test.go` |
| Web | `web/{router,middleware,session,server,ssr,sse,websocket,forms}/*_test.go` |
| Data | `data/{orm,migration,db}/*_test.go` |
| Platforms | `platform/{android,ios,linux,onuron,web}/*_test.go`, `runtime/native/native_test.go` (host C subset) |
| Package manager | `pkg/manager/*_test.go`, `pkg/nilpm/server/*_test.go` |
| End-to-end | `tests/integration_test.go`, `tests/migration_inventory_test.go`, `tests/dual_conformance_test.go`, `examples/pos/*_test.go` |
| Performance/soak | `tests/soak/*_test.go` (benchmarks + bounded invariants) |

---

## Coverage map

Every package below is exercised by at least one test.

| Package | Covered |
|---------|:-------:|
| `compiler/lexer` | ✅ |
| `compiler/parser` | ✅ |
| `compiler/types` | ✅ |
| `compiler/codegen` | ✅ |
| `compiler/formatter` | ✅ |
| `compiler/lsp` | ✅ |
| `compiler/canonical` | ✅ |
| `runtime/vm` | ✅ |
| `runtime/actor` | ✅ |
| `runtime/gc` | ✅ |
| `runtime/scheduler` | ✅ |
| `runtime/repl` | ✅ |
| `ui/engine` | ✅ |
| `ui/layout` | ✅ |
| `ui/render` | ✅ |
| `ui/a11y` | ✅ |
| `ui/bridge` | ✅ |
| `ui/animation` | ✅ |
| `ui/state` | ✅ |
| `ui/theme` | ✅ |
| `ui/widgets` | ✅ |
| `web/router` | ✅ |
| `web/middleware` | ✅ |
| `web/session` | ✅ |
| `web/forms` | ✅ |
| `web/server` | ✅ |
| `web/ssr` | ✅ |
| `web/sse` | ✅ |
| `web/websocket` | ✅ |
| `data/orm` | ✅ |
| `data/db` | ✅ |
| `data/migration` | ✅ |
| `stdlib/json` | ✅ |
| `stdlib/math` | ✅ |
| `stdlib/crypto` | ✅ |
| `stdlib/database` | ✅ |
| `stdlib/fs` | ✅ |
| `stdlib/log` | ✅ |
| `stdlib/net` | ✅ |
| `stdlib/time` | ✅ |
| `pkg/manager` | ✅ |
| `cmd/nil` | ✅ |
| `platform/android` | ✅ |
| `platform/ios` | ✅ |
| `platform/linux` | ✅ |
| `platform/onuron` | ✅ |
| `platform/web` | ✅ |

### Known gaps (no dedicated tests yet)

| Package | Why |
|---------|-----|
| `cmd/{nilc,nills}` | Compiler/LSP entry points; exercised indirectly. `cmd/nil` has direct tests. |
| `compiler/ast` | Pure data types (nodes), no behaviour. |
| `platform/onuron/{nilbus,nilhal,nilui}` | Host-hardware shims; only meaningful on a real device. |
| `examples/{calculator,counter,hello,web-app}` | Sample source; `examples/pos` has tests. |

These gaps are tracked in [`ROADMAP.md`](./ROADMAP.md).

---

## Writing a test

Conventional Go tests, one package at a time. The end-to-end pattern from
`tests/integration_test.go` compiles and runs a snippet through the whole
pipeline:

```go
l := lexer.New("test.nil", src)
tokens := l.Tokenize()

p := parser.New("test.nil", tokens)
prog := p.Parse()

checker := types.New()
checker.CheckProgram(prog)
if len(checker.Errors()) > 0 { /* fail: type errors are fatal */ }

gen := codegen.New("test")
gen.GenerateProgram(prog)
blob := codegen.Serialize(gen.Module())

// execute blob with runtime/vm
```

Keep tests deterministic. The only concurrency-sensitive tests intentionally
block a worker (see `runtime/scheduler/scheduler_test.go`) or a mailbox
(`runtime/actor/actor_test.go`) to prove timeout / error paths.
