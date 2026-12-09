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
- [x] Raise coverage on the known-gap packages (`runtime/repl`, `ui/animation`,
      `stdlib/*`): deterministic REPL, animation, crypto/fs/log/net/time/
      database tests; coverage 88–100% on the new suites.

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
- [x] Widget set parity with the canonical nilLang `pkg/alap/ui` widget list.
  - [x] Canonical builders for `Page`, `Navigation`, `Table`/`DataGrid`, `Form`,
        `MetricCard`/`Dashboard`, `Modal`, `SplitPane`, `ProductCard`,
        `NumberInput`, `Badge`, `Tabs`, `DatePicker`, `CartLineItem`,
        `CartPanel`, and `ReceiptPreview`; legacy helpers remain unchanged.
  - [x] `CanonicalWidgetTypes`, `IsCanonicalType`, and cycle/duplicate-ID/
        required-prop `ValidateTree` with tests.
- [x] Reference app (POS) rendered by the engine end-to-end.
  - [x] `examples/pos/engine`: integer-minor-unit POS domain (catalog, search,
        tabs, cart, tax, receipt), canonical widget tree, `ui/layout` bounds,
        escaped HTML, and software-raster frames.
  - [x] Deterministic HTML/PNG tests, event-handler mutation tests, and a
        hidden-modal/state-flow test; this is the `ui/engine` pipeline, not the
        legacy VM UI path.
- [x] Renderer backend abstraction with a reference `SoftwareRenderer`; existing
      `Canvas` API preserved.
  - [~] GPU: real **offscreen Vulkan** API proof (`tests/gpu`, CI against
        lavapipe) covering instance/device/render pass/`vkCmdClearAttachments`/
        image-to-buffer readback and pixel validation, plus a **shader
        graphics-pipeline display-list renderer** that consumes
        `ui/render.BuildDisplayList` output (`vkCreateGraphicsPipelines`,
        vertex/fragment SPIR-V, `vkCmdDraw`, readback checksum/pixel tests).
        The same renderer now has a **textured TTF/Unicode glyph-atlas text
        pipeline** (`R8` atlas, sampler/descriptor set, per-glyph UV quads,
        anti-aliased coverage, real advances/kern, composited pixel comparison)
        using OpenType Go Regular with ASCII/Latin-1/Greek/Cyrillic coverage,
        plus an **RGBA texture/image pipeline** (`R8G8B8A8_UNORM` asset,
        sampler/descriptor set, nearest-filtered quad, shader-side rounded-
        rectangle SDF clipping, checkerboard pixel test).
        Still no window pixel readback or multi-frame presenter loop,
        OpenType shaping/complex scripts, general clipping-stack/compositor,
        or Metal backend; this is not a full GPU renderer and makes no
        hardware/real-GPU claim.
  - [~] GPU: real **XCB surface + swapchain present** proof
        (`tests/gpu/swapchain`, CI under Xvfb/lavapipe): real `VkSurfaceKHR`
        via `VK_KHR_xcb_surface`, `VkSwapchainKHR` via `VK_KHR_swapchain`,
        and one acquire/clear/present. No window pixel readback, UI/text
        rendering, or full presenter/compositor claim.
  - [x] `render.PaintTree`: reference tree walker for canvas, buttons, inputs,
        images, dividers, badges, text alignment, invisible/zero-bounds nodes,
        and cycle-safe traversal.
- [x] Canonical render-tree bridge (`ui/bridge`): bidirectional
      `engine.WidgetNode` ↔ canonical NilLang `VNode`, JSON, bounds/cycle checks.
      This is not the legacy `component/build` source bridge.
- [x] Accessibility groundwork: `ui/a11y` semantic nodes, role inference,
      overrides, validation issues and escaped tree dump.
  - [x] Deterministic focus traversal, action dispatcher, bounded live-region
        announcer, duplicate-ID/focus-cycle validation.
  - [x] Backend-independent key/event loop (`Bridge`): Tab/Shift+Tab, Home/End,
        arrows, Enter/Space, Escape and text-entry Backspace mapped to focus or
        actions; labeled-focus announcements; batched `Sink` delivery with
        error requeue; `-race` tests.
  - [x] Browser adapter (`platform/web`): ARIA HTML projection, polite/assertive
        live regions, `window.AlapA11y` runtime, SSE `Sink`, and inline
        `BrowserSink`; escaping/role/state tests.
  - [x] Generated Android/iOS scaffolds ship native accessibility helpers
        (`AlapAccessibility.kt`/`.swift`) with fallback-screen labels and
        announcement hooks, validated by generator tests.
  - [ ] Full native runtime screen-reader bridge: translate the semantic tree,
        focus order, and live regions on Android/iOS/desktop; device-level
        screen-reader tests.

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
  - [x] Explicit legacy naming and rollback: `alapc -legacy` /
        `ALAP_LEGACY_FRONTEND=1` (warning, no default switch), plus a dual-run
        conformance harness. The four core examples now produce byte-for-byte
        identical stdout on legacy and canonical; UI/social examples remain
        legacy-only by design.
  - [x] Strict Alap NABC v1 version check in `Deserialize`; canonical v2 bytes
        are rejected rather than executed under the wrong layout.
  - [x] Main CLI opt-in: `alap run/check --canonical` with explicit
        `--capability` grants and no fallback; canonical
        `alapc -canonical -out` emits NABC v2 (the legacy path emits v1).
        Default execution remains legacy.
  - [x] Source-level UI bridge (`compiler/uibridge`): multiple components,
        `@State`, props lowered to stateless function parameters, `build()`, a
        widget/modifier subset including `ScrollView`/`borderRadius`, `onClick`
        hoisting, `@Entry` metadata policy, `if`/`let` event bodies, proven
        rewrites (`toString`→`str`, `.length`→`len`, `push` mutation), struct
        declarations, top-level functions in the subset, UI-only import dropping,
        and positional child component calls. The shipped POS and social sources
        translate and pass canonical `CheckSource` with a lowered program;
        end-to-end POS/social rendering is **not** claimed. Lifecycle, loops,
        named arguments, non-UI imports and props combined with state remain
        explicit refusals with named `UI_BRIDGE_*` diagnostics.
  - [ ] Legacy Alap remains default; UI/component extensions still need the
        full bridge. The two pipelines emit incompatible NABC encodings (Alap v1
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
  - [x] Host-side native NABC v1 subset runner (`runtime/native`): real C
        decoder/executor for integers, strings, locals, arithmetic,
        comparisons, jumps and PRINT/HALT, with Go-VM parity tests. It does not
        implement calls/arrays/maps/floats/UI and is not a mobile runtime.
  - [x] Generated-project static consistency checks (Kotlin/JNI/CMake symbols,
        asset presence, stale ABI prefix rejection) for Android and iOS.
  - [x] Android scaffold Gradle/NDK project builds APKs in CI, with an API 35
        emulator instrumentation smoke test of the explicit fallback UI.
  - [x] iOS XcodeGen project + unsigned `xcodebuild` simulator build in CI.
  - [x] Native scaffold accessibility hooks: Android `AlapAccessibility`
        (announcements, content descriptions, live regions) and iOS
        `AlapAccessibility` (VoiceOver announcements, labelled fallback
        controls); generator validation and tests. These are scaffold hooks,
        not a runtime tree bridge.
  - [ ] Real Android/iOS native runtime execution, signing/provisioning,
        simulator launch/device runtime tests.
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
- [x] Canonical NilLang `.nilax` ZIP bridge: `PackageCanonicalNilax`,
      `PackageCanonicalProject`, `ReadCanonicalNilax`, `VerifyCanonicalNilax`
      (ZIP `manifest.json` + `bytecode/main.nabc`, reproducible `BuildTime`,
      explicit `AddFiles`). Legacy signed gzip-tar remains import-only via
      `ImportLegacyNilax` (`PackageNilax`, `PackageGeneratedProject`,
      `VerifyNilax`). CLI default packaging and the UI-IR `.nilax` JSON naming
      question remain open; see `CONVERGENCE.md` §2/§6.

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
        concurrent-runner tests; live PostgreSQL and MySQL CI workflows.
  - [ ] MySQL DDL atomicity limits, exhaustive cross-dialect/planner parity.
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
  - [x] Bounded deterministic backtracking solver; `alap pm install --locked`,
        `sync`, `verify`, `resolve`, `list`, `add`, `remove`; signed index
        verification with a supplied trust store.
  - [x] Opt-in registry discovery at `<base>/.well-known/nilpm.json` and
        bearer/basic/custom-header authorization with cross-origin credential
        stripping, strict redirect policy, and CLI `--discover`/`--token`/
        `--auth-header`. No public registry URL is assumed or shipped.
  - [x] Cross-process artifact-cache lock: portable `O_EXCL` lock file, owner
        tokens, bounded contention, mtime stale takeover, owner-only release,
        and a concurrent-download test (`-race`).
  - [x] Self-hostable registry slice (`pkg/nilpm/server`, `cmd/nilpmd`):
        `/.well-known/nilpm.json`, canonical/signed index, artifact serving,
        optional bearer-auth publish, safe names/paths, and client-integration
        tests. Loopback by default; unsigned/HTTP modes warn explicitly.
  - [x] Local trust-root tooling (`alap pm trust init/show/verify/rotate/
        fetch/export-store`): deterministic signed key inventories,
        pinned-fingerprint HTTP fetch, pinned-store verification, overlap
        rotation signed by old and new keys, and `TrustStore` export.
        Distribution remains out of band.
  - [ ] A hosted public registry, automatic trust-root distribution, and
        lifecycle hooks. Lifecycle hooks are deliberately not executed; NilPM
        never runs package code.
- [x] Scheduler reliability: panic recovery, per-task contexts, `SpawnContext`/
      `TrySpawn`, graceful `Shutdown`, queue accounting, stats and race tests.
  - [ ] Forcible termination of context-ignoring tasks is not possible without
        process isolation.
- [x] Benchmarks and bounded soak invariants (`tests/soak`), including loopback
      HTTP/TLS/SSE/WebSocket, 10k-request and 100-client soaks; weekly CI.
      Still in-process, not production capacity proof.

---

## Non-goals (for now)

- Being the canonical NilLang implementation.
- Shipping to production app stores.
- Flashing physical devices.
- Adding syntax without a spec change in canonical NilLang.
