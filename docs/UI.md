# UI engine, widgets, rendering and accessibility

This guide covers Alap's own declarative UI pipeline:

```text
widget builders / VM UI opcodes
        │
        ▼
engine.WidgetNode tree ──► ui/layout.ComputeLayout ──► bounds on every node
        │                                              │
        ├──► ui/render.RenderHTML                      ├──► ui/render.PaintTree
        │    (escaped static projection)               │    (software raster)
        │                                              │
        └──► ui/a11y.Extract ──► Bridge ──► FocusManager / Dispatcher / Announcer
                                             │
                                             └──► Sink (platform adapter)
```

The engine is backend independent. The software rasteriser and HTML projection
are reference backends. A real **offscreen Vulkan** proof lives in `tests/gpu`:
an API path (instance/device/render pass/clear-attachments/readback) and a
shader-based display-list renderer that consumes `render.BuildDisplayList`
output (vertex/fragment SPIR-V, `vkCreateGraphicsPipelines`, `vkCmdDraw`,
offscreen readback), including a textured TTF/Unicode glyph-atlas text
pipeline (`gofont/goregular`, anti-aliased R8 atlas, per-glyph UV quads,
sampler/descriptor set) and an RGBA image-texture pipeline with shader-side
rounded-rectangle SDF clipping, against lavapipe in CI. A bounded **XCB surface +
swapchain present** proof in `tests/gpu/swapchain`
creates a real XCB window, `VkSurfaceKHR` (`VK_KHR_xcb_surface`), and
`VkSwapchainKHR` (`VK_KHR_swapchain`) and performs one acquire/clear/present; it
does not read back presented window pixels, render UI/text, or act as a full
compositor. OpenType shaping/complex-script text, a general clipping-stack/UI
compositor, and the Metal backend remain future work.

## Widget tree

`engine.WidgetNode` is a typed property bag with children, bounds, and event
handlers. `ui/widgets` provides two layers:

- legacy Alap helpers: `Column`, `Row`, `Text`, `Button`, `TextInput`, `Image`,
  `Card`, `Divider`, `Spacer`, `Switch`;
- canonical NilLang builders: `Page`, `ContentCard`, `ActionButton`, `Input`,
  `NavItem`, `Navigation`, `Table`, `DataGrid`, `Form`, `FormField`,
  `MetricCard`, `Dashboard`, `Modal`, `SplitPane`, `ProductCard`,
  `ProductCardUI`, `NumberInput`, `Badge`, `Tabs`, `TabItem`, `DatePicker`,
  `CartLineItem`, `CartPanel`, `ReceiptPreview`.

Canonical builders use stable, JSON-safe props (`text`, `title`, `value`,
`placeholder`, `variant`, `columns`, `rows`, `items`, `selected`, `ratio`,
`price`, `qty`, `lineTotal`, `subtotal`, `tax`, `total`, `currency`, …) and wire
semantic events (`onClick`, `onChange`, `onSelect`, `onDismiss`, `onAdd`,
`onRemove`, `onCheckout`). Nil handlers are safe.

```go
page := widgets.Page("page", "Store",
    widgets.Navigation("nav", "Store", "nav-home",
        widgets.NavItem("nav-home", "Home", "/", true, nil),
    ),
    widgets.ContentCard("card", "Today",
        widgets.MetricCard("revenue", "Revenue", "BDT 12.50", "+4%"),
        widgets.ActionButton("refresh", "Refresh", "primary", func(args ...interface{}) {}),
    ),
)

layout.ComputeLayout(page, layout.LayoutContext{
    ViewportWidth: 1080, ViewportHeight: 1920, Scale: 1,
})
html := render.RenderHTML(page)
```

### Parity validation

`widgets.CanonicalWidgetTypes()` returns the complete sorted type list.
`widgets.IsCanonicalType(name)` checks membership.
`widgets.ValidateTree(root)` walks the tree cycle-safely and reports:

- unknown widget types,
- duplicate non-empty node IDs,
- missing required props for the widget type.

Use it in tests and before exporting a tree. It validates structure, not visual
correctness.

## Layout

`layout.ComputeLayout(root, LayoutContext{ViewportWidth, ViewportHeight, Scale})`
assigns bounds. Supported containers include `Column`, `Row`, and `Flex` with
wrapping, gaps, `flex-grow`/`flex-shrink`/`flex-basis`, min/max constraints,
justify/align variants, and baseline alignment. Non-flex nodes are leaf
containers and receive their parent rect.

Canonical builders therefore wrap stacked content in a `Column` and set explicit
heights or `flexGrow` for cards and panels. A hidden `Modal` carries
`visible=false`; the painter and accessibility tree skip it, and layout gives it
no reserved height when it is a flex child.

## Rendering

Two reference backends are provided:

- `render.RenderHTML(node)` — safe static projection. Text and attributes are
  escaped; event handlers are not serialised. Existing `Text`, `Button`,
  `TextInput`, `Image`, `Divider`, and `Spacer` nodes have dedicated markup;
  other canonical widgets render as `<div data-alap-type="…">` with their
  children.
- `render.PaintTree(renderer, node, opts)` — walks a laid-out tree and issues
  `DrawRect`/`DrawText`/`DrawImagePlaceholder` calls. It handles page/card
  surfaces, buttons, text inputs, images, dividers, badges, alignment, invisible
  nodes, zero bounds, and cycles. Callers own the frame lifecycle:
- `render.BuildDisplayList(node, opts)` — the software-to-display-list adapter:
  it records the same tree walk as canonical NilLang `nilui/render` commands
  (rect/text), and `render.RenderDisplayList` executes them on a deterministic
  software surface. The offscreen Vulkan proof (`tests/gpu`) consumes both rect
  and text commands through real shader pipelines (flat quads, an
  anti-aliased TTF glyph atlas, and an RGBA image texture); this is **not** a
  Vulkan/Metal UI backend.

```go
r := render.NewSoftwareRenderer()
if err := r.BeginFrame(1080, 1920); err != nil { return err }
if err := render.PaintTree(r, page, render.PaintOptions{}); err != nil { return err }
frame, err := r.EndFrame()

dl, err := render.BuildDisplayList(page, render.DisplayListOptions{})
surface := render.RenderDisplayList(dl, 1080, 1920)
```

`frame.Image` is an `*image.RGBA`; tests compare deterministic PNG bytes.

## Accessibility

`a11y.Extract(widgetTree)` produces a semantic tree with roles, labels,
descriptions, values, checked/selected/disabled state, focusability, tab order,
and live-region politeness. `a11y.Validate` reports common defects, and
`a11y.RenderText` is a deterministic escaped dump.

The event loop is split into backend-independent pieces:

- `FocusManager` implements deterministic sequential focus (explicit focus
  order, positive tab index, then document order; disabled/hidden/non-focusable
  nodes are skipped).
- `Dispatcher` routes `ActionActivate`, `ActionFocus`, `ActionSetValue`,
  `ActionToggle`, `ActionIncrement`/`Decrement`, `ActionDismiss`, and
  `ActionScroll` to node or role handlers.
- `Announcer` is a bounded, priority-aware live-region queue.
- `Bridge` composes all three and maps `KeyEvent` values: Tab/Shift+Tab,
  Home/End, arrows, Enter/Space, Escape, and Backspace on text-entry roles.
  Arrow keys first adjust slider/range/spinbutton roles, then fall back to focus
  movement.
- Announcements are delivered through a `Sink`; `Bridge.Flush` delivers in
  bounded batches (64), assertive first, and re-queues the failed batch on error.

```go
bridge := a11y.NewBridge(a11y.Extract(page), mySink,
    a11y.WithBridgeWrap(true),
)

result := bridge.HandleKey(a11y.KeyEvent{Key: a11y.KeyTab})
if result.Focused != "" {
    moveNativeFocusRing(result.Focused)
}
_, _ = bridge.Flush(ctx)
```

A real platform screen reader still needs a native adapter that implements
`Sink`, translates native key/focus events into `a11y.KeyEvent`, and moves the
native focus ring. The browser adapter ships in `platform/web`:
`RenderAccessibleHTML`/`RenderAccessiblePage` emit ARIA HTML and live regions,
`SSESink` streams announcements to `window.AlapA11y.connect`, and `BrowserSink`
writes inline announcements. Generated Android/iOS scaffolds contain native
announcement helpers (`AlapAccessibility`) that the host app can call; they are
scaffold hooks, not a full runtime screen-reader bridge.

## Source-level UI bridge (slice 3)

`compiler/uibridge` translates a documented legacy surface — multiple
`component` declarations, `@State` fields, `prop`/`@Prop` inputs, one `build()`
tree per component from `Column`/`Row`/`Text`/`Button`/`Spacer`/`Divider`/
`Image`/`Card`/`ScrollView`, safe modifiers including `borderRadius`, `onClick`
handlers, structs, top-level functions in the subset, and UI-only imports that
are dropped with a warning — into canonical NilLang source. Stateless components
become functions whose props are parameters; stateful components keep
`component/state/render/on`. Child component use becomes a positional call
expression. The translated source is only accepted after
`canonical.CheckSource` passes. Unsupported constructs (`@Entry` without opt-in,
props combined with state, lifecycle/methods, loops, named arguments, non-UI
imports, complex expressions, other widgets) return named `UI_BRIDGE_*`
diagnostics instead of being dropped.

The shipped social source translates and passes canonical `CheckSource` with a
lowered program; end-to-end social rendering is **not** claimed. Function-lowered
components keep their event bodies as named top-level helper functions but the
bridge does not wire runtime event dispatch for them, and canonical renderers may
ignore layout-only hash keys such as `ScrollView` and `borderRadius`.
This is not full POS/social-app convergence.

## Reference POS app

`examples/pos/engine` is a complete reference application on this pipeline:

- integer-minor-unit catalog, search, category tabs, cart, 5% tax, receipt;
- `Build`/`BuildWithState` compose canonical widgets;
- `Render` returns the laid-out tree and escaped HTML;
- `RenderSoftware` returns a deterministic `render.Frame`;
- tests cover parity validation, HTML escaping, cart reducers, event handlers,
  layout bounds, and byte-identical raster output.

It is separate from the legacy Nil-source `examples/pos` VM path. Neither app
claims a native/GPU backend.
