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
- [x] Renderer backend abstraction with a reference `SoftwareRenderer`; existing
      `Canvas` API preserved. GPU/Vulkan/Metal backends remain future work.
- [x] Accessibility groundwork: `ui/a11y` semantic nodes, role inference,
      overrides, validation issues and escaped tree dump.
  - [x] Deterministic focus traversal, action dispatcher, bounded live-region
        announcer, duplicate-ID/focus-cycle validation.
  - [ ] Platform screen-reader bridge, key/event loop integration, real
        announcement delivery.

## Milestone 4 — Convergence on canonical NilLang

**Specification:** [`CONVERGENCE.md`](./CONVERGENCE.md) (current boundaries,
ownership matrix, phases, exit gates, rollback) and
[`adr/0001-canonical-nilang-authority.md`](./adr/0001-canonical-nilang-authority.md)
(authority decision). The migration is **not** complete: Alap still runs its
legacy pipeline by default.

- [~] Replace the in-repo lexer/parser with the canonical nilLang front end
      (feature-tagged), keeping Alap's UI/HIR extensions.
  - [x] `alapc -canonical` / `ALAP_CANONICAL_FRONTEND=1`: explicit canonical
        NilLang check + run; no silent legacy fallback.
  - [x] `-capability` grants; canonical `Result/?` checking and capability
        enforcement on the canonical VM; `compiler/canonical` wrappers.
  - [x] Current boundary pinned by tests: canonical check/run works, legacy
        Alap UI/component source is rejected without fallback, and a missing
        `stdout` grant is an explicit `DeniedError`.
  - [ ] Legacy Alap remains default; UI/component extensions still need the
        bridge. The two pipelines emit incompatible NABC encodings (Alap v1
        little-endian, nilLang v2 big-endian; same magic, different decoders);
        the compatibility decision and deprecation window are in
        `CONVERGENCE.md` §5, not implemented yet.
- [~] Align the standard library surface with canonical nilLang.
  - [x] `web/forms`, `data/db`, `compiler/canonical`, `ResponseBody`, shared
        canonical NilLang packages reused instead of reimplementation.
  - [ ] Complete `db_*`, UI, platform, migration and full stdlib parity.
- [x] Canonical `Result`, `?`, `HTTPError`, diagnostic + capability model on
      explicitly selected canonical pipeline; legacy Alap error model unchanged.
  - [ ] Migrate legacy Alap handlers/compiler to canonical `Result/?`.
- [~] Deprecate the duplicate VM in favour of the canonical runtime.
  - [x] `-canonical` runs canonical NilLang VM; `alapc -nabc` runs legacy NABC;
        no silent fallback.
  - [ ] Switch default and Alap UI pipelines; remove duplicate VM only after
        conformance coverage and the `CONVERGENCE.md` phase-5 deprecation gates.

## Milestone 5 — Platform readiness

- [~] Android/iOS adapters validated on real toolchains (build, not flash).
  - [x] Generated-project static consistency checks (Kotlin/JNI/CMake symbols,
        asset presence, stale ABI prefix rejection) for Android and iOS.
  - [x] Android scaffold Gradle/NDK project builds a debug APK in CI, with a
        clearly labelled native-runtime stub and no fake NABC execution.
  - [ ] Real Android native runtime/JNI execution, emulator/device tests, iOS
        Xcode project generation/signing and simulator/device validation.
- [~] Onuron adapter against the real `nilhal`/`nilui`/`nilbus`.
  - [x] Deny-by-default capabilities, explicit grant/revoke, manifest parsing,
        provider/broker interface and permission errors.
  - [x] RPC-backed `NilRTProvider` over nilbus: bounded JSON, timeout/cache,
        fail-closed decisions, grant/revoke/invalidation and fake-bus tests.
  - [ ] Real nilrt service deployment, user-consent UI, bus-peer authentication,
        signature-before-permission flow, push revocation and live integration.
- [x] Linux packaging smoke tests in CI (generated project, shell syntax, NABC
      runner, optional `appimagetool`). Real AppImage/Flatpak release builds
      remain environment-gated.
- [x] Signed Alap `.nilax` bundle output (legacy gzip-tar + SHA-256 + Ed25519):
      `PackageNilax`, `PackageGeneratedProject`, `VerifyNilax`. This is **not**
      the canonical NilLang `.nilax` ZIP format; see `CONVERGENCE.md` §2.

## Milestone 6 — Web & data hardening

- [x] WebSocket upgrade handling (RFC 6455 handshake, masked frames,
      fragmentation, ping/pong, binary, close, rooms), RFC 7692
      permessage-deflate, automatic keepalive, read pumps, write timeouts,
      drop/backpressure policies, and TLS termination (`ListenTLS`,
      `ListenTLSWithConfig`, `ServeTLS`, `ServeTLSWithConfig`, graceful shutdown).
- [x] Real SQLite/Postgres pools: canonical NilLang `RealDBPool` exposed by
      `data/db`; SQLite transactions tested; live PostgreSQL CI job added.
  - [x] `data/orm.SQLDriver` real driver adapter with dialect-aware rebinding;
        SQLite local tests plus PostgreSQL/MySQL live CI workflows.
  - [x] `data/migration.SQLRunner`: checksums/drift detection, per-migration
        transactions, PostgreSQL advisory lock, SQLite/MySQL lock table,
        concurrent-runner tests.
  - [ ] MySQL DDL atomicity limits, Postgres live migration run, exhaustive
        cross-dialect/planner parity.
- [x] Concurrent load tests for the rate limiter; trusted-proxy client-IP
      resolution stops spoofed `X-Forwarded-For` from being trusted by default.
- [x] Session store (`web/session`): secure random IDs, TTL/idle expiry,
      rotation, LRU cap, secure cookie defaults. In-memory only; no distributed
      store.
- [x] Router fuzz tests, duplicate-slash normalization, route conflict
      detection and shared-params backtracking fix.
- [x] NilPM artifact pipeline: resolved-URL download, SHA-256/SRI verification,
      atomic cache, lockfile verification, `InstallFromLock`.
  - [x] Strict semver parse/compare/constraints; registry index fetch, transitive
        resolution with cycle/conflict detection; Ed25519 trust store; safe
        tar.gz extraction and atomic `PackageInstaller`.
  - [ ] Public registry discovery/auth, trust-root distribution/rotation,
        backtracking solver, CLI wiring, cross-process cache locking, package
        lifecycle hooks.
- [x] Scheduler reliability: panic recovery, per-task contexts, `SpawnContext`/
      `TrySpawn`, graceful `Shutdown`, queue accounting, stats and race tests.
  - [ ] Forcible termination of context-ignoring tasks is not possible without
        process isolation.
- [x] In-process benchmarks and bounded soak invariants (`tests/soak`), weekly
      CI workflow. Not production capacity proof; no real sockets/HTTP/TLS/disk.

---

## Non-goals (for now)

- Being the canonical NilLang implementation.
- Shipping to production app stores.
- Flashing physical devices.
- Adding syntax without a spec change in canonical NilLang.
