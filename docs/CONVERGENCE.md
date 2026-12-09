# Alap ↔ NilLang Convergence Specification

**Status:** Proposed. The decision is recorded; the implementation is **not**
converged. Alap still ships two NilLang pipelines.
**Last updated:** 2026-12-08
**Decision record:** [`adr/0001-canonical-nilang-authority.md`](./adr/0001-canonical-nilang-authority.md)
**Canonical ecosystem records:** `nilLang/docs/adr/0001-canonical-nilang-implementation.md`,
`0002-compiler-and-cli-ownership.md`, `0003-nilax-package-and-abi-versioning.md`,
`0004-capability-enforcement.md`.

This document is the honest map of what is true today, what the target is, and
how the repository gets there without a silent change of behaviour. A checked
box means the statement is true in this repository today. A sentence in a
"future" phase is not a claim that it works.

---

## 1. Current state

### 1.1 Language authority

The authoritative NilLang implementation is the Go implementation in
[`nilLang`](../../nilLang/): its compiler, evaluator and bytecode VM define the
language. Alap's `compiler/` and `runtime/vm/` are a separate early-alpha
implementation and are **not** a conformance reference. This matches
`nilLang/docs/adr/0001-canonical-nilang-implementation.md`.

### 1.2 What runs by default

The Alap pipeline is still the default:

```text
compiler/lexer → compiler/parser → compiler/types
  → compiler/codegen (NABC v1) → runtime/vm → engine.UITree
```

`cmd/nil` (`alap run`, `alap build`, `alap check`, `alap fmt`, `alap lsp`,
`alap repl`) and `cmd/nilc` without a canonical flag use those packages.

### 1.3 Canonical opt-in

Canonical NilLang is reachable only when explicitly selected:

```bash
alapc -canonical -check file.nil
alapc -canonical -run   file.nil
alapc -canonical -run -capability stdout file.nil
ALAP_CANONICAL_FRONTEND=1 alapc -run file.nil

# The project CLI exposes the same explicit opt-in for run/check.
alap run   --canonical file.nil
alap check --canonical file.nil
alap run   --canonical --capability stdout file.nil
```

`compiler/canonical` wraps canonical `frontend`, `compiler`, `capability` and
`vm`. Its `Run`:

1. calls canonical `Check`;
2. refuses to compile when `Result.OK` is false;
3. compiles `Result.Lowered` with the canonical compiler;
4. executes canonical NABC on the canonical VM with `GrantChecker` installed;
5. returns an error instead of invoking the Alap pipeline.

There is **no silent fallback**. If canonical parsing, checking, compilation or
execution fails, the command fails.

Current limits of `-canonical`:

- only `-check` and `-run` are supported;
- `-out` and `-dump` are refused rather than emitting a misleading artifact;
- legacy Alap UI/component syntax is rejected;
- `Run` executes the source as written; a `fn main` is only called if the
  source calls `main()` (or otherwise reaches it at top level). The same rule
  applies to `alap run --canonical`: it does not append `main();`;
- `alap check`/`alap run` remain legacy by default; `--canonical` is opt-in and
  `--legacy` is the explicit (warning) rollback. `alap build` has no canonical
  opt-in yet.

### 1.4 What has already been reused

| Alap package | Canonical source | State |
|---|---|---|
| `compiler/canonical` | `compiler/frontend`, `compiler/compiler`, `compiler/hir`, `compiler/mir`, `compiler/vm`, `compiler/wasm` | Wrappers exist; `Run` uses frontend + VM; `BuildWasm` uses HIR + MIR + WASM. |
| `web/forms` | `pkg/alap/forms` | Alias/re-export; Alap owns HTTP parsing. |
| `data/db` | `pkg/alap/data` (`RealDBPool`, `RealTx`) | Alias/re-export; real SQLite/Postgres pools. `data/orm` and `stdlib/database` remain Alap prototypes. |
| `web/router` / `web/server` | canonical server response contract | `ResponseBody` is mirrored; not a full server replacement. |

### 1.5 What is deliberately not true yet

- Alap is not a thin application layer over canonical NilLang.
- There is no UI/component syntax bridge.
- The default runtime is still the duplicate VM.
- The two NABC bytecode encodings are not interchangeable.
- Both pipelines are not covered by one conformance suite.
- `.nilax` does not have one implementation inside this repository.
- No default switch, deletion, or deprecation window has happened.

---

## 2. Ownership matrix

"Target owner" is the owner after convergence, not today's owner. "Current
default" names what a user gets without an explicit flag.

| Surface | Current implementation(s) | Current default | Target owner | Gap / exit condition |
|---|---|---|---|---|
| **Lexer / tokens** | `compiler/lexer` (Alap dialect); `nilLang/compiler/lexer` via `compiler/canonical` | Alap legacy | nilLang | Canonical grammar is the only language grammar. Alap UI sugar is translated by a bridge, not by a second lexer. Duplicate lexer deleted after the P5 gate. |
| **Parser / AST** | `compiler/parser` + `compiler/ast`; canonical parser/AST via frontend | Alap legacy | nilLang | Bridge accepts only the documented legacy component/build surface; all other syntax follows canonical. Rejection is a diagnostic, never a fallback. |
| **Typechecker / diagnostics** | `compiler/types`; canonical `compiler/typecheck` + `compiler/diagnostics` | Alap legacy | nilLang | Every execution path checks canonical `Result.OK` first. One diagnostic vocabulary and one span model. Legacy checker removed. |
| **HIR** | No Alap HIR. Canonical `compiler/hir` is used only by `canonical.BuildWasm` | Not used by default run | nilLang | Default execution path must reach HIR where the canonical backend requires it; currently only the WASM opt-in does. |
| **MIR** | No Alap MIR. Canonical `compiler/mir` is used only by `canonical.BuildWasm` | Not used by default run | nilLang | Same as HIR; canonical code generation is the only backend once phase 3/4 lands. |
| **VM** | `runtime/vm` (Alap NABC v1); canonical `compiler/vm` (canonical NABC) | Alap legacy | nilLang | `Run` already uses canonical VM when selected. Default switch requires the UI bridge and bytecode decision. Duplicate VM is read-only/removed only after the deprecation gate. |
| **Bytecode** | `compiler/codegen.Serialize` (magic `NABC`, little-endian `u32` version `1`); canonical `pkg/compiler.EncodeBytecode` (magic `NABC`, big-endian `u16` version `2`) | Alap v1 | nilLang | The same magic does **not** mean compatibility. Decision: canonical v2 is the only format emitted; v1 is import-only for a window. See §4. |
| **Standard library** | `stdlib/*` and `runtime/vm` builtins (`db_*`, `fs_*`, `http_*`, …); canonical builtins and `pkg/stdlib` | Alap legacy | nilLang semantics; Alap host bindings only where platform-specific | `db_*` and several host builtins are not available canonically. Each is mapped, re-exported, or explicitly declared unsupported. |
| **UI DSL** | Alap `component`/`@Component`/`@Entry` + `build()` and UI opcodes (`OP_UI_*`); canonical `component` + `render` returning a hash; `ui/bridge` maps Alap `WidgetNode` ↔ canonical `VNode` at the render-tree level | Alap legacy syntax on Alap VM | **nilLang owns the language syntax; Alap owns the compatibility bridge, UI engine and lifecycle contract** | `ui/bridge` implements the render-tree interoperability layer (JSON, bounds, cycle checks), but the source-level legacy `component/build` → canonical syntax/IR bridge is still missing. Canonical `render` is the long-term syntax; `build()` is compatibility input. Alap's `ui/` engine remains the application renderer. |
| **Forms** | `web/forms` re-exports `pkg/alap/forms` | Canonical validation semantics, Alap HTTP binding | nilLang forms; Alap web binding | Re-export is real. Remaining work is parity for every rule and error/Result mapping at the web boundary. |
| **Data** | `data/db` re-exports canonical real pools; `data/orm` has a real `database/sql` adapter with Postgres/SQLite/MySQL/MariaDB dialect rendering; `stdlib/database` and the in-memory `data/orm` transaction boundary remain prototypes; `data/migration` has a transactional `SQLRunner` with checksums/locks | Mixed | nilLang for pools/contracts; Alap only for modules canonical does not own | SQLite is tested, PostgreSQL/MySQL live CI exists; MySQL DDL atomicity is server-limited. `data/migration` remains an Alap module, not canonical NilLang. Do not present the prototype ORM transaction boundary or embedded DB as canonical. |
| **Platform adapters** | `platform/{android,ios,linux,onuron,web}`; `platform/onuron/{nilbus,nilhal,nilui}` are local simulations | Alap | Alap owns adapters; nilLang/OnuronOS own runtime, ABI and service contracts | Adapters consume Alap NABC v1 today. They must consume canonical bytecode/ABI and target real `nilrt`/`nilbus`/`nilhal`, not local shims. Device/build validation is still pending. |
| **Packaging / `.nilax`** | Alap `platform/onuron/nilax.go`: legacy gzip tar with `MANIFEST` (`format: "nilax-1"`) + Ed25519 `SIGNATURE`; `platform/onuron/canonical.go`: canonical NilLang ZIP producer/reader/importer via `nilLang/pkg/bundle` | Legacy `PackageNilax`; canonical bridge is opt-in | nilLang owns the package format (nilLang ADR 0003); Alap is a producer/consumer | Canonical ZIP (`manifest.json` + `bytecode/main.nabc`) is produced by `PackageCanonicalNilax`/`PackageCanonicalProject`, read/verified by `ReadCanonicalNilax`/`VerifyCanonicalNilax`, and legacy archives can be imported safely with `ImportLegacyNilax`. Legacy remains import-only. CLI default packaging and the UI-IR `.nilax` JSON naming issue in §6 are still open. |
| **CLI / language tooling** | `cmd/nil` (`alap`), `cmd/nilc` (`alapc`), `cmd/nills`; canonical `nil`, `nilc`, `nil-lsp` | Alap binaries, legacy check/fmt/lsp/repl | nilLang for language tooling; Alap for application commands | `alapc -canonical` exists, and `alap run/check --canonical` now opt in to canonical NilLang. `alap check/fmt/lsp/repl` still default to Alap packages; `alap build` has no canonical mode. Each either delegates to canonical or is renamed so it cannot be mistaken for canonical. |
| **Runtime ABI / services (`nilrt`, `nilbus`, `nilhal`)** | Canonical C runtime under `nilLang/runtime/core` and canonical Go VM; Alap `runtime/vm` claims `nilrt`; local `platform/onuron/nilbus`, `nilhal`, `nilui` | Alap local shims | nilLang / OnuronOS define runtime and ABI; Alap consumes | No stable C ABI in Alap. Local shims are not verified against a real Onuron host. ABI version reporting and real-service tests are missing. |

---

## 3. Target architecture

```text
            canonical NilLang (language authority)
  core .nil source        Alap legacy component/build sugar
        │                              │
        │                              ▼
        │                    Alap syntax bridge
        │                    (only documented UI sugar;
        │                     canonical AST/IR output)
        ▼                              │
  canonical frontend                   │
  lexer → parser → typecheck            │
  Result{OK, Lowered, Diagnostics}      │
        │                              │
        ▼                              ▼
  canonical HIR → MIR → canonical NABC v2 / VM / WASM
        │
        ▼
  canonical UI contract / IR  ──►  Alap UI engine, nilui, platform hosts

  Alap application layer (consumers, not language owners):
  web/server, forms binding, data/db re-export, package manager,
  Android/iOS/Linux/Onuron/Web adapters, Onuron service clients
```

Non-negotiable rules:

1. **One language authority.** Alap may translate syntax; it may not define
   semantics. A disagreement is resolved in nilLang's favour.
2. **One gate.** No backend runs when canonical `Result.OK` is false. The gate
   is `frontend.Check` (or an Alap wrapper that calls it), not a second
   typechecker.
3. **No silent fallback.** Rejection is an error with canonical diagnostics. An
   explicit legacy mode may exist during a deprecation window, but it is named,
   logged, and tested.
4. **The bridge is explicit and versioned.** Only the documented legacy UI
   surface is translated. Unknown or partially supported constructs are named
   errors, not dropped nodes.
5. **Artifacts have one owner.** Canonical NABC/`.nilax`/ABI is the contract;
   Alap adapters consume it. Alap-only formats remain Alap-only and are marked
   prototype.
6. **Alap-only value stays Alap.** UI engine, web server, platform generation,
   package-manager UX and application scaffolding are not moved into the
   language.

---

## 4. Phased migration plan and exit criteria

Each phase keeps the previous phase's tests. Phases may overlap in research but
not in "done" claims: a phase is done only when its exit commands pass.

### Phase 0 — Establish truth and pin the boundary (this change)

**Status:** done by this change (documentation + boundary tests).

Deliverables:

- this specification and ADR 0001;
- ROADMAP M4 links;
- tests in `compiler/canonical` for:
  - canonical check/run;
  - canonical rejection of legacy Alap UI/component source with no fallback;
  - explicit capability denial when `stdout` is not granted.

**Exit gate:**

```bash
GOWORK=off go test ./compiler/canonical -count=1
GOWORK=off go vet ./compiler/canonical
```

Both must pass. The tests must fail if a future change silently routes legacy
source to the Alap VM or treats a missing capability as a grant.

### Phase 1 — Canonical check gate for core source (still opt-in)

**Goal:** every core `.nil` example and every new core test is classified by the
canonical frontend. Legacy pipeline remains the default executor.

Work:

- keep `tests/migration_inventory_test.go` exhaustive as examples are added;
- add CI execution of the inventory and canonical CLI smoke checks;
- record each remaining rejection as `ui` or `stdlib`, never as "unknown";
- do not flip `wantOK` unless the canonical frontend actually accepts the file.

**Exit criteria:**

- no unclassified `.nil` file in `examples/`;
- every `core` row is `wantOK=true`;
- every `ui`/`stdlib` row has a named bridge or stdlib gap;
- canonical `-check` works on all core examples.

**Verifiable commands:**

```bash
GOWORK=off go test ./tests -run TestCanonicalMigrationInventory -count=1
GOWORK=off go run ./cmd/nilc -canonical -check examples/hello/main.nil
GOWORK=off go test ./compiler/canonical -count=1
```

### Phase 2 — UI/component bridge

**Goal:** run the preserved Alap UI syntax on canonical frontend + VM without
silent fallback.

Work:

- define the accepted legacy surface (`component`, `@Component`, `@Entry`,
  `@State`, `build()`, widget/view calls, event blocks);
- translate it to canonical `component`/`render` or canonical UI IR **before**
  the canonical check, or immediately after parsing with a documented lowering;
- map canonical diagnostics back to original source spans;
- map UI events, props, state and keyed identity;
- keep Alap `ui/` as renderer and platform integration;
- retain an explicit `--legacy-ui` escape hatch for one release, with a warning.

**Exit criteria:**

- `examples/social`, `examples/web-app`, `examples/pos/src/pos_app.nil` run
  through the bridge on the canonical VM;
- the bridge has negative tests for unsupported constructs and ambiguous
  widgets;
- no source that the canonical gate rejects reaches the Alap VM implicitly;
- the existing "no fallback" test still passes unchanged.

**Verifiable commands (the bridge tests land with this phase):**

```bash
GOWORK=off go test ./compiler/canonical -run 'TestCanonicalRunDoesNotFallBackToLegacyUI' -count=1
GOWORK=off go test ./tests -run TestCanonicalMigrationInventory -count=1
GOWORK=off go test ./tests -run TestUiExamplesRunOnAlap -count=1
```

The last command proves the current Alap UI examples still work; the bridge
phase must add its equivalent canonical-run test before claiming completion.

### Phase 3 — Bytecode compatibility decision and canonical emission

**Decision (recorded here, implementation pending):**

- canonical NilLang NABC (magic `NABC`, big-endian `u16` version `2`) is the
  **only format emitted** after this phase;
- Alap NABC v1 (magic `NABC`, little-endian `u32` version `1`) is
  **import-only** during a deprecation window;
- the two encodings share a magic but not a decoder. A single reader may
  dispatch on the version field, but the canonical VM must never execute v1 and
  the legacy VM must never execute v2;
- `alapc -canonical -out` may emit canonical NABC only after an explicit format
  decision in the CLI; until then it must keep refusing rather than mislabel
  output.

Work:

- add an explicit format-version dispatch and rejection tests for both magic-
  matching-but-wrong-version cases;
- make platform adapters accept canonical bytecode (or a documented adapter
  envelope), not silently pass v1 bytes to a v2 host;
- document the supported v1 window and the last release that reads it.

**Exit criteria:**

- `compiler/codegen` no longer emits NABC v1 for any supported build target;
- canonical v2 round-trips and rejects v1/trailing bytes;
- `alapc -nabc -run` remains the only v1 execution path during the window;
- adapters have a negative test proving they do not accept the wrong version.

**Verifiable commands:**

```bash
GOWORK=off go test ./compiler/canonical -count=1
GOWORK=off go test ./compiler/codegen -count=1
GOWORK=off go test ./platform/... -count=1
(cd ../nilLang && GOWORK=off go test ./pkg/compiler -count=1)
```

### Phase 4 — Default switch (release-gated, reversible)

**Goal:** `alap run`, `alap build`, `alap check` use canonical frontend + bridge
by default.

Work:

- make canonical the default only after phases 1–3 exit;
- keep `ALAP_LEGACY_FRONTEND=1` (name to be finalised) as an explicit,
  warning-emitting rollback for one release;
- make `-canonical` a deprecated no-op or remove it after the warning window;
- keep the legacy pipeline buildable and tested, but not selected.

**Exit criteria:**

- full `go test ./...` and `go vet ./...` pass;
- every example and every platform generator test passes under the default;
- no test relies on an implicit fallback;
- a documented rollback command exists and is exercised in CI once.

**Verifiable commands:**

```bash
GOWORK=off go test ./... -count=1
GOWORK=off go vet ./...
GOWORK=off go run ./cmd/nilc -canonical -run examples/hello/main.nil
```

### Phase 5 — Remove the duplicates

**Deprecation gates (all required):**

1. canonical has been the default for at least one released version;
2. the explicit legacy switch has been available for at least one release and
   is unused by supported examples/tests;
3. NABC v1 has been import-only for the published window;
4. a dependency map shows every remaining importer of `compiler/lexer`,
   `compiler/parser`, `compiler/types`, `compiler/codegen`, `runtime/vm`;
5. release notes name the removal and the replacement.

Work:

- delete the duplicate frontend/VM and their tests only after the gates;
- retain the conformance corpus as the authority, not the deleted code;
- remove the legacy NABC writer/reader when the window closes;
- update `RELATIONSHIP.md`, `ARCHITECTURE.md`, `CLI.md`, `LANGUAGE.md`,
  `TESTING.md` and this document in the same change.

**Exit criteria:**

- no supported code imports the deleted packages;
- `go test ./...`, `go vet ./...` and the canonical conformance run pass;
- the archive of old behavior is documentation and release artifacts, not a
  live second implementation.

**Verifiable commands:**

```bash
GOWORK=off go test ./... -count=1
GOWORK=off go vet ./...
GOWORK=off go list -deps ./cmd/... | grep -E 'compiler/(lexer|parser|types)|runtime/vm' && exit 1 || true
```

The last command is a guard: it must produce no legacy package in the default
CLI dependency graph after removal.

### Phase 6 — Package, ABI and platform alignment

**Goal:** the artifacts and hosts match the canonical contract.

Work:

- adopt canonical ZIP `.nilax` (`manifest.json`, contract format version) and
  keep the Alap gzip-tar reader only as a migration importer;
- consume canonical runtime ABI declarations and report the version in built
  artifacts;
- replace local `nilbus`/`nilhal`/`nilui` simulations with real host services or
  clearly label them as simulation-only;
- add device/toolchain validation for Android, iOS, Linux and Onuron.

**Exit criteria:**

- one `.nilax` writer and one verifier, both canonical;
- legacy gzip-tar packages either migrate or fail with a named message;
- platform tests prove the canonical bytecode version and ABI are accepted;
- no docs claim device readiness without a recorded test.

**Verifiable commands:**

```bash
GOWORK=off go test ./platform/onuron/... -count=1
GOWORK=off go test ./platform/... -count=1
(cd ../nilLang && GOWORK=off go test ./pkg/bundle ./pkg/contract ./pkg/nilpkg -count=1)
```

---

## 5. Bytecode compatibility decision (detail)

Current facts:

| Property | Alap legacy | Canonical nilLang |
|---|---|---|
| Magic | `NABC` | `NABC` |
| Version field | little-endian `u32`, value `1` | big-endian `u16`, value `2` |
| Encoder | `compiler/codegen.Serialize` | `nilLang/pkg/compiler.EncodeBytecode` |
| Decoder | `compiler/codegen.Deserialize` | `nilLang/pkg/compiler.DecodeBytecode` |
| Executor | `runtime/vm` | `nilLang/compiler/vm` |
| Interchangeable? | **No** | **No** |

Decision:

1. Canonical NABC v2 is the emitted format for all converged targets.
2. Alap NABC v1 is not "legacy-compatible"; it is a different format that
   happens to share a magic. A decoder must reject the wrong version, not guess.
3. During the deprecation window, v1 is readable only by the explicit legacy
   path (`alapc -nabc -run`) and is never executed by the canonical VM.
4. The removal of the v1 writer and reader is a Phase 5 gate, not a side effect
   of the default switch.
5. A package or adapter that cannot state its bytecode version is unsupported;
   version absence is refused rather than assumed to mean v1 or v2.

---

## 6. API / ABI contract checklist

These are the contracts Alap must satisfy before it can call itself an
application framework on canonical NilLang. "Pinned" means a test proves the
current behavior.

### Canonical frontend `Result`

- [x] `Result.OK` is the only execution gate; `Run` refuses on `!OK`.
- [x] `Result.Lowered` is the backend input; `Result.Program` remains the source
      representation for tooling.
- [x] `Result.Diagnostics` and `Result.ParseErrors` are exposed by
      `compiler/canonical`.
- [ ] Alap LSP/CLI consume the same structured result for every command, not
      just `alapc -canonical` (currently `printCanonicalDiagnostics` is local to
      `cmd/nilc`).

### Diagnostics

- [x] Canonical diagnostics carry stable codes, severity, spans, context,
      suggestions and optional AI explanation.
- [x] Parse errors remain separate from typed diagnostics.
- [ ] One mapping from canonical diagnostics to Alap CLI/LSP output for both
      pipelines; no invented codes, no dropped parse errors.
- [ ] UI bridge diagnostics point at original component/build source, not at
      synthesized canonical source.

### Capabilities

- [x] `Options.Capabilities` pre-enables grants in the canonical checker.
- [x] `GrantChecker` is installed on canonical `Run`; a missing grant returns a
      typed `*capability.DeniedError` (E0201), not a silent no-op.
- [x] `alap run --canonical --capability <name>` forwards repeatable, ordered
      grants to `Options.Capabilities`; without it canonical execution remains
      fail-closed, and legacy selection rejects `--capability`.
- [x] Tests pin both the grant (`stdout`) and the refusal (no grant).
- [ ] Indirect calls are still ungated in canonical NilLang
      (`let f = writeFile; f(...)`); this is a documented language limitation,
      not something Alap may paper over.
- [x] Alap no longer grants ambient authority in the Onuron adapter: `New()`
      starts with no capabilities, `Init()` grants nothing, gated operations
      return `*PermissionError`, and grants come from an explicit
      `CapabilityProvider`/host grant or a manifest applied through a trusted
      provider.
- [x] Onuron manifest permissions are parsed (`ParseManifestPermissions`) but
      parsing alone never grants; `ApplyManifestPermissions` requires an
      explicit provider and fails closed without one. Local revoke overrides
      win over a permissive provider.
- [ ] Real `nilrt` permission-broker integration, user-consent UI, signature
      verification before applying permissions, and automatic provider
      revocation propagation remain unimplemented.
- [ ] Manifest capability names and host permissions must use the canonical
      vocabulary and default-deny unknown names. (Unknown names are now denied
      at use time, but vocabulary validation is not yet enforced at parse time.)

### Error / `Result` / `?` model

- [x] Canonical NilLang has `Result<T, E>`, optional/`?` and canonical
      diagnostics; `Result/?` checking is part of the canonical gate.
- [ ] Alap legacy handlers still use Go `error`/`HTTPError`; there is no
      migration of Alap handler source to canonical `Result/?`.
- [ ] The web boundary must map canonical `Result`/`HTTPError`/`ResponseBody`
      without flattening categories.
- [ ] No doc may claim Alap's legacy error model is the canonical model.

### UI bridge

- [~] Legacy `component`/`build()` is accepted as compatibility input and
      lowered by a versioned bridge. Slice 3 (`compiler/uibridge`) translates
      multiple components, `@State`, `prop`/`@Prop` inputs, a single `build()`
      tree per component, `onClick` handlers, `if`/`let` event bodies, proven
      `toString`→`str`/`.length`→`len` rewrites and `push` mutation, struct
      declarations, top-level functions whose bodies stay in the subset, and
      imports from a documented UI-only allowlist (dropped with a warning).
      Stateless components lower to canonical functions with props as
      parameters; stateful components stay canonical `component`/`render`/`on`.
      Child component use lowers to a positional call expression. `@Entry` is
      accepted only as explicit metadata (`AllowEntry` warning); lifecycle,
      loops, named arguments, non-UI imports, props combined with state, and
      unsupported widgets remain explicit refusals. **The shipped social source
      translates, passes canonical `CheckSource`, and lowers; end-to-end social
      rendering is not claimed.** The shipped POS source remains covered.
- [ ] Canonical `component`/`render` is the long-term syntax; the bridge does
      not add new canonical grammar.
- [ ] Props, slots, keys, lifecycle and disposal fully survive the bridge. Props
      are supported only as stateless function parameters; runtime event
      dispatch for a function-lowered component is not wired, and canonical
      renderers may ignore `ScrollView`/layout-only hash keys.
- [x] Unsupported widgets and ambiguous constructs are named errors, not empty
      nodes or silent drops (slice-1 `UI_BRIDGE_*` diagnostics).
- [x] The current boundary is pinned: canonical `Run` rejects legacy UI source
      and does not execute the Alap VM.
- [x] A dual-run harness compares legacy and canonical output for the core
      examples. After migrating the examples to canonical `str`/`len`/`println`
      and fixing typed empty arrays, all four core examples produce identical
      stdout; UI/social remain legacy-only by design.

### Package / `.nilax` format

- [x] Canonical NilLang owns the `.nilax` package format (nilLang ADR 0003):
      ZIP with `manifest.json`, contract format versions, default-deny unknown
      fields/capabilities.
- [ ] Alap's gzip-tar `MANIFEST`/`SIGNATURE` bundle is migrated to the canonical
      ZIP format; until then it must be labelled as an Alap-specific artifact,
      not as canonical `.nilax`.
- [ ] A legacy gzip-tar reader exists only as a migration importer with a named
      error after the window.
- [ ] Resolve the naming collision: canonical UI IR documentation also calls
      its JSON round-trip `.nilax`; the package bundle is ZIP. The package
      format and the UI IR serialization must not share an unqualified extension
      in user-facing docs.
- [ ] Signature semantics match `pkg/signing`: one structured representation,
      not an ad-hoc base64 string.

### Runtime / `nilrt` / `nilbus` / `nilhal`

- [ ] Canonical runtime ABI version is declared in built artifacts and checked
      at load time.
- [ ] Alap `runtime/vm` is not presented as `nilrt`; it is the legacy Alap VM.
- [ ] `platform/onuron/nilbus`, `nilhal`, `nilui` either target real Onuron
      services or are explicitly simulation-only in code and docs.
- [ ] No stable C ABI is claimed until a versioned header/contract exists.
- [ ] Device/toolchain tests validate the ABI on real hosts.

---

## 7. Non-goals

This convergence effort does **not**:

- switch the default pipeline in this change;
- delete or rewrite the legacy compiler/VM now;
- implement the UI bridge now;
- add new NilLang syntax, `requires` clauses, or ABI changes;
- change canonical nilLang's grammar, diagnostics, bytecode or package format;
- claim full stdlib, UI, data, platform or device parity;
- migrate store packages or signing keys;
- make the Alap gzip-tar `.nilax` canonical;
- treat a passing Alap test suite as evidence of canonical conformance.

---

## 8. Rollback plan

The changes in this specification are documentation and tests only. They do not
alter compiler or runtime behavior.

- **Now:** revert `docs/CONVERGENCE.md`, `docs/adr/0001-*`, the M4 roadmap edit
  and the added `compiler/canonical` tests. No production path changes.
- **After Phase 1/2:** canonical remains opt-in; unset the flag to return to the
  legacy path. The bridge must have an explicit `--legacy-ui` warning rather
  than an implicit fallback.
- **After Phase 4:** keep the legacy pipeline and an explicit
  `ALAP_LEGACY_FRONTEND=1` path for at least one release. A rollback restores
  the previous default without deleting either pipeline. It is announced in
  release notes and covered by a test.
- **After Phase 5:** rollback is a release revert, not a runtime fallback. The
  conformance corpus and archived release artifacts are the evidence; deleted
  code is not kept as a hidden path.
- **Artifact rollback:** keep the legacy `.nilax` importer until the published
  window ends. Never silently reinterpret a v1 artifact as v2.

A rollback must not turn a capability refusal into a grant, and must not make
canonical rejection execute on the Alap VM.

---

## 9. Evidence index

- Boundary tests: `compiler/canonical/canonical_test.go`.
- Dual-run conformance evidence: `tests/dual_conformance_test.go`.
- Migration inventory: `tests/migration_inventory_test.go`.
- Canonical frontend/wrappers: `compiler/canonical/canonical.go`.
- CLI opt-in: `cmd/nilc/main.go` (`-canonical`, `-legacy`, `-capability`,
  `ALAP_CANONICAL_FRONTEND`, `ALAP_LEGACY_FRONTEND`).
- Project CLI opt-in: `cmd/nil/frontend.go` (`alap run --canonical`,
  `alap check --canonical`, `--frontend=canonical|legacy`, explicit
  `--legacy` warning), covered by `cmd/nil/frontend_test.go`.
- Legacy pipeline: `compiler/{lexer,parser,types,codegen}`, `runtime/vm`.
- Reuse already landed: `web/forms`, `data/db`, `web/router` `ResponseBody`.
- Canonical sources: `../nilLang/compiler/frontend`,
  `../nilLang/compiler/capability`, `../nilLang/pkg/compiler`,
  `../nilLang/pkg/bundle`, `../nilLang/pkg/alap`.
