# ADR-0001: Canonical NilLang Is the Language Authority

## Status

**Accepted** — decision.
**Implementation status:** not converged. The legacy Alap compiler and VM remain
the default; canonical NilLang is reachable through `alapc -canonical` and
`ALAP_CANONICAL_FRONTEND=1`. Migration phases and exit criteria live in
[`../CONVERGENCE.md`](../CONVERGENCE.md).

This record is local to `alap-framework`. The ecosystem-wide decision is
`nilLang/docs/adr/0001-canonical-nilang-implementation.md`; compiler/tooling and
package-format ownership are recorded in
`nilLang/docs/adr/0002-compiler-and-cli-ownership.md` and
`nilLang/docs/adr/0003-nilax-package-and-abi-versioning.md`.

## Context

`alap-framework` contains a NilLang compiler, runtime VM, bytecode format and
standard-library bindings of its own. The canonical NilLang implementation also
exists, is more complete, and defines the language.

That duplication is the top architectural risk in this repository:

- a program can be accepted by one pipeline and rejected by the other;
- runtime semantics, diagnostics, capability enforcement and bytecode can
  diverge without a conformance test noticing;
- fixes must be implemented twice or silently abandoned in one implementation;
- `.nilax` packaging and platform adapters are built on the non-canonical
  bytecode format;
- a user running `alapc` without a flag gets the non-canonical implementation,
  which makes it look authoritative.

The repository has already taken a partial step: `compiler/canonical` wraps the
canonical frontend and VM, `alapc -canonical` can check and run canonical source
with explicit capabilities, and nothing falls back silently. It has **not**
switched the default, bridged the legacy UI/component syntax, or removed the
duplicate pipeline.

Doing a risky default switch now would exchange one unverified behavior for
another. The decision below fixes authority and the migration shape without
pretending the migration is complete.

## Decision

**The Go implementation in `nilLang` is the only language authority.**

1. NilLang's lexer, parser, type checker, diagnostics, HIR, MIR, canonical
   bytecode, VM and standard-library semantics define the language. Alap may
   wrap, import or delegate to them; it may not define a competing semantics.
2. Alap's existing frontend and VM are **non-canonical legacy code**. They
   remain the default only until the phased gates in `CONVERGENCE.md` are met.
3. Every execution path must pass the canonical check gate first. If
   `Result.OK` is false, no backend runs. There is no silent fallback from
   canonical to Alap.
4. Alap owns the application framework: UI engine, web/server, forms binding,
   data-pool re-exports, package-manager UX and platform adapters. Alap does not
   own the language, the canonical bytecode format or the canonical package
   format.
5. The legacy UI/component surface (`component ... { build() { ... } }`, with
   `@Component`/`@Entry`/`@State`) is preserved through an **explicit,
   versioned syntax bridge**. The bridge is Alap's compatibility layer; it does
   not add grammar to canonical NilLang. Canonical `component ... { render }`
   is the long-term syntax.
6. Canonical NABC v2 is the target bytecode. Alap NABC v1 shares the `NABC`
   magic but has a different version encoding and layout; it is import-only
   during a deprecation window and is never executed by the canonical VM.
7. Canonical `.nilax` (the nilLang ZIP/`manifest.json` format) is the package
   format. Alap's gzip-tar `MANIFEST`/`SIGNATURE` bundle is a legacy
   Alap-specific artifact until migrated.
8. Capabilities are grants, not defaults. A privileged canonical operation
   without a grant fails with the canonical typed denial. Alap adapters must not
   invent ambient grants.

## Consequences

### Positive

- One answer to "is this valid NilLang?" and one set of diagnostics.
- New language work reaches Alap once, not twice.
- Capability enforcement, error/`Result`/`?` semantics and bytecode become
  shared contracts instead of parallel implementations.
- Alap can spend its effort on UI, web, data and platform value rather than on
  maintaining a second compiler.
- The boundary is testable: canonical rejection cannot silently execute on the
  Alap VM.

### Negative / costs

- The legacy UI/component syntax needs a real bridge; it cannot simply be
  deleted without breaking preserved examples.
- Two bytecode encodings and two `.nilax` layouts must coexist during the
  migration window.
- Tooling (`alap check`, `fmt`, `lsp`, `repl`) must either delegate or be
  explicitly labelled non-canonical.
- Capability and error-model alignment will expose gaps that the legacy pipeline
  currently hides.
- Device and package-format validation still depend on work outside this
  repository.

### Neutral / follow-up

- The default does not change in this ADR's implementation. That is a later,
  release-gated phase.
- `compiler/canonical` remains the only supported way to call canonical NilLang
  from Alap until the default switch.
- The duplicate pipeline stays buildable and tested during the deprecation
  window; "legacy" is a status, not an excuse to let it drift silently.

## Alternatives considered

**Keep both implementations and let users choose.** Rejected. It makes
disagreement the user's problem and gives no tie-breaker. A flag is not a
contract.

**Make Alap's implementation canonical.** Rejected. It is less complete, has a
smaller conformance surface and would invert the ecosystem decision recorded in
nilLang ADR-0001.

**Switch the default immediately.** Rejected for this change. The UI bridge is
missing, canonical bytecode is not emitted by the build path, and platform
adapters consume legacy artifacts. A default switch now would break preserved
examples and remove the rollback path before it is tested.

**Delete the legacy compiler/VM now.** Rejected. It would strand the UI
examples, platform generators and `.nilax` path without a bridge or migration
window. Deletion is a phase-5 gate, not a starting move.

**Translate the legacy UI syntax by adding it to canonical NilLang's grammar.**
Rejected. The canonical grammar is frozen and owned elsewhere. Alap's
compatibility syntax belongs in an Alap bridge that produces canonical input or
IR, with its own tests and deprecation path.

**Treat Alap's gzip-tar `.nilax` as canonical.** Rejected. It is a different
archive layout and signature representation from the published nilLang contract;
calling both canonical would repeat the original mistake at the package layer.

## Reversal condition

This decision is reversed only if the canonical Go implementation can no longer
serve Alap's supported targets, and the ecosystem moves the canonical role with
the conformance corpus able to arbitrate. A faster or more convenient duplicate
is not a reason to reverse it. If the UI bridge proves technically impossible
without changing canonical grammar, the ecosystem decision must be revisited
explicitly; Alap must not quietly fork the language instead.
