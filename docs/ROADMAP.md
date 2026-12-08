# Alap Framework — Roadmap

**Status:** early-alpha prototype.
**Companion:** `onuron_project/docs/ROADMAP.md` (ecosystem-wide phases) and
[`../RELATIONSHIP.md`](../RELATIONSHIP.md) (Alap ↔ nilLang).

This roadmap is deliberately **verifiable**: each milestone is "done" only when a
test or CI gate proves it. A directory or a stub is not a milestone.

---

## Guiding direction

Alap's unique value is its **declarative UI engine, platform adapters, web
server, ORM, and package manager**. The canonical NilLang compiler/runtime lives
in the `nilLang` repository. Alap should therefore:

- keep and harden its UI/data/platform layers, and
- **stop growing a competing compiler/VM**, converging instead on the canonical
  NilLang toolchain.

---

## Milestone 1 — Release hygiene (in progress)

- [x] `go build ./...`, `go vet ./...`, `go test ./...` all pass.
- [x] `go vet` enforced in CI as a gate.
- [x] Release workflow uses the same Go version as CI (`1.25.x`).
- [x] `abi` cgo bridge is `unsafe.Pointer`-clean.
- [x] Core packages have unit tests (compiler stages, runtime, UI, web, data).
- [ ] Raise coverage on the known-gap packages (`runtime/repl`, `ui/animation`,
      `stdlib/*`).

## Milestone 2 — Documentation & honesty

- [x] Detailed `README.md` with architecture, CLI, language, testing.
- [x] `docs/` guides (architecture, CLI, language, platforms, web, data, testing,
      contributing, roadmap).
- [x] Explicit prototype labels; no fabricated capabilities.
- [ ] Cross-link every guide from the docs site (`onuron_project`).

## Milestone 3 — UI engine depth

- [x] Full diff/patch reconciliation from `ui/state` with tests.
  - [x] Keyed matching, inserts/removes, reorder `Move`, prop removal,
    `NodeType`, `Key`, `Index`, complete initial subtrees and `UpdateText`
    patches; keyed + unkeyed regression tests.
  - [x] `ApplyPatches` reference renderer conformance tests and minimal-move
    longest-increasing-subsequence (LIS) optimization for keyed reorders.
- [x] Layout completeness (constraints, wrapping, alignment) with visual tests.
  - [x] Full flex wrapping (rows/columns), min/max main+cross constraints,
    `flex-grow`, `flex-shrink`, `flex-basis`, baseline, `align-self`,
    `align-content`, justify variants, gaps, reverse-capable direction helpers,
    `JustifySpaceEvenly`, `AlignBaseline`.
  - [x] Stable rendered-tree JSON visual golden + keyed/unkeyed patch tests;
    pixel screenshot comparison remains a platform-renderer gate.
- [ ] Widget set parity with the canonical nilLang `pkg/alap/ui` widget list.
- [ ] Reference app (POS) rendered by the engine end-to-end.

## Milestone 4 — Convergence on canonical NilLang

- [~] Replace the in-repo lexer/parser with the canonical nilLang front end
      (feature-tagged), keeping Alap's UI/HIR extensions.
  - [x] `nilc -canonical` / `ALAP_CANONICAL_FRONTEND=1`: explicit canonical
        NilLang check + run; no silent legacy fallback.
  - [x] `-capability` grants; canonical `Result/?` checking and capability
        enforcement on the canonical VM; `compiler/canonical` wrappers.
  - [ ] Legacy Alap remains default; UI/component extensions still need bridge;
        canonical output bytecode format remains separate from NABC.
- [~] Align the standard library surface with canonical nilLang.
  - [x] `web/forms`, `data/db`, `compiler/canonical`, `ResponseBody`, shared
        canonical NilLang packages reused instead of reimplementation.
  - [ ] Complete `db_*`, UI, platform, migration and full stdlib parity.
- [x] Canonical `Result`, `?`, `HTTPError`, diagnostic + capability model on
      explicitly selected canonical pipeline; legacy Alap error model unchanged.
  - [ ] Migrate legacy Alap handlers/compiler to canonical `Result/?`.
- [~] Deprecate the duplicate VM in favour of the canonical runtime.
  - [x] `-canonical` runs canonical NilLang VM; `nilc -nabc` runs legacy NABC;
        no silent fallback.
  - [ ] Switch default and Alap UI pipelines; remove duplicate VM only after
        conformance coverage.

## Milestone 5 — Platform readiness

- [ ] Android/iOS adapters validated on real toolchains (build, not flash).
- [ ] Onuron adapter against the real `nilhal`/`nilui`/`nilbus`.
- [ ] Linux packaging smoke tests in CI.
- [x] Signed `.nilax` bundle output: gzip tar + canonical manifest + SHA-256 +
      Ed25519 signature; `PackageNilax`, `PackageGeneratedProject`, `VerifyNilax`.
      Real Onuron nilpkg key trust/distribution remains pending.

## Milestone 6 — Web & data hardening

- [x] WebSocket upgrade handling (RFC 6455 handshake, masked frames,
      fragmentation, ping/pong, binary, close, rooms), RFC 7692
      permessage-deflate, automatic keepalive, read pumps, write timeouts,
      drop/backpressure policies, and TLS termination (`ListenTLS`,
      `ListenTLSWithConfig`, `ServeTLS`, `ServeTLSWithConfig`, graceful shutdown).
- [~] Real SQLite/Postgres pools: canonical NilLang `RealDBPool` exposed by
      `data/db`; SQLite transactions tested. Postgres live integration and
      `data/orm` driver adapters still require a server and adapter work.
      `data/orm` prototype remains separate.
- [x] Concurrent load tests for the rate limiter; broader router + rate-limit
      soak and slow-client backpressure remain under hardening.

---

## Non-goals (for now)

- Being the canonical NilLang implementation.
- Shipping to production app stores.
- Flashing physical devices.
- Adding syntax without a spec change in canonical NilLang.
