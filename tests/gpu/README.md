# Offscreen Vulkan proof (`tests/gpu`)

This directory proves that Alap can drive a **real Vulkan API path** and read
pixels back on the CPU. It is an API proof, not a UI backend.

## What is actually proven

`vulkan_offscreen.c` starts with `//go:build ignore`, a valid C11 comment that
keeps the Go toolchain from treating the file as a cgo source. The test
compiles it directly with `cc`. It performs these real Vulkan calls end to end:

1. `vkCreateInstance` with **no surface, no instance extensions, no layers**
   (fully headless).
2. `vkEnumeratePhysicalDevices` and a graphics+compute queue family selection.
3. `vkCreateDevice` and `vkGetDeviceQueue`.
4. A 64x64 `VK_FORMAT_R8G8B8A8_UNORM` image with
   `VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT | VK_IMAGE_USAGE_TRANSFER_SRC_BIT`,
   device memory allocation, and binding.
5. `vkCreateImageView`, a render pass with `loadOp = CLEAR`,
   `storeOp = STORE`, `initialLayout = UNDEFINED`,
   `finalLayout = TRANSFER_SRC_OPTIMAL`, and `vkCreateFramebuffer`.
6. Command recording with `vkCmdBeginRenderPass`, three solid rectangles via
   `vkCmdClearAttachments` (no shaders), `vkCmdEndRenderPass`, and
   `vkCmdCopyImageToBuffer`.
7. `vkQueueSubmit` + `vkWaitForFences`, host mapping, and pixel validation:
   background equals the clear color and all three rectangles match their
   colors.
8. Deterministic success output:

   ```text
   vulkan-ok bg=102030ff rect=c86432ff size=64x64 format=VK_FORMAT_R8G8B8A8_UNORM ...
   ```

The Go test `vulkan_test.go` compiles the C program, runs it with a 30 second
timeout, and asserts the summary. It also runs a negative case
(`--negative-format`) that requests `VK_FORMAT_ASTC_12x12_SRGB_BLOCK` as a color
attachment. That format cannot support `COLOR_ATTACHMENT_BIT`, so the program
must exit nonzero with `vulkan-error: ... COLOR_ATTACHMENT_BIT ...`.

CI runs the test against **lavapipe** (Mesa's software Vulkan implementation):

```text
VK_ICD_FILENAMES=/usr/share/vulkan/icd.d/lvp_icd.json
go test -v ./tests/gpu/...
```

## What is NOT proven / not implemented

- **No swapchain or window presenter.** There is no `VkSurfaceKHR`,
  `VK_KHR_swapchain`, window system integration, or frame loop.
- **No shaders, pipelines, text, images, fonts, or UI rendering.** Rectangles
  are produced with `vkCmdClearAttachments`, not a graphics pipeline.
- **No Metal backend and no Metal code path.** macOS/Metal is out of scope for
  this proof.
- **Not a full Alap GPU backend.** This is a single offscreen smoke test, not
  the Alap UI renderer, not a compositor, and not a device/queue architecture
  for the framework.
- No hardware or real-GPU claims. Lavapipe is a CPU implementation of Vulkan.
- No validation layers are required or enabled.

## Local run without root

If Vulkan headers are not installed system-wide, extract them without root:

```bash
cd /tmp
apt-get download libvulkan-dev
mkdir -p vkdev
dpkg-deb -x libvulkan-dev_*.deb vkdev
```

The test automatically checks `/tmp/vkdev/usr/include`; alternatively set:

```bash
export ALAP_VULKAN_INCLUDE=/path/to/extracted/usr/include
```

Then, from the repository root:

```bash
GOWORK=off go test -v ./tests/gpu/...
```

The test skips cleanly when `cc`, the Vulkan headers, the loader, or a Vulkan
device is unavailable. Runtime unavailability is reported with exit code 77
from the C probe and becomes a Go skip; actual validation failures are test
failures.
