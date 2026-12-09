# Alap Framework — Platform Adapters

Alap compiles a project to portable **NABC bytecode**, then hands that bytecode
to a platform adapter. Each single-target adapter implements the same shape:

```go
adapter := pkg.New()
err := adapter.GenerateProject(outputDir, bytecode)
```

The CLI selects the adapter via `alap build <platform>`.

| Target | Package | Output |
|--------|---------|--------|
| `onuron` / `nilos` | `platform/onuron` | Onuron `.nilax` bundle + native runtime hooks |
| `android` | `platform/android` | Android Studio / Gradle project with a JNI bridge |
| `ios` | `platform/ios` | iOS Swift / Metal project |
| `linux` | `platform/linux` | AppImage / Flatpak-style desktop bundle |
| `web` | `platform/web` | Web host bundle |

---

## Onuron (`platform/onuron`)

The richest adapter — it drives a live Onuron host and generates a bundle.

```go
a := onuron.New()
_ = a.Init() // grants nothing
_ = a.CreateWindow("My App", 1080, 1920)

// Deny-by-default: grant only what a trusted host/provider approved.
if err := a.GrantCapabilities("notifications", "sensors"); err != nil {
    return err
}
_ = a.SendNotification("Alap", "running")

sensors, err := a.ReadSensorData(1) // *PermissionError if not granted
_ = a.DispatchTouchEvent(120, 340)
frame, _ := a.RenderCurrentFrame()
_ = a.RunApp("build/my-app.nilax")

_ = a.GenerateProject("out/onuron", bytecode)
a.Shutdown()
```

`Init()` never grants ambient authority. Configure a `CapabilityProvider`
(backed by the nilrt permission broker, user consent, or a verified manifest)
with `SetCapabilityProvider`, or call `GrantCapabilities` from trusted host code.
`ParseManifestPermissions` only parses; `ApplyManifestPermissions` requires an
explicit provider and fails closed. `RevokeCapability` records a local deny
override that wins over a permissive provider.

### Canonical `.nilax` bundle bridge

The canonical NilLang bundle is a ZIP containing `manifest.json` and
`bytecode/main.nabc` (owned by `nilLang/pkg/bundle`). `platform/onuron` now
produces and reads that format:

```go
err := onuron.PackageCanonicalNilax("build/app.nilax", bytecode,
    onuron.CanonicalNilaxOptions{
        Name:      "my-app",
        Version:   "1.0.0",
        Targets:   []string{"onuron"},
        BuildTime: fixedTime, // optional: byte-identical reproducible builds
    })

manifest, files, err := onuron.ReadCanonicalNilax("build/app.nilax")
err = onuron.VerifyCanonicalNilax("build/app.nilax")
```

`PackageCanonicalProject` generates the inspectable Onuron project tree and then
packages the same bytecode. `AddFiles` accepts only explicit, clean, slash-
separated bundle paths; no directory is walked implicitly.

The old gzip-tar Ed25519 format remains **import-only**:

```go
manifest, err := onuron.ImportLegacyNilax("old/app.nilax", "new/app.nilax",
    publicKey, onuron.CanonicalNilaxOptions{Name: "my-app"})
```

With a non-nil public key the legacy signature is verified first. Import locates
`bin/main.nabc`, `main.nabc`, or `bytecode/main.nabc`, validates every member
name, and copies only the bytecode plus a new canonical manifest. Legacy scripts,
services, resources, `MANIFEST`, and `SIGNATURE` are not copied. Passing a nil
public key permits an unsigned import and should only be used for already-
trusted input.

`NilRTProvider` is an RPC-backed provider over `nilbus`:

```go
provider := onuron.NewNilRTProvider(onuron.NilRTProviderConfig{
    Client:    busClient,
    AppID:     "org.example.app",
    PackageID: "org.example.app@1.0.0",
    CacheTTL:  30 * time.Second,
})
adapter.SetCapabilityProvider(provider)
```

It validates service/method targets, bounds request/response JSON (8 KiB),
denies on RPC error/malformed/oversized responses, and supports explicit
`Request`/`Grant`/`Revoke` with cache invalidation. The real nilrt service,
user-consent UI, bus-peer authentication and push revocation remain external
integration work; app/package IDs are metadata, not authentication.

### Onuron subpackages

| Package | Responsibility |
|---------|----------------|
| `platform/onuron/nilhal` | Hardware abstraction: sensors, display, touch (evdev), audio (ALSA), power. |
| `platform/onuron/nilui` | Renders an `engine.UITree` to the Onuron surface. |
| `platform/onuron/nilbus` | IPC client to the Onuron message bus. |

---

## Android (`platform/android`)

`GenerateProject` emits a Gradle project containing the generated Kotlin host,
JNI/NDK glue, CMake/NDK configuration, `assets/` (bytecode + resources),
launcher icon and Android manifest. Versions are pinned for AGP 8.7.3 / Gradle
8.9 / NDK 27.0.12077973.

```bash
alap build android
cd build/android && gradle :app:assembleDebug
```

The generated native code includes a clearly labelled **scaffold-only**
`alap_runtime_stub.c` providing the declared `alap_runtime_*` JNI symbols; it
returns empty UI JSON and does **not** execute NABC or render NilLang UI. The
scaffold is validated to compile and package into a debug APK by
`.github/workflows/android.yml`. That workflow also builds the instrumented test
APK and runs an API 35 emulator smoke test asserting the explicit fallback UI
(`Alap Android Scaffold` + build-only-stub status). It does not execute NABC or
prove a real Android runtime. `local.properties` is intentionally not generated;
the toolchain supplies `sdk.dir`.

---

## iOS (`platform/ios`)

`GenerateProject` emits a Swift/Metal view hierarchy, a clearly labelled
scaffold-only Objective-C bridge, embedded bytecode, assets, `Info.plist`, and an
XcodeGen `project.yml` with a shared scheme.

```bash
alap build ios
cd build/ios && xcodegen generate
xcodebuild -project AlapApp.xcodeproj -scheme AlapApp \
  -sdk iphonesimulator -configuration Debug \
  CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO build
```

`.github/workflows/ios.yml` runs XcodeGen and an unsigned simulator build on a
macOS runner. The bridge returns empty UI JSON and does not execute NABC; signing,
provisioning, simulator launch and device runtime tests remain pending.

---

## Linux (`platform/linux`)

`GenerateProject` emits a desktop bundle (AppDir + launcher) suitable for
AppImage/Flatpak-style packaging, targeting Wayland or X11.

```bash
alap build linux
```

---

## Web (`platform/web`)

Emits a web host bundle (`index.html`, `js/runtime.js`, `style.css`,
`manifest.json`) via:

```bash
alap build web   # → build/web/
```

The bytecode is written as `main.nabc`. This build path emits **Alap NABC
bytecode, not WebAssembly**; a browser runtime would need a NABC interpreter to
execute it. Separately, `compiler/canonical.BuildWasm`/`BuildWasmBundle` can
emit canonical NilLang WebAssembly (`app.wasm`, WAT, `nil_runtime.js`,
`index.html`) and was executed in headless Chrome during development. That is an
opt-in canonical path, not what `alap build web` produces today. The server-side
runtime logic lives in `web/*` (see [`WEB.md`](./WEB.md)).

### Browser accessibility adapter

`platform/web` projects the backend-independent `ui/a11y` tree to ARIA HTML and
delivers live-region announcements:

```go
semantic := a11y.Extract(widgetTree)
html := web.RenderAccessibleHTML(semantic)
page := web.RenderAccessiblePage("My App", semantic, nil)
```

`LiveRegionHTML` supplies the polite/assertive regions and `A11yRuntimeJS`
defines `window.AlapA11y.announce(text, politeness)` and
`window.AlapA11y.connect(eventSourceURL)`. Delivery has two modes:

- `web.NewSSESink(events)` implements `a11y.Sink` and emits one `a11y` SSE event
  per announcement; `A11yRuntimeJS().connect("/a11y/events")` receives them.
- `web.BrowserSink(w)` writes escaped inline `AlapA11y.announce(...)` calls for
  server-rendered/streamed pages.

This is real browser ARIA/live-region support, not a direct screen-reader API
binding. Native mobile bridges are separate.

---

## Native embedding

There is no top-level abi package or stable C ABI in this repository.
Generated native projects carry their own glue: e.g. the Android adapter
emits JNI code and a `nilabi.h` header inside the generated project's
`cpp/` directory. Treat that generated scaffold as project-local, not as a
versioned ABI.

`runtime/native` contains a host-side C ABI **subset** runner for Alap NABC v1
(integers/strings/locals/arithmetic/comparisons/jumps/PRINT/HALT). It is
compiled by the Go test with the host C compiler when available and checked
against the Go VM. It does not implement calls, arrays, maps, floats, channels,
UI opcodes, or the Alap stdlib, and it is not a mobile or canonical runtime.

---

## Status

| Adapter | Maturity |
|---------|----------|
| Onuron | Functional prototype (host simulation); deny-by-default capabilities; canonical `.nilax` ZIP output + legacy import-only |
| Android | Scaffold Gradle/NDK APK + instrumented emulator smoke test in CI; native accessibility hooks; runtime is a stub |
| iOS | XcodeGen project + unsigned simulator build in CI; native accessibility hooks; runtime is a stub |
| Linux | Project generator; shell syntax + NABC runner checks; `appimagetool` test is environment-gated |
| Web | Functional (routing/middleware/SSR/sessions); ARIA/live-region a11y adapter; NABC host bundle, canonical Wasm is opt-in |

Hardware backends are represented but **not production-ready**. See the
ecosystem maturity map in `onuron_project/docs/ECOSYSTEM_MATURITY.md`.
