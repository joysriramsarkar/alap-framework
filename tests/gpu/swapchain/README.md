# Vulkan XCB surface + swapchain present proof (`tests/gpu/swapchain`)

This is a bounded, real **window-system** Vulkan proof. It is deliberately
separate from the offscreen renderer proofs in `tests/gpu`. It creates a real
XCB window, a real `VkSurfaceKHR` through `VK_KHR_xcb_surface`, a real
`VkSwapchainKHR` through `VK_KHR_swapchain`, clears one acquired image, presents
it, and waits for the present queue.

It is **not** a UI/text renderer, not a full compositor, and not a hardware-GPU
claim.

## What is proven

`vulkan_swapchain.c` performs these real calls end to end:

1. `xcb_connect` to `DISPLAY`, `xcb_create_window` at 320x240,
   `xcb_map_window`, `xcb_flush`, and an `xcb_get_geometry` round-trip so the
   window exists and is mapped before Vulkan uses it.
2. `vkCreateInstance` with `VK_KHR_surface` + `VK_KHR_xcb_surface`.
3. `vkCreateXcbSurfaceKHR` for the real XCB window.
4. `vkEnumeratePhysicalDevices` + `vkGetPhysicalDeviceXcbPresentationSupportKHR`
   to select a graphics/present queue family; one family supporting both is
   preferred, with a separate-family fallback.
5. `vkCreateDevice` with `VK_KHR_swapchain`, then `vkGetDeviceQueue`.
6. `vkGetPhysicalDeviceSurfaceCapabilitiesKHR`,
   `vkGetPhysicalDeviceSurfaceFormatsKHR`, and
   `vkGetPhysicalDeviceSurfacePresentModesKHR`; FIFO is preferred when
   advertised.
7. `vkCreateSwapchainKHR` with `minImageCount >= 2` (clamped to surface
   limits), `vkGetSwapchainImagesKHR` (at least 2 required),
   `vkCreateImageView` per image, a render pass whose attachment is cleared,
   and `vkCreateFramebuffer` per image.
8. One frame: `vkAcquireNextImageKHR`, record
   `vkCmdBeginRenderPass` (clear) + `vkCmdEndRenderPass`, `vkQueueSubmit` with
   wait/signal semaphores, `vkWaitForFences`, `vkQueuePresentKHR`, and
   `vkQueueWaitIdle` on the present queue.
9. Destruction of every created Vulkan object and `xcb_destroy_window` /
   `xcb_disconnect`.
10. A deterministic success line on stdout:

    ```text
    vulkan-swapchain-ok size=320x240 format=VK_FORMAT_B8G8R8A8_UNORM present_mode=VK_PRESENT_MODE_FIFO_KHR images=4 queue_family=0
    ```

Exit codes: `0` success, `1` real failure (diagnostic prefixed with
`vulkan-error:`), `77` environment unavailable (diagnostic prefixed with
`vulkan-skip:`).

## What is NOT proven

- **No text/UI/widget/display-list rendering and no shaders.** The only GPU
  work is a render-pass clear.
- **Not a full window presenter or compositor.** There is no resize,
  out-of-date-swapchain recreation, minimize/restore, multi-frame loop, input
  handling, or frame pacing beyond one acquire/present.
- **No pixel readback from the presented window.** The probe does **not** call
  `xcb_get_image`/`XGetImage`, does not map swapchain memory to the host, and
  does not assert that the compositor/X server displayed the clear color. It
  proves that a real surface/swapchain was created and that acquire, submit,
  present, and present-queue drain returned no Vulkan error. Displayed-pixel
  verification is **not implemented**.
- **No hardware-GPU claim.** CI uses lavapipe (Mesa's CPU Vulkan
  implementation) under Xvfb. A local run on a real X server does not imply
  hardware acceleration.
- No validation layers are enabled or required.
- **`VK_EXT_headless_surface` is not used.** This is intentionally a real XCB
  window path, not a headless substitute labelled as a window presenter.
- No guarantee of vsync beyond requesting `VK_PRESENT_MODE_FIFO_KHR` when the
  surface advertises it.

## Negative path

`--negative-extension` requests a deliberately nonexistent instance extension,
`VK_KHR_alap_nonexistent_surface`. `vkCreateInstance` must fail with
`VK_ERROR_EXTENSION_NOT_PRESENT`, and the probe exits nonzero with a clear
`vulkan-error:` diagnostic. The Go test asserts the exit status, the
`vulkan-error:` prefix, the Vulkan result name, and the extension name.

## Go test (`vulkan_swapchain_test.go`)

The test:

- skips cleanly if `cc`, the Vulkan headers, the Vulkan loader, the XCB
  headers, the XCB library, or `DISPLAY` is unavailable;
- compiles the probe with `cc -O2 -std=c11` (plus `-I` flags) and links it
  with `-lxcb` (falling back to `-l:libxcb.so.1`) and the Vulkan loader
  (`-lvulkan`, falling back to `-l:libvulkan.so.1`);
- runs it with 30 second build/run timeouts;
- honors `ALAP_VULKAN_INCLUDE`, `ALAP_XCB_INCLUDE`, `VK_ICD_FILENAMES`, and
  `VK_DRIVER_FILES`, preferring lavapipe when no ICD is already configured;
- asserts exit `0`, the summary shape, and `images >= 2`; skips on exit `77`;
- rejects a nonzero/positive negative path without `vulkan-error:`.

## Local run without root

Vulkan headers (and XCB headers if absent) can be extracted without root:

```bash
cd /tmp
apt-get download libvulkan-dev
mkdir -p vkdev
dpkg-deb -x libvulkan-dev_*.deb vkdev

# only if /usr/include/xcb is missing:
apt-get download libxcb1-dev
mkdir -p xcbdev
dpkg-deb -x libxcb1-dev_*.deb xcbdev
```

Then from the repository root:

```bash
export ALAP_VULKAN_INCLUDE=/tmp/vkdev/usr/include
# export ALAP_XCB_INCLUDE=/tmp/xcbdev/usr/include
GOWORK=off go test -v ./tests/gpu/swapchain/...
```

Use the existing `DISPLAY` (for example `DISPLAY=:0`), or run under Xvfb:

```bash
xvfb-run -a go test -v ./tests/gpu/swapchain/...
```

The loader may only provide `libvulkan.so.1` (no `libvulkan.so` symlink); the
test tries `-lvulkan` first and then `-l:libvulkan.so.1`.

## CI

`.github/workflows/gpu-swapchain.yml` runs on Ubuntu, installs `libvulkan-dev`,
`mesa-vulkan-drivers`, `vulkan-tools`, `libxcb1-dev`, `libxcb-icccm4-dev`,
`xvfb`, `x11-xkb-utils`, and `xauth`, then runs:

```bash
VK_ICD_FILENAMES=/usr/share/vulkan/icd.d/lvp_icd.json \
VK_DRIVER_FILES=/usr/share/vulkan/icd.d/lvp_icd.json \
xvfb-run -a go test -v ./tests/gpu/swapchain/...
```

No secrets are used and the workflow makes no hardware-GPU claim.
