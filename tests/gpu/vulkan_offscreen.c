//go:build ignore

/*
 * Offscreen Vulkan proof for Alap.
 *
 * This is deliberately a headless, window-system-free Vulkan path:
 *   instance -> physical device -> device/queue -> offscreen image ->
 *   render pass (loadOp CLEAR) -> vkCmdClearAttachments -> copy to buffer ->
 *   host readback -> pixel validation.
 *
 * It proves that Alap can drive real Vulkan API calls and read back the
 * resulting pixels. It is NOT a window/swapchain presenter and not a full
 * GPU backend.
 *
 * Build:
 *   cc -O2 -std=c11 -o vulkan_offscreen vulkan_offscreen.c -lvulkan
 *   (or link with -l:libvulkan.so.1 when only the runtime loader is installed)
 *
 * Run:
 *   ./vulkan_offscreen
 *   ./vulkan_offscreen --negative-format   # unsupported setup, exits nonzero
 *
 * Exit codes:
 *   0  success, deterministic "vulkan-ok ..." summary on stdout
 *   1  Vulkan error or validation failure
 *   77 environment unavailable (no ICD/device/queue); used by the Go test to skip
 */

#include <vulkan/vulkan.h>

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define IMG_W 64
#define IMG_H 64

#define EXIT_SKIP 77

/* Values chosen as k/255 so one-byte UNORM readback is deterministic. */
#define CLEAR_R 16
#define CLEAR_G 32
#define CLEAR_B 48
#define RECT_A_R 200
#define RECT_A_G 100
#define RECT_A_B 50
#define RECT_B_R 50
#define RECT_B_G 200
#define RECT_B_B 100
#define RECT_C_R 240
#define RECT_C_G 240
#define RECT_C_B 16

typedef struct {
    VkInstance instance;
    VkPhysicalDevice physical_device;
    VkDevice device;
    VkQueue queue;
    uint32_t queue_family;
    VkCommandPool command_pool;
    VkCommandBuffer command_buffer;
    VkImage image;
    VkDeviceMemory image_memory;
    VkImageView image_view;
    VkRenderPass render_pass;
    VkFramebuffer framebuffer;
    VkBuffer readback_buffer;
    VkDeviceMemory readback_memory;
    void *mapped;
    VkFence fence;
} Context;

static int find_memory_type(VkPhysicalDevice pd, uint32_t type_bits,
                            VkMemoryPropertyFlags required,
                            VkMemoryPropertyFlags optional,
                            uint32_t *out_index)
{
    VkPhysicalDeviceMemoryProperties props;
    uint32_t i;

    vkGetPhysicalDeviceMemoryProperties(pd, &props);
    for (i = 0; i < props.memoryTypeCount; i++) {
        if ((type_bits & (1u << i)) == 0) {
            continue;
        }
        if ((props.memoryTypes[i].propertyFlags & required) == required &&
            (props.memoryTypes[i].propertyFlags & optional) == optional) {
            *out_index = i;
            return 1;
        }
    }

    /* Relax optional bits before giving up. */
    if (optional != 0) {
        return find_memory_type(pd, type_bits, required, 0, out_index);
    }
    return 0;
}

static void set_clear_color(VkClearValue *value, unsigned r, unsigned g,
                            unsigned b, unsigned a)
{
    memset(value, 0, sizeof(*value));
    value->color.float32[0] = (float)r / 255.0f;
    value->color.float32[1] = (float)g / 255.0f;
    value->color.float32[2] = (float)b / 255.0f;
    value->color.float32[3] = (float)a / 255.0f;
}

static void clear_rect(VkCommandBuffer cmd, int x, int y, int w, int h,
                       unsigned r, unsigned g, unsigned b, unsigned a)
{
    VkClearAttachment attachment;
    VkClearRect rect;

    memset(&attachment, 0, sizeof(attachment));
    attachment.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    attachment.colorAttachment = 0;
    set_clear_color(&attachment.clearValue, r, g, b, a);

    memset(&rect, 0, sizeof(rect));
    rect.rect.offset.x = x;
    rect.rect.offset.y = y;
    rect.rect.extent.width = (uint32_t)w;
    rect.rect.extent.height = (uint32_t)h;
    rect.baseArrayLayer = 0;
    rect.layerCount = 1;

    vkCmdClearAttachments(cmd, 1, &attachment, 1, &rect);
}

static const uint8_t *pixel_at(const uint8_t *pixels, int x, int y)
{
    return pixels + ((size_t)y * IMG_W + (size_t)x) * 4u;
}

static int channel_close(unsigned actual, unsigned expected)
{
    int diff = (int)actual - (int)expected;
    if (diff < 0) {
        diff = -diff;
    }
    return diff <= 1; /* allow one UNORM rounding step */
}

static int check_pixel(const char *label, const uint8_t *pixels, int x, int y,
                       unsigned r, unsigned g, unsigned b, unsigned a)
{
    const uint8_t *p = pixel_at(pixels, x, y);

    if (channel_close(p[0], r) && channel_close(p[1], g) &&
        channel_close(p[2], b) && channel_close(p[3], a)) {
        return 1;
    }

    fprintf(stderr,
            "vulkan-error: %s at (%d,%d) expected %02x%02x%02x%02x got "
            "%02x%02x%02x%02x\n",
            label, x, y, r, g, b, a, p[0], p[1], p[2], p[3]);
    return 0;
}

int main(int argc, char **argv)
{
    Context ctx;
    VkApplicationInfo app_info;
    VkInstanceCreateInfo instance_info;
    VkPhysicalDevice *physical_devices = NULL;
    VkQueueFamilyProperties *queue_families = NULL;
    VkImageCreateInfo image_info;
    VkMemoryRequirements image_reqs;
    VkMemoryAllocateInfo alloc_info;
    VkImageViewCreateInfo view_info;
    VkAttachmentDescription attachment;
    VkAttachmentReference attachment_ref;
    VkSubpassDescription subpass;
    VkSubpassDependency dependencies[2];
    VkRenderPassCreateInfo render_pass_info;
    VkFramebufferCreateInfo framebuffer_info;
    VkBufferCreateInfo buffer_info;
    VkMemoryRequirements buffer_reqs;
    VkCommandPoolCreateInfo pool_info;
    VkCommandBufferAllocateInfo cmd_alloc_info;
    VkCommandBufferBeginInfo begin_info;
    VkClearValue clear_value;
    VkRenderPassBeginInfo render_pass_begin;
    VkImageMemoryBarrier barrier;
    VkBufferImageCopy copy_region;
    VkSubmitInfo submit_info;
    VkFenceCreateInfo fence_info;
    VkFormatProperties format_props;
    VkFormat format = VK_FORMAT_R8G8B8A8_UNORM;
    const char *format_name = "VK_FORMAT_R8G8B8A8_UNORM";
    VkResult result;
    uint32_t physical_device_count = 0;
    uint32_t queue_family_count = 0;
    uint32_t i;
    uint32_t memory_type = 0;
    uint8_t *pixels = NULL;
    int negative_format = 0;
    int rc = 1;

    memset(&ctx, 0, sizeof(ctx));

    if (argc > 1 && strcmp(argv[1], "--negative-format") == 0) {
        negative_format = 1;
        format = VK_FORMAT_ASTC_12x12_SRGB_BLOCK;
        format_name = "VK_FORMAT_ASTC_12x12_SRGB_BLOCK";
    } else if (argc > 1) {
        fprintf(stderr, "vulkan-error: unknown argument '%s'\n", argv[1]);
        return 1;
    }

    /* ---- Instance (headless: no surface, no extensions, no layers) ---- */
    memset(&app_info, 0, sizeof(app_info));
    app_info.sType = VK_STRUCTURE_TYPE_APPLICATION_INFO;
    app_info.pApplicationName = "alap-vulkan-offscreen";
    app_info.applicationVersion = 1;
    app_info.pEngineName = "none";
    app_info.engineVersion = 1;
    app_info.apiVersion = VK_API_VERSION_1_0;

    memset(&instance_info, 0, sizeof(instance_info));
    instance_info.sType = VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO;
    instance_info.pApplicationInfo = &app_info;

    result = vkCreateInstance(&instance_info, NULL, &ctx.instance);
    if (result != VK_SUCCESS) {
        if (result == VK_ERROR_INCOMPATIBLE_DRIVER ||
            result == VK_ERROR_INITIALIZATION_FAILED) {
            fprintf(stderr,
                    "vulkan-skip: no usable Vulkan ICD (vkCreateInstance "
                    "returned %d)\n",
                    (int)result);
            return EXIT_SKIP;
        }
        fprintf(stderr, "vulkan-error: vkCreateInstance failed (%d)\n",
                (int)result);
        return 1;
    }

    /* ---- Physical device ---- */
    result = vkEnumeratePhysicalDevices(ctx.instance, &physical_device_count,
                                        NULL);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkEnumeratePhysicalDevices failed (%d)\n",
                (int)result);
        goto cleanup;
    }
    if (physical_device_count == 0) {
        fprintf(stderr, "vulkan-skip: no Vulkan physical device available\n");
        rc = EXIT_SKIP;
        goto cleanup;
    }

    physical_devices = calloc(physical_device_count, sizeof(*physical_devices));
    if (physical_devices == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        goto cleanup;
    }
    result = vkEnumeratePhysicalDevices(ctx.instance, &physical_device_count,
                                        physical_devices);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkEnumeratePhysicalDevices failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* Pick the first device that exposes a graphics/compute queue. */
    for (i = 0; i < physical_device_count; i++) {
        uint32_t family;

        vkGetPhysicalDeviceQueueFamilyProperties(physical_devices[i],
                                                 &queue_family_count, NULL);
        if (queue_family_count == 0) {
            continue;
        }

        queue_families = calloc(queue_family_count, sizeof(*queue_families));
        if (queue_families == NULL) {
            fprintf(stderr, "vulkan-error: out of memory\n");
            goto cleanup;
        }
        vkGetPhysicalDeviceQueueFamilyProperties(physical_devices[i],
                                                 &queue_family_count,
                                                 queue_families);

        for (family = 0; family < queue_family_count; family++) {
            VkQueueFlags flags = queue_families[family].queueFlags;
            if (queue_families[family].queueCount > 0 &&
                (flags & VK_QUEUE_GRAPHICS_BIT) != 0 &&
                (flags & VK_QUEUE_COMPUTE_BIT) != 0) {
                ctx.physical_device = physical_devices[i];
                ctx.queue_family = family;
                break;
            }
        }
        free(queue_families);
        queue_families = NULL;

        if (ctx.physical_device != VK_NULL_HANDLE) {
            break;
        }
    }

    if (ctx.physical_device == VK_NULL_HANDLE) {
        fprintf(stderr,
                "vulkan-skip: no Vulkan device with a graphics+compute queue\n");
        rc = EXIT_SKIP;
        goto cleanup;
    }

    /* ---- Format support check (also drives the negative test) ---- */
    vkGetPhysicalDeviceFormatProperties(ctx.physical_device, format,
                                        &format_props);
    if ((format_props.optimalTilingFeatures &
         (VK_FORMAT_FEATURE_COLOR_ATTACHMENT_BIT |
          VK_FORMAT_FEATURE_TRANSFER_SRC_BIT)) !=
        (VK_FORMAT_FEATURE_COLOR_ATTACHMENT_BIT |
         VK_FORMAT_FEATURE_TRANSFER_SRC_BIT)) {
        fprintf(stderr,
                "vulkan-error: format %s%s lacks required "
                "COLOR_ATTACHMENT_BIT|TRANSFER_SRC_BIT (optimalTilingFeatures="
                "0x%08x)\n",
                format_name, negative_format ? " (negative test)" : "",
                (unsigned)format_props.optimalTilingFeatures);
        goto cleanup;
    }

    /* ---- Device + single queue ---- */
    {
        float priority = 1.0f;
        VkDeviceQueueCreateInfo queue_info;

        memset(&queue_info, 0, sizeof(queue_info));
        queue_info.sType = VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO;
        queue_info.queueFamilyIndex = ctx.queue_family;
        queue_info.queueCount = 1;
        queue_info.pQueuePriorities = &priority;

        {
            VkDeviceCreateInfo device_info;
            memset(&device_info, 0, sizeof(device_info));
            device_info.sType = VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO;
            device_info.queueCreateInfoCount = 1;
            device_info.pQueueCreateInfos = &queue_info;

            result = vkCreateDevice(ctx.physical_device, &device_info, NULL,
                                    &ctx.device);
            if (result != VK_SUCCESS) {
                fprintf(stderr, "vulkan-error: vkCreateDevice failed (%d)\n",
                        (int)result);
                goto cleanup;
            }
        }

        vkGetDeviceQueue(ctx.device, ctx.queue_family, 0, &ctx.queue);
    }

    /* ---- Offscreen color image ---- */
    memset(&image_info, 0, sizeof(image_info));
    image_info.sType = VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO;
    image_info.imageType = VK_IMAGE_TYPE_2D;
    image_info.format = format;
    image_info.extent.width = IMG_W;
    image_info.extent.height = IMG_H;
    image_info.extent.depth = 1;
    image_info.mipLevels = 1;
    image_info.arrayLayers = 1;
    image_info.samples = VK_SAMPLE_COUNT_1_BIT;
    image_info.tiling = VK_IMAGE_TILING_OPTIMAL;
    image_info.usage = VK_IMAGE_USAGE_COLOR_ATTACHMENT_BIT |
                       VK_IMAGE_USAGE_TRANSFER_SRC_BIT;
    image_info.sharingMode = VK_SHARING_MODE_EXCLUSIVE;
    image_info.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;

    result = vkCreateImage(ctx.device, &image_info, NULL, &ctx.image);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateImage failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    vkGetImageMemoryRequirements(ctx.device, ctx.image, &image_reqs);
    if (!find_memory_type(ctx.physical_device, image_reqs.memoryTypeBits,
                          VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT, 0, &memory_type)) {
        fprintf(stderr,
                "vulkan-error: no DEVICE_LOCAL memory type for image\n");
        goto cleanup;
    }

    memset(&alloc_info, 0, sizeof(alloc_info));
    alloc_info.sType = VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO;
    alloc_info.allocationSize = image_reqs.size;
    alloc_info.memoryTypeIndex = memory_type;

    result = vkAllocateMemory(ctx.device, &alloc_info, NULL,
                              &ctx.image_memory);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkAllocateMemory(image) failed (%d)\n",
                (int)result);
        goto cleanup;
    }
    result = vkBindImageMemory(ctx.device, ctx.image, ctx.image_memory, 0);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBindImageMemory failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    memset(&view_info, 0, sizeof(view_info));
    view_info.sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO;
    view_info.image = ctx.image;
    view_info.viewType = VK_IMAGE_VIEW_TYPE_2D;
    view_info.format = format;
    view_info.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    view_info.subresourceRange.baseMipLevel = 0;
    view_info.subresourceRange.levelCount = 1;
    view_info.subresourceRange.baseArrayLayer = 0;
    view_info.subresourceRange.layerCount = 1;

    result = vkCreateImageView(ctx.device, &view_info, NULL, &ctx.image_view);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateImageView failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* ---- Render pass: CLEAR -> STORE, final layout TRANSFER_SRC_OPTIMAL ---- */
    memset(&attachment, 0, sizeof(attachment));
    attachment.format = format;
    attachment.samples = VK_SAMPLE_COUNT_1_BIT;
    attachment.loadOp = VK_ATTACHMENT_LOAD_OP_CLEAR;
    attachment.storeOp = VK_ATTACHMENT_STORE_OP_STORE;
    attachment.stencilLoadOp = VK_ATTACHMENT_LOAD_OP_DONT_CARE;
    attachment.stencilStoreOp = VK_ATTACHMENT_STORE_OP_DONT_CARE;
    attachment.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;
    attachment.finalLayout = VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL;

    memset(&attachment_ref, 0, sizeof(attachment_ref));
    attachment_ref.attachment = 0;
    attachment_ref.layout = VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL;

    memset(&subpass, 0, sizeof(subpass));
    subpass.pipelineBindPoint = VK_PIPELINE_BIND_POINT_GRAPHICS;
    subpass.colorAttachmentCount = 1;
    subpass.pColorAttachments = &attachment_ref;

    memset(dependencies, 0, sizeof(dependencies));
    dependencies[0].srcSubpass = VK_SUBPASS_EXTERNAL;
    dependencies[0].dstSubpass = 0;
    dependencies[0].srcStageMask = VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
    dependencies[0].dstStageMask = VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
    dependencies[0].dstAccessMask = VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT;

    dependencies[1].srcSubpass = 0;
    dependencies[1].dstSubpass = VK_SUBPASS_EXTERNAL;
    dependencies[1].srcStageMask = VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT;
    dependencies[1].dstStageMask = VK_PIPELINE_STAGE_TRANSFER_BIT;
    dependencies[1].srcAccessMask = VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT;
    dependencies[1].dstAccessMask = VK_ACCESS_TRANSFER_READ_BIT;

    memset(&render_pass_info, 0, sizeof(render_pass_info));
    render_pass_info.sType = VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO;
    render_pass_info.attachmentCount = 1;
    render_pass_info.pAttachments = &attachment;
    render_pass_info.subpassCount = 1;
    render_pass_info.pSubpasses = &subpass;
    render_pass_info.dependencyCount = 2;
    render_pass_info.pDependencies = dependencies;

    result = vkCreateRenderPass(ctx.device, &render_pass_info, NULL,
                                &ctx.render_pass);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateRenderPass failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    memset(&framebuffer_info, 0, sizeof(framebuffer_info));
    framebuffer_info.sType = VK_STRUCTURE_TYPE_FRAMEBUFFER_CREATE_INFO;
    framebuffer_info.renderPass = ctx.render_pass;
    framebuffer_info.attachmentCount = 1;
    framebuffer_info.pAttachments = &ctx.image_view;
    framebuffer_info.width = IMG_W;
    framebuffer_info.height = IMG_H;
    framebuffer_info.layers = 1;

    result = vkCreateFramebuffer(ctx.device, &framebuffer_info, NULL,
                                 &ctx.framebuffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateFramebuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* ---- Host-visible readback buffer ---- */
    memset(&buffer_info, 0, sizeof(buffer_info));
    buffer_info.sType = VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO;
    buffer_info.size = (VkDeviceSize)(IMG_W * IMG_H * 4);
    buffer_info.usage = VK_BUFFER_USAGE_TRANSFER_DST_BIT;
    buffer_info.sharingMode = VK_SHARING_MODE_EXCLUSIVE;

    result = vkCreateBuffer(ctx.device, &buffer_info, NULL,
                            &ctx.readback_buffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateBuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    vkGetBufferMemoryRequirements(ctx.device, ctx.readback_buffer,
                                  &buffer_reqs);
    if (!find_memory_type(ctx.physical_device, buffer_reqs.memoryTypeBits,
                          VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                              VK_MEMORY_PROPERTY_HOST_COHERENT_BIT,
                          0, &memory_type)) {
        fprintf(stderr,
                "vulkan-error: no HOST_VISIBLE|HOST_COHERENT memory type for "
                "readback\n");
        goto cleanup;
    }

    memset(&alloc_info, 0, sizeof(alloc_info));
    alloc_info.sType = VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO;
    alloc_info.allocationSize = buffer_reqs.size;
    alloc_info.memoryTypeIndex = memory_type;

    result = vkAllocateMemory(ctx.device, &alloc_info, NULL,
                              &ctx.readback_memory);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkAllocateMemory(readback) failed (%d)\n",
                (int)result);
        goto cleanup;
    }
    result = vkBindBufferMemory(ctx.device, ctx.readback_buffer,
                                ctx.readback_memory, 0);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBindBufferMemory failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    result = vkMapMemory(ctx.device, ctx.readback_memory, 0,
                         VK_WHOLE_SIZE, 0, &ctx.mapped);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkMapMemory failed (%d)\n", (int)result);
        goto cleanup;
    }

    /* ---- Command pool/buffer ---- */
    memset(&pool_info, 0, sizeof(pool_info));
    pool_info.sType = VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO;
    pool_info.queueFamilyIndex = ctx.queue_family;

    result = vkCreateCommandPool(ctx.device, &pool_info, NULL,
                                 &ctx.command_pool);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateCommandPool failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    memset(&cmd_alloc_info, 0, sizeof(cmd_alloc_info));
    cmd_alloc_info.sType = VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO;
    cmd_alloc_info.commandPool = ctx.command_pool;
    cmd_alloc_info.level = VK_COMMAND_BUFFER_LEVEL_PRIMARY;
    cmd_alloc_info.commandBufferCount = 1;

    result = vkAllocateCommandBuffers(ctx.device, &cmd_alloc_info,
                                      &ctx.command_buffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkAllocateCommandBuffers failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* ---- Record: clear, three solid rectangles, copy to buffer ---- */
    memset(&begin_info, 0, sizeof(begin_info));
    begin_info.sType = VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO;
    begin_info.flags = VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT;

    result = vkBeginCommandBuffer(ctx.command_buffer, &begin_info);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBeginCommandBuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    set_clear_color(&clear_value, CLEAR_R, CLEAR_G, CLEAR_B, 255);

    memset(&render_pass_begin, 0, sizeof(render_pass_begin));
    render_pass_begin.sType = VK_STRUCTURE_TYPE_RENDER_PASS_BEGIN_INFO;
    render_pass_begin.renderPass = ctx.render_pass;
    render_pass_begin.framebuffer = ctx.framebuffer;
    render_pass_begin.renderArea.offset.x = 0;
    render_pass_begin.renderArea.offset.y = 0;
    render_pass_begin.renderArea.extent.width = IMG_W;
    render_pass_begin.renderArea.extent.height = IMG_H;
    render_pass_begin.clearValueCount = 1;
    render_pass_begin.pClearValues = &clear_value;

    vkCmdBeginRenderPass(ctx.command_buffer, &render_pass_begin,
                         VK_SUBPASS_CONTENTS_INLINE);

    clear_rect(ctx.command_buffer, 8, 8, 16, 16, RECT_A_R, RECT_A_G,
               RECT_A_B, 255);
    clear_rect(ctx.command_buffer, 40, 8, 16, 16, RECT_B_R, RECT_B_G,
               RECT_B_B, 255);
    clear_rect(ctx.command_buffer, 8, 40, 48, 8, RECT_C_R, RECT_C_G,
               RECT_C_B, 255);

    vkCmdEndRenderPass(ctx.command_buffer);

    memset(&barrier, 0, sizeof(barrier));
    barrier.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
    barrier.srcAccessMask = VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT;
    barrier.dstAccessMask = VK_ACCESS_TRANSFER_READ_BIT;
    barrier.oldLayout = VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL;
    barrier.newLayout = VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL;
    barrier.srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.image = ctx.image;
    barrier.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    barrier.subresourceRange.baseMipLevel = 0;
    barrier.subresourceRange.levelCount = 1;
    barrier.subresourceRange.baseArrayLayer = 0;
    barrier.subresourceRange.layerCount = 1;

    vkCmdPipelineBarrier(ctx.command_buffer,
                         VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT,
                         VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, NULL, 0, NULL, 1,
                         &barrier);

    memset(&copy_region, 0, sizeof(copy_region));
    copy_region.bufferOffset = 0;
    copy_region.bufferRowLength = 0;
    copy_region.bufferImageHeight = 0;
    copy_region.imageSubresource.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    copy_region.imageSubresource.mipLevel = 0;
    copy_region.imageSubresource.baseArrayLayer = 0;
    copy_region.imageSubresource.layerCount = 1;
    copy_region.imageOffset.x = 0;
    copy_region.imageOffset.y = 0;
    copy_region.imageOffset.z = 0;
    copy_region.imageExtent.width = IMG_W;
    copy_region.imageExtent.height = IMG_H;
    copy_region.imageExtent.depth = 1;

    vkCmdCopyImageToBuffer(ctx.command_buffer, ctx.image,
                           VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL,
                           ctx.readback_buffer, 1, &copy_region);

    result = vkEndCommandBuffer(ctx.command_buffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkEndCommandBuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* ---- Submit and wait ---- */
    memset(&fence_info, 0, sizeof(fence_info));
    fence_info.sType = VK_STRUCTURE_TYPE_FENCE_CREATE_INFO;

    result = vkCreateFence(ctx.device, &fence_info, NULL, &ctx.fence);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateFence failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    memset(&submit_info, 0, sizeof(submit_info));
    submit_info.sType = VK_STRUCTURE_TYPE_SUBMIT_INFO;
    submit_info.commandBufferCount = 1;
    submit_info.pCommandBuffers = &ctx.command_buffer;

    result = vkQueueSubmit(ctx.queue, 1, &submit_info, ctx.fence);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkQueueSubmit failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    result = vkWaitForFences(ctx.device, 1, &ctx.fence, VK_TRUE, UINT64_MAX);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkWaitForFences failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    /* ---- Validate readback pixels ---- */
    pixels = malloc((size_t)IMG_W * IMG_H * 4u);
    if (pixels == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        goto cleanup;
    }
    memcpy(pixels, ctx.mapped, (size_t)IMG_W * IMG_H * 4u);

    if (!check_pixel("background", pixels, 1, 1, CLEAR_R, CLEAR_G, CLEAR_B,
                     255) ||
        !check_pixel("background", pixels, 60, 60, CLEAR_R, CLEAR_G, CLEAR_B,
                     255) ||
        !check_pixel("rectangle-a", pixels, 16, 16, RECT_A_R, RECT_A_G,
                     RECT_A_B, 255) ||
        !check_pixel("rectangle-b", pixels, 48, 16, RECT_B_R, RECT_B_G,
                     RECT_B_B, 255) ||
        !check_pixel("rectangle-c", pixels, 32, 44, RECT_C_R, RECT_C_G,
                     RECT_C_B, 255)) {
        goto cleanup;
    }

    {
        const uint8_t *bg = pixel_at(pixels, 1, 1);
        const uint8_t *rect = pixel_at(pixels, 16, 16);
        printf("vulkan-ok bg=%02x%02x%02x%02x rect=%02x%02x%02x%02x "
               "size=%dx%d format=%s\n",
               bg[0], bg[1], bg[2], bg[3], rect[0], rect[1], rect[2], rect[3],
               IMG_W, IMG_H, format_name);
    }

    rc = 0;

cleanup:
    if (ctx.device != VK_NULL_HANDLE) {
        vkDeviceWaitIdle(ctx.device);
    }
    if (ctx.mapped != NULL) {
        vkUnmapMemory(ctx.device, ctx.readback_memory);
        ctx.mapped = NULL;
    }
    if (ctx.device != VK_NULL_HANDLE) {
        if (ctx.fence != VK_NULL_HANDLE) {
            vkDestroyFence(ctx.device, ctx.fence, NULL);
        }
        if (ctx.readback_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.readback_buffer, NULL);
        }
        if (ctx.readback_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.readback_memory, NULL);
        }
        if (ctx.framebuffer != VK_NULL_HANDLE) {
            vkDestroyFramebuffer(ctx.device, ctx.framebuffer, NULL);
        }
        if (ctx.image_view != VK_NULL_HANDLE) {
            vkDestroyImageView(ctx.device, ctx.image_view, NULL);
        }
        if (ctx.render_pass != VK_NULL_HANDLE) {
            vkDestroyRenderPass(ctx.device, ctx.render_pass, NULL);
        }
        if (ctx.image != VK_NULL_HANDLE) {
            vkDestroyImage(ctx.device, ctx.image, NULL);
        }
        if (ctx.image_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.image_memory, NULL);
        }
        if (ctx.command_pool != VK_NULL_HANDLE) {
            vkDestroyCommandPool(ctx.device, ctx.command_pool, NULL);
        }
        vkDestroyDevice(ctx.device, NULL);
    }
    if (ctx.instance != VK_NULL_HANDLE) {
        vkDestroyInstance(ctx.instance, NULL);
    }

    free(pixels);
    free(physical_devices);
    free(queue_families);
    return rc;
}
