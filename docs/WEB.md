# Alap Framework — Modern Web + NilLang

Alap's `web/*` packages provide a backwards-compatible `(value, error)` handler
API with explicit HTTP responses, canonical NilLang `ResponseBody`, middleware,
routing, forms, SSR, SSE, real RFC 6455 WebSocket, TLS and graceful shutdown.
The canonical NilLang implementation remains in `../nilLang`; Alap reuses
canonical NilLang packages where they are shared instead of defining competing
semantics.

```go
srv := server.New("UserService")

srv.Router.GET("/users/{id:int}", func(ctx *router.Context) (interface{}, error) {
    return map[string]string{"id": ctx.Param("id")}, nil
})
srv.Router.POST("/users", createUser)
srv.Router.PUT("/users/{id}", updateUser)
srv.Router.PATCH("/users/{id}", patchUser)
srv.Router.DELETE("/users/{id}", deleteUser)
srv.Router.OPTIONS("/users", optionsUser)
srv.Router.HEAD("/health", healthUser)
srv.Router.AddRoute("GET", "/custom", customUser)
```

Router matching supports static segments, `:id`, `{id}`, `{id:int}`,
`{id:uuid}`, wildcard `*filepath`, route groups, `HEAD → GET`, automatic
`OPTIONS`, `404`, `405 + Allow`, trailing-slash normalization and route
introspection. `Router.Any` registers standard methods. Unknown constraints
remain match-all; use validation in the handler when stricter checking is
required. Both `/users/` and `/users` match the same route.

## Context

```go
ctx.Param("id")
ctx.ParamInt("id")
ctx.Query["name"]
ctx.QueryAll("tag")
ctx.QueryInt("page", 1)
ctx.QueryBool("published", false)
ctx.FormValue("name")
ctx.FormValues("tag")
ctx.CookieOrDefault("theme", "light")
ctx.Header("Authorization")
ctx.RawBody
ctx.Body                 // JSON, form, or raw string when possible
ctx.BindJSON(&input)
ctx.BindForm(&input)
ctx.SetHeader("X-Trace", id)
ctx.SetStatus(http.StatusCreated)
ctx.SetCookie(&http.Cookie{Name: "session", Value: id, HttpOnly: true})
ctx.SetSimpleCookie("name", "value")
ctx.ClearCookie("session")
ctx.AbortWithStatus(403, "forbidden")
```

Multipart requests populate `ctx.Files` with `*multipart.FileHeader`. Form and
JSON body parsing happens before dispatch. `RawBody` preserves request bytes.
The server's `MaxBodySize` defaults to 32 MiB; `MaxBodySize = -1` disables it.
`Content-Type`, cookies, query multi-values, remote address, scheme and host are
available to handlers.

## Explicit responses

Ordinary return values are JSON. Explicit `router.Response` values control raw
content, HTML, text, JSON, status, headers, cookies, file, download, stream,
content type and disposition:

```go
router.Text("hello")
router.TextStatus(201, "created")
router.HTML("<h1>Hello</h1>")
router.HTMLStatus(201, "<h1>Created</h1>")
router.JSON(map[string]any{"ok": true})
router.JSONStatus(201, value)
router.NoContent()
router.Redirect("/login")                  // 303; optional explicit status
router.Bytes(200, payload, "image/png")
router.Stream(reader, "application/pdf")
router.File("report.pdf")
router.Download("report.pdf", "NilLang Report.pdf")
router.Attachment(payload, "report.txt", "text/plain")
router.NewResponse(201, payload, "application/octet-stream")
```

Every explicit response has `SetHeader`, `SetStatus`, `SetContentType`,
`AddCookie`. Returning `nil` produces `204 No Content` (or a context-selected
status); returning an empty explicit response produces an empty body with its
selected status. `HEAD` returns headers/length where available but no body.

Canonical NilLang `router.ResponseBody` is supported. `web/server` also provides
`HTMLResponse`, `JSONResponse`, `TextResponse`, `CSSResponse`, `JSResponse`.
Use `ctx.SetStatus` for ordinary JSON/value responses or explicit response
status for `router.Response`.

Handler errors may implement `router.HTTPError`, use constructors
(`BadRequest`, `Unauthorized`, `Forbidden`, `NotFound`, `Conflict`,
`UnprocessableEntity`, `TooManyRequests`, `InternalServerError`,
`NewHTTPError`, `WrapHTTPError`), or use legacy `404 ...`, `401 ...`, `403 ...`,
`429 ...`, `500 ...` prefixes. `router.StatusFromError` maps status. Error
responses are JSON `{"error":"..."}`. `Recovery`, `RequestID`, and security
headers are installed by `server.New`.

## Middleware

```go
r.Use(middleware.Recovery())
r.Use(middleware.RequestID())
r.Use(middleware.SecurityHeaders())
r.Use(middleware.Logging(logger))
r.Use(middleware.CORS(middleware.CORSConfig{
    AllowOrigins:     []string{"https://example.com", "https://*.example.org"},
    AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
    AllowHeaders:     []string{"Content-Type", "Authorization", "X-CSRF-Token"},
    ExposeHeaders:    []string{"X-Request-ID"},
    AllowCredentials: true,
    MaxAge:           600,
}))
r.Use(middleware.RateLimit(100))                         // per key per minute
r.Use(middleware.RateLimitWithWindow(20, time.Minute, keyFunc))
r.Use(middleware.RateLimitWithLimiter(limiter, keyFunc))
r.Use(middleware.RateLimitWithTrustedProxies(100, []string{"10.0.0.0/8", "2001:db8::/32"}))
r.Use(middleware.RateLimitWithConfig(middleware.RateLimitConfig{
    Requests:       100,
    Window:         time.Minute,
    TrustedProxies: []string{"10.0.0.0/8"},
}))
r.Use(middleware.BasicAuth("user", "password"))
r.Use(middleware.BearerAuth(validateToken))
r.Use(middleware.CSRF("csrf_token", "X-CSRF-Token"))
r.Use(middleware.CacheControl("public, max-age=300"))
r.Use(middleware.NoCache())
```

**CORS** reflects only allowed origins, supports exact/wildcard subdomains,
`*`, credentials (without emitting `*` for credentialed requests), preflight
method/header checks, `Vary`, exposed headers, max age and custom origin
checks. `*` is appropriate only when credentials are disabled. **CSRF** uses
double-submit tokens; production deployments should additionally verify trusted
origins. **Rate limiting** uses a mutex-protected sliding window per key, emits
`Retry-After`, supports reset/cleanup, rejects non-positive limits and does not
block on slow clients. By default the key is the direct peer address; forwarded
headers are ignored unless the peer is covered by an explicit trusted-proxy
configuration. Use `NewTrustedProxies([]string{...})` to validate CIDRs at
startup, then `RateLimitWithConfig`, `RateLimitWithTrustedProxies`, or
`RateLimitWithWindowAndTrustedProxies`. `ClientIP` walks `X-Forwarded-For` from
right to left, skips trusted proxies, and falls back to the peer for malformed
chains. `X-Forwarded-For` is never authentication.
**Basic/Bearer** uses constant-time comparison for credentials where applicable.

## Sessions

`web/session` is a concurrency-safe, in-memory server-side session store. It is
intentionally not shared between processes and does not survive restart.

```go
store := session.NewStore(session.Config{
    CookieName:  "sid",
    Secure:      true,
    SameSite:    http.SameSiteStrictMode,
    TTL:         24 * time.Hour,
    IdleTimeout: 30 * time.Minute,
    MaxSessions: 10000,
})

id, err := store.Create()
http.SetCookie(w, store.Cookie(id))

snapshot, ok := store.Get(id)
if ok { _ = store.Set(id, "user", "joy") }

newID, err := store.Rotate(id)   // fixation-safe rotation
_ = newID
store.Delete(id)
store.Cleanup()                  // call periodically; no background goroutine
```

Sessions use 256-bit random IDs from `crypto/rand`, absolute TTL and sliding
idle timeout, LRU eviction at `MaxSessions`, and fixation-safe rotation that
preserves data. `Get` returns a snapshot; mutating its map does not mutate the
store. Nested reference values (maps/pointers/slices) are still shared. Cookie
defaults are `HttpOnly`, `Path=/`, and `SameSite=Lax`; set `Secure` in
production. There is no distributed store, background cleanup, or built-in
authentication/authorization policy.

Security headers include `nosniff`, frame denial, referrer policy, CSP, HSTS,
permissions policy, cross-origin policies, and `X-Content-Type-Options`. They
are defaults, not a substitute for application-specific CSP/CORS policy.
HSTS is sent even for local HTTP by compatibility; browsers ignore it there.

## Static files

```go
srv.Static("/assets", "public")
```

GET `/assets/hello.txt` serves `public/hello.txt`. Files are streamed. Missing
files return `404`; lexical `..`, absolute-path escape, symlink escape, and
directory listing are rejected. Register static routes after application routes
when they share a prefix. The caller must keep `root` appropriately permissioned.

## Server-sent events

```go
srv.SSE("/events", func(ctx context.Context, emit func(sse.Event) error) error {
    ticker := time.NewTicker(time.Second); defer ticker.Stop()
    n := 0
    for { select { case <-ticker.C: n++; if err := emit(sse.Event{ID: fmt.Sprint(n), Name: "tick", Data: n, Retry: 3000}); err != nil { return err }; case <-ctx.Done(): return ctx.Err() } }
})
```

`sse.Event` supports `ID`, `Name`, `Data`, `Retry`, `Comment`; `Data` is JSON.
`Stream.Emit`, `EmitEvent`, `EmitText`, `Comment`, `Retry`, `Flush` are
available for a `net/http.ResponseWriter`. `Stream.EmitWithTimeout` applies a
per-event write deadline. `sse.Handler` streams from a channel;
`sse.HandlerWithTimeout` stops on a slow event; `sse.HandlerWithDrop` drops
events that miss a per-event timeout; `sse.Producer` runs per request. Slow
consumers otherwise apply normal network backpressure. Multi-line text is emitted correctly;
event names/IDs reject injection. Content type is `text/event-stream; charset=utf-8`;
cache transforms are disabled; output is flushed. Cancellation is request
context cancellation. SSE responses are not JSON-wrapped by `web/server`.
Producers control protocol fields; malformed `Data` returns an error before any
`data` line for that event.

## Realtime WebSocket (RFC 6455)

```go
srv.WebSocket("/ws", func(conn *websocket.Conn) {
    for { messageType, payload, err := conn.ReadMessage(); if err != nil { return }; if err := conn.WriteMessage(messageType, payload); err != nil { return } }
})
```

`websocket.Upgrade(w, req, websocket.Options{...})` can be used in any
`net/http` handler. Options include `CheckOrigin`, `Subprotocols`,
`MaxMessageSize`, `ResponseHeader`. The default checks same host when `Origin`
is present; `CheckOrigin` can implement allowlists. Handshake verification
includes GET, `Upgrade`, `Connection`, version 13, key, origin and subprotocol.
A 101 `Sec-WebSocket-Accept` response is generated using SHA-1 + the RFC GUID.

Features include **text**, **binary**, **fragmentation**, **ping → pong**,
`Ping`, `Pong`, `WriteText`, `WriteBinary`, `WriteJSON`, `ReadJSON`,
`Close`, `CloseWithMessage`, `RemoteAddr`, `LocalAddr`, `Subprotocol`,
`SetReadLimit`, `WriteMessageWithTimeout`, safe concurrent writes, short-write
handling, control-frame checks, masked client frames, close frames, message size
limits and UTF-8 validation. `io.EOF` means peer/local close. The server responds
to ping while reading. `StartKeepAlive(interval, timeout)` sends periodic ping
and checks pong; `StartReadPump(buffer)` uses one reader and applies backpressure
for concurrent consumers; `StartReadPumpDrop(buffer)` drops newest messages for
slow consumers. `PerMessageDeflate` negotiates RFC 7692 with
`server_no_context_takeover` + `client_no_context_takeover`, independent DEFLATE
messages, compressed fragmented payloads, size checks after inflation, and RSV1.
`Manager.BroadcastBlocking` / `BroadcastRoomBlocking` preserve delivery;
ordinary `Broadcast` drops slow clients. Direct concurrent `ReadMessage` calls
remain unsupported; use a read pump. `WriteMessageWithTimeout` applies write
deadlines while sharing `writeMu`. Clients must mask frames; server frames are
unmasked.

`websocket.Manager` adds concurrency-safe `Register`, idempotent `Unregister`,
`Broadcast`, `BroadcastRoom`, `RoomBroadcast`, `JoinRoom`, `LeaveRoom`,
`RoomCount`, `ClientCount`. Slow clients drop rather than block. `Send` is
closed on unregister; consumers should stop on closed channels. The channel
manager does not replace `Conn`; it is a room/broadcast fan-out helper.
`srv.WebSocket` closes the connection after the synchronous handler returns;
for a long-lived read/write pump that returns after handoff, register
`websocket.Upgrade` directly with `Router.GET` and return `router.Hijacked()`.

## Server-side rendering

```go
renderer := ssr.New("My App")
renderer.Lang = "bn"
renderer.Head = `<meta name="description" content="...">`
renderer.CSS = `.container { ... }`
page, err := renderer.RenderPageE(componentHTML, map[string]any{"user": "Sarkar"})
```

`RenderPage` preserves compatibility; `RenderPageE` returns hydration JSON
serialization errors. Title/lang are escaped; hydration JSON cannot terminate
`<script id="__NILANG_STATE__" type="application/json">`; JS line separators
and HTML-sensitive bytes are escaped. `window.__NILANG_INITIAL_STATE__` receives hydration state; the inert payload
is in `#__NILANG_STATE__`. Content passed to `RenderPage`
is trusted HTML; use `ssr.Escape`, `ssr.RenderText`, or component-level escaping
for untrusted fragments. `RenderComponent` invokes `Component.RenderHTML`.

## HTTPS, TLS and shutdown

```go
err := srv.Listen(":4324")
err = srv.ListenTLS(":443", "cert.pem", "key.pem")
err = srv.ListenTLSWithConfig(":443", tlsConfig, "cert.pem", "key.pem")
err = srv.ListenTLSWithConfig(":443", tlsConfigWithCertificates, "", "")

listener, _ := net.Listen("tcp", ":443")
err = srv.Serve(listener)
err = srv.ServeTLS(listener, "cert.pem", "key.pem")
err = srv.ServeTLSWithConfig(listener, tlsConfig, "cert.pem", "key.pem")
```

Certificate files are PEM. `tls.Config` supports certificate rotation,
`Certificates`, client CA verification, `ClientAuth`, `MinVersion`, ALPN and
other Go TLS policy. For ACME or custom termination, mount `srv` as an
`http.Handler`, or run TLS termination in a reverse proxy and call `srv.Serve`.
Custom `net.Listener` and `http.Server` deployments remain available;
`srv.HTTPServer()` exposes the active server. `srv.Shutdown(ctx)` gracefully
stops accepting connections and waits for in-flight requests; `srv.Close()`
force-closes. Hijacked WebSocket connections require application-level draining.
Default read-header/read/idle timeouts and header limits are enabled. SSE may
require disabling write timeouts in an external `http.Server`.

```go
shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second); defer cancel(); _ = srv.Shutdown(shutdownCtx)
```

## Compression, caching and NilLang shared services

```go
srv.Compression = true
```

In-memory compressible `text/*`, JSON, JavaScript, XML and SVG responses are
gzip-compressed when clients advertise `gzip`, response is at least 512 bytes,
no `Content-Encoding` is set and `no-transform` is absent. `Vary:
Accept-Encoding`, `Content-Length`, `q=0`, HEAD and `204/304` are respected.
Already compressed content, `text/event-stream`, files and streams are not
rewrapped. Mount `Compression`-style middleware at a reverse proxy for streaming
compression or richer `Vary` policy. Cache middleware sets `Cache-Control`;
application handlers can set `ETag`, `Last-Modified`, `Cache-Control`, `Vary`.
Conditional request evaluation is left to `http.ServeFile` for files and to
application handlers/proxies for generated responses.

Canonical NilLang alignment:

- `compiler/canonical` aliases and wraps `nilLang/compiler/frontend` `Check`,
  `ParseAndCheck`, `Result`, `Options`, `ModuleResolver`, diagnostics; it does
  **not** silently replace Alap's legacy `alap` pipeline. Migration remains
  tracked in `docs/ROADMAP.md` M4.
- `web/forms` aliases canonical NilLang `FormSchema`, `FieldDef`, `Rule`,
  validation rule constants and `ValidationResult`.
- `data/db` aliases canonical NilLang `RealDBPool`, `RealTx`, `DriverType`;
  `OpenSQLite`, `OpenPostgres`, `Ping`, `Close`, `Transaction`,
  `TransactionWithRetry`. SQLite `:memory:` and rollback are tested; PostgreSQL
  wiring uses canonical pgx/stdlib but requires a live PostgreSQL server for
  integration testing. `data/orm` remains available for query building.
- `router.ResponseBody` matches canonical NilLang response `ContentType` +
  `Bytes`. `router.Response` adds explicit HTTP fields.
- SSR hydration uses NilLang names `__NILANG_STATE__` /
  `__NILANG_INITIAL_STATE__`.

## Scope and verification

`go test ./...`, `go test -race ./...`, and `go vet ./...` cover router,
middleware, sessions, server, SSE, SSR, keyed UI, TLS, multipart, WebSocket
protocol/stress and SQLite transactions in this repository. Router fuzz targets
(`FuzzMatchNeverPanics`, `FuzzDispatchNeverPanics`) and WebSocket manager/read
stress tests are included. Real Android/iOS/Linux/Onuron SDK/device builds, live
PostgreSQL, production load/soak, browser rendering and Wasm are separate gates.
Not every conceivable framework extension is implemented; platform-specific and
canonical compiler migration limitations are documented rather than presented as
completed.
