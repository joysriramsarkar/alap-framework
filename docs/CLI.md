# Alap Framework — CLI Reference

> **Naming:** these binaries are `alap`/`alapc`/`alap-lsp`. The name `nil` belongs
> to the canonical NilLang toolchain (`nilLang` repo); Alap renamed its binaries
> so both toolchains can coexist on one `PATH`.

The toolchain ships three binaries:

| Binary | Purpose |
|--------|---------|
| `alap` | Project management CLI (init, run, build, test, fmt, repl, pm…). |
| `alapc` | Standalone NilLang compiler (`source.nil` → `.nabc`). |
| `alap-lsp` | Language Server Protocol daemon for editors. |

Build them all:

```bash
go build -o bin/alap   ./cmd/nil
go build -o bin/alapc  ./cmd/nilc
go build -o bin/alap-lsp ./cmd/nills
```

---

## `alap` — project CLI

```text
alap init <name>          create a new Alap project
alap run [file]           compile and run (legacy default; --canonical opt-in)
alap build <platform>     build for platform: onuron|android|ios|linux|web
alap check [files...]     type-check .nil files (legacy default; --canonical opt-in)
alap fmt                  format all .nil files
alap test                 run tests
alap repl                 interactive REPL
alap lsp                  run the language server
alap pm <subcommand>      package manager (install, sync, verify, resolve, list, add, remove)
alap add <pkg>            add a dependency
alap clean                clean build artifacts
alap version              print version
alap help                 print usage
```

### `alap init <name>`

Creates a project scaffold:

```text
my-app/
├── alap.yaml           # project manifest
└── src/
    ├── main.nil        # program entry point
    └── App.nil         # declarative UI root component
```

The generated `alap.yaml` declares the entry file, permissions, and per-target
settings:

```yaml
name: my-app
version: 0.1.0
entry: src/main.nil

permissions:
  - storage.read
  - notifications

targets:
  onuron:  { arch: arm64 }
  android: { minSdk: 26, targetSdk: 35 }
  ios:     { minVersion: "16.0" }
  linux:   { display: wayland }

dependencies: {}
```

### `alap run [file]`

Compiles and executes a `.nil` file (defaults to the manifest entry). Prints
program output and, if UI nodes were built, reports the UI tree.

The legacy Alap pipeline remains the default. Canonical NilLang is an explicit
opt-in:

```bash
alap run --canonical file.nil
alap run -canonical file.nil
alap run --frontend=canonical file.nil

# Explicitly grant canonical capabilities (repeatable, order preserved)
alap run --canonical --capability stdout file.nil
alap run --canonical --capability stdout --capability filesystem file.nil

# Explicitly name the current default (warns that it is deprecated)
alap run --legacy file.nil
alap run --frontend=legacy file.nil
```

Flags may appear before or after the file. `--canonical`/`-canonical`,
`--legacy`/`-legacy`, and `--frontend=canonical|legacy` are mutually exclusive.
An unknown flag or an extra positional file is a usage error; there is no
silent fallback to the legacy pipeline.

`alap run --canonical` reads the file and calls `compiler/canonical.Run`. It
executes **top-level statements exactly as written**: unlike the legacy
pipeline, canonical mode does **not** append `main();` automatically. A file
that only defines `fn main` and never calls it will not run its body. Canonical
diagnostics are printed on failure, and the legacy VM is never invoked.

`--capability <name>` mirrors `alapc -capability`: it is repeatable, preserves
order, rejects empty values, and passes the names into
`compiler/canonical.Options.Capabilities`. It requires `--canonical`; combining
it with the legacy pipeline is a usage error rather than a silent no-op.
Without `--capability`, canonical execution stays fail-closed, so a privileged
call such as `print` fails with the canonical capability denial. For example:

```bash
alap run --canonical --capability stdout hello.nil
```

### `alap build <platform>`

Compiles the project and hands the NABC bytecode to the matching platform
adapter's `GenerateProject`:

| Target | Adapter | Output |
|--------|---------|--------|
| `onuron` (alias `nilos`) | `platform/onuron` | Onuron `.nilax` bundle + native runtime |
| `android` | `platform/android` | Gradle/NDK scaffold + JNI bridge; debug APK buildable in CI, native runtime is a stub |
| `ios` | `platform/ios` | iOS Swift / Metal bundle |
| `linux` | `platform/linux` | AppImage / Flatpak desktop bundle |
| `web` | `platform/web` | Web bundle: `build/web/index.html` + `main.nabc` (NABC bytecode, not WebAssembly) |

### `alap check [files...]`

Runs the legacy type checker across the project's `.nil` files and prints
diagnostics. Exits non-zero if any file has a type error; `alap run`,
`alap build`, and `alapc` likewise abort on type errors.

With no selector, existing behavior is unchanged. Canonical NilLang checking is
opt-in:

```bash
alap check --canonical file.nil [more.nil...]
alap check --frontend=canonical src
alap check --canonical --capability stdout file.nil
```

`alap check --canonical` calls `compiler/canonical.CheckFile` for each named
file (or discovers `src/` then the project when no files are named), aggregates
results, and exits non-zero if any file fails. A canonical rejection is
reported with canonical diagnostics and is never retried through the legacy
checker. `--capability` is accepted for parity and is passed to the canonical
checker, but only `run` executes privileged calls. `--legacy`/`-legacy` and
`--frontend=legacy` explicitly select the default and emit a deprecation
warning; `--capability` with legacy is a usage error. `build` still uses the
legacy pipeline; canonical support there is future work.

### `alap fmt`

Runs the canonical formatter (`compiler/formatter`) over `.nil` files.

### `alap test`

Compiles and runs the project's test entry points.

### `alap repl`

Starts the interactive REPL (`runtime/repl`).

### `alap lsp`

Starts the language server (`compiler/lsp`).

### `alap pm` / `alap add`

Manage dependencies through `pkg/manager` (NilPM):

```text
alap pm install
alap pm install --locked [--cache-dir DIR] [--extract] [--install-dir DIR]
alap pm sync [--cache-dir DIR] [--extract] [--install-dir DIR]
alap pm verify [--cache-dir DIR]
alap pm resolve --index <url|file> | --discover <base-url>
                [--token TOKEN | --auth-header "Name: value"]
                [--trust-store FILE] [--signature SIG]
                [--write] [--max-steps N] [pkg@constraint ...]
alap pm list
alap pm add <name> [constraint]
alap pm add --version <constraint> <name>
alap pm remove <name>
alap pm trust init --key-id ID --key-file FILE --out TRUST.JSON [--valid-days N]
alap pm trust show --trust-root TRUST.JSON
alap pm trust verify --trust-root TRUST.JSON [--signer ID ...] [--trust-store FILE]
alap pm trust rotate --trust-root TRUST.JSON --old-key-id ID --old-key-file FILE
                --new-key-id ID --new-key-file FILE --out OUT.JSON [--overlap-days N]
alap pm trust fetch --url URL --expect-fingerprint SHA256HEX --out TRUST.JSON
                [--trust-store FILE] [--signer ID ...]
alap pm trust export-store --trust-root TRUST.JSON --out TRUST-STORE.JSON
```

- `install` keeps the honest lockfile behaviour; entries without a resolved
  artifact remain `unresolved`.
- `install --locked` / `sync` verify `alap.lock`, download resolved artifacts,
  check SHA-256/SRI, atomically cache, and optionally extract.
- `verify` checks the lockfile and cached digests without network access.
- `resolve` loads a local/HTTP registry index, verifies a detached Ed25519
  signature when a trust store/signature is supplied, and runs the bounded
  backtracking solver. It writes the lockfile only with `--write`.
- `resolve --discover <base-url>` performs explicit opt-in discovery at
  `<base-url>/.well-known/nilpm.json`; there is no default public registry.
  Discovery and index requests support bearer tokens or one custom header
  (`--token` / `--auth-header`). Credentials are stripped on cross-origin
  redirects and never forwarded to a cross-origin discovered index.
- `add`/`remove` edit only the dependency block atomically and validate names
  and constraints.
- Artifact downloads are serialized per artifact with a cross-process lock file
  (`<cache>/<name>/<version>.tar.gz.lock`), so concurrent NilPM processes do not
  duplicate a download or race the atomic publish.

#### Local trust roots

`alap pm trust` manages local trust-root files. Distribution is still
out-of-band: `fetch` only accepts a document whose exact SHA-256 fingerprint the
caller supplies (and optionally verifies signatures against a pinned store); it
never promotes a downloaded root automatically. The document is deterministic
JSON whose `formatVersion`, `generatedAt`, and sorted `keys` array are signed as
canonical bytes. Detached signatures reuse NilPM's existing Ed25519
`keyID:base64(signature)` wire format.

- `trust init` writes a root containing one key and its self-signature. The
  private key file is base64 raw Ed25519 (64 bytes) and is never echoed.
- `trust show` prints key IDs, public keys, windows, revocation state, and the
  signature count. It works for expired and revoked roots too.
- `trust verify` requires every named `--signer` to have a valid signature in a
  pinned `--trust-store`. With no `--signer`, it requires every key usable at
  the current time to be present in the pinned store. With no `--trust-store`,
  it performs structural validation only and explicitly reports that
  authenticity was not established; it does not invent a trust anchor.
- `trust rotate` adds the new key with a validity window, keeps the outgoing key
  valid for `--overlap-days` (default 30), and signs the rotated document with
  both old and new keys. Consumers can verify with only the old pinned key
  during the overlap, then switch to the new key.
- `trust fetch` downloads a root over HTTP(S), requires the exact SHA-256 of the
  downloaded bytes to match `--expect-fingerprint`, parses/validates it, and
  optionally verifies signatures against a pinned `--trust-store`. Without a
  store, the fingerprint is the only authenticity anchor; the command says so.
- `trust export-store` emits the existing `TrustStore` JSON shape
  (`{"keys":{"id":"base64PublicKey"}}`) using only currently usable,
  non-revoked keys. `resolve --trust-store` accepts this file.

Trust-root **distribution is still out of band**. NilPM does not provide a
hosted public registry, a trust-root URL, automatic fetch, or automatic trust
promotion. A consumer must obtain the root or a pinned key fingerprint through a
channel they already trust (for example release notes, a signed release tarball,
or an organisation's configuration management). Rotating a root is only as
trustworthy as the out-of-band channel that delivered the original pinned key;
an attacker who controls that channel can distribute a different root.

Package lifecycle hooks are not implemented and are deliberately not executed.
Package code is never executed.

### Self-hosted registry (`nilpmd`)

`cmd/nilpmd` serves the NilPM wire format from a local directory:

```bash
nilpmd -root ./registry \
       -base-url https://registry.example.com \
       -sign-key-id my-key -sign-key-file ./key.b64 \
       -token "$NILPM_TOKEN"
```

Routes: `/.well-known/nilpm.json`, `/index.json`, `/index.json.sig`,
`/artifacts/<name>/<version>.tar.gz`, an optional `/trust-root.json`
(operator-provided file in the registry root), and optional authenticated
`POST /api/v1/publish`. It binds to loopback by default, warns when the index is
unsigned, when `-base-url` is missing, when publish auth is disabled, or when
plain HTTP is used on a non-loopback address. Artifacts are stored opaquely and
never extracted or executed. This is a self-hostable slice, not a hosted public
registry service.

---

## `alapc` — standalone compiler

```text
alapc [flags] [input.nil] [output.nabc]

  -in <file>     Input .nil source file
  -out <file>    Output .nabc bytecode file
  -run           Compile and run immediately
  -check         Type-check only
  -dump          Print AST and bytecode disassembly
  -nabc          Run serialized NABC bytecode (requires -run)
  -canonical     Use canonical NilLang check/run (no Alap extensions)
  -legacy        Explicitly use the deprecated legacy Alap frontend (default)
  -capability c  Grant a canonical capability (repeatable)
```

Examples:

```bash
alapc -check src/main.nil
alapc src/main.nil out/main.nabc
alapc -run src/main.nil
alapc -dump src/main.nil
alapc -nabc -in out/main.nabc -run
alapc -canonical -check src/main.nil
alapc -canonical -run -capability stdout src/main.nil
alapc -canonical -in src/main.nil -out out/main.nabc   # canonical NABC v2
```

The positional form `alapc in.nil out.nabc` is also accepted. `-canonical` is
opt-in; it rejects legacy Alap UI syntax rather than falling back to the Alap
pipeline. `-canonical` supports `-check`, `-run`, and `-out` (canonical NilLang
NABC **v2**, big-endian); `-dump` is refused. The legacy `-out` emits Alap NABC
**v1** (little-endian). The two formats share a magic but are not
interchangeable, and `codegen.Deserialize` rejects anything other than v1.

Legacy remains the default when neither `-canonical` nor `-legacy` is set.
`-canonical` and `-legacy` are mutually exclusive. Selecting legacy explicitly
with `-legacy` or `ALAP_LEGACY_FRONTEND=1` prints a deprecation warning;
`ALAP_CANONICAL_FRONTEND=1` is honored only when neither flag is set.

---

## `alap-lsp` — language server

Runs an LSP server over stdio. It publishes diagnostics and answers requests:

- `textDocument/completion`
- `textDocument/hover`
- `textDocument/definition`
- `textDocument/references`
- `textDocument/rename`
- `textDocument/documentSymbol`

```bash
alap-lsp --version
```

Point your editor's LSP client at `alap-lsp`.
