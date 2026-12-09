//go:build ignore

/*
 * Offscreen Vulkan display-list renderer for Alap.
 *
 * Unlike vulkan_offscreen.c (which proves a clear/readback path with
 * vkCmdClearAttachments), this program records a real programmable graphics
 * pipeline:
 *
 *   display-list file -> vertex buffer -> vertex/fragment SPIR-V modules ->
 *   VkPipeline -> vkCmdDraw -> offscreen image -> copy to host buffer ->
 *   raw RGBA file + deterministic checksum.
 *
 * The display-list file is deliberately tiny and text based so the Go test can
 * write it from Alap's real `ui/render` display list without adding a JSON/C
 * dependency:
 *
 *   size <width> <height>
 *   clear <r> <g> <b> <a>
 *   rect <x> <y> <w> <h> <r> <g> <b> <a>
 *   # comment
 *
 * Colours are 0..255. Coordinates are display-list pixels with a top-left
 * origin. Rectangles are clipped to the image and uploaded as two triangles.
 *
 * It is still headless: no VkSurfaceKHR, no swapchain, no window, no present
 * loop, no text/font/texture pipeline, and no Metal path. It is an offscreen
 * GPU rendering proof, not a complete Alap GPU backend.
 *
 * Build:
 *   cc -O2 -std=c11 -o vulkan_displaylist vulkan_displaylist.c -lvulkan
 *
 * Run:
 *   ./vulkan_displaylist <display-list> <vert.spv> <frag.spv> <out.rgba>
 *
 * Exit codes:
 *   0  success, deterministic "vulkan-displaylist-ok ..." summary on stdout
 *   1  malformed input, Vulkan error, or readback validation failure
 *   77 environment unavailable (no ICD/device/queue); used by the Go test to skip
 */

#include <vulkan/vulkan.h>

#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define MAX_RECTS 4096
#define MAX_DIM 4096
#define EXIT_SKIP 77

typedef struct {
    double x, y, w, h;
    unsigned r, g, b, a;
} Rect;

typedef struct {
    int width;
    int height;
    int have_size;
    int have_clear;
    double clear[4];
    Rect rects[MAX_RECTS];
    int rect_count;
} Scene;

typedef struct {
    float position[2];
    float color[4];
} Vertex;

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
    VkBuffer vertex_buffer;
    VkDeviceMemory vertex_memory;
    VkBuffer readback_buffer;
    VkDeviceMemory readback_memory;
    VkShaderModule vert_module;
    VkShaderModule frag_module;
    VkPipelineLayout pipeline_layout;
    VkPipeline pipeline;
    void *mapped;
    VkFence fence;
    const char *vert_path;
    const char *frag_path;
} Context;

static int parse_scene(const char *path, Scene *scene)
{
    FILE *file;
    char line[1024];
    int line_number = 0;

    memset(scene, 0, sizeof(*scene));
    file = fopen(path, "rb");
    if (file == NULL) {
        fprintf(stderr, "vulkan-error: cannot open display list '%s'\n", path);
        return 0;
    }

    while (fgets(line, sizeof(line), file) != NULL) {
        char directive[32];
        line_number++;

        if (line[0] == '#' || line[0] == '\n' || line[0] == '\r') {
            continue;
        }
        if (sscanf(line, "%31s", directive) != 1) {
            continue;
        }

        if (strcmp(directive, "size") == 0) {
            if (sscanf(line, "size %d %d", &scene->width, &scene->height) != 2 ||
                scene->width <= 0 || scene->height <= 0 ||
                scene->width > MAX_DIM || scene->height > MAX_DIM) {
                fprintf(stderr,
                        "vulkan-error: line %d: size must be two integers in "
                        "1..%d\n",
                        line_number, MAX_DIM);
                fclose(file);
                return 0;
            }
            scene->have_size = 1;
            continue;
        }

        if (strcmp(directive, "clear") == 0) {
            if (sscanf(line, "clear %lf %lf %lf %lf", &scene->clear[0],
                       &scene->clear[1], &scene->clear[2],
                       &scene->clear[3]) != 4) {
                fprintf(stderr,
                        "vulkan-error: line %d: clear needs four channels\n",
                        line_number);
                fclose(file);
                return 0;
            }
            scene->have_clear = 1;
            continue;
        }

        if (strcmp(directive, "rect") == 0) {
            Rect *rect;

            if (scene->rect_count >= MAX_RECTS) {
                fprintf(stderr,
                        "vulkan-error: line %d: too many rectangles (max %d)\n",
                        line_number, MAX_RECTS);
                fclose(file);
                return 0;
            }
            rect = &scene->rects[scene->rect_count];
            if (sscanf(line, "rect %lf %lf %lf %lf %u %u %u %u", &rect->x,
                       &rect->y, &rect->w, &rect->h, &rect->r, &rect->g,
                       &rect->b, &rect->a) != 8) {
                fprintf(stderr,
                        "vulkan-error: line %d: rect needs x y w h r g b a\n",
                        line_number);
                fclose(file);
                return 0;
            }
            if (rect->w <= 0.0 || rect->h <= 0.0) {
                fprintf(stderr,
                        "vulkan-error: line %d: rect width/height must be "
                        "positive\n",
                        line_number);
                fclose(file);
                return 0;
            }
            if (rect->r > 255u || rect->g > 255u || rect->b > 255u ||
                rect->a > 255u) {
                fprintf(stderr,
                        "vulkan-error: line %d: rect colour channels must be "
                        "0..255\n",
                        line_number);
                fclose(file);
                return 0;
            }
            scene->rect_count++;
            continue;
        }

        fprintf(stderr, "vulkan-error: line %d: unknown directive '%s'\n",
                line_number, directive);
        fclose(file);
        return 0;
    }

    fclose(file);

    if (!scene->have_size) {
        fprintf(stderr, "vulkan-error: display list has no size line\n");
        return 0;
    }
    if (!scene->have_clear) {
        fprintf(stderr, "vulkan-error: display list has no clear line\n");
        return 0;
    }
    if (scene->rect_count == 0) {
        fprintf(stderr, "vulkan-error: display list has no rectangles\n");
        return 0;
    }

    for (int i = 0; i < 4; i++) {
        if (scene->clear[i] < 0.0 || scene->clear[i] > 255.0) {
            fprintf(stderr,
                    "vulkan-error: clear channels must be in 0..255\n");
            return 0;
        }
    }

    return 1;
}

static float channel_f(unsigned value) { return (float)value / 255.0f; }

/* Build two triangles per visible rectangle, converting pixel space to NDC. */
static Vertex *build_vertices(const Scene *scene, uint32_t *out_count)
{
    Vertex *vertices;
    uint32_t count = 0;

    vertices = calloc((size_t)scene->rect_count * 6u, sizeof(*vertices));
    if (vertices == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        return NULL;
    }

    for (int i = 0; i < scene->rect_count; i++) {
        const Rect *rect = &scene->rects[i];
        double x0 = rect->x < 0.0 ? 0.0 : rect->x;
        double y0 = rect->y < 0.0 ? 0.0 : rect->y;
        double x1 = rect->x + rect->w;
        double y1 = rect->y + rect->h;
        float colour[4];
        float corners[4][2];

        if (x1 > (double)scene->width) {
            x1 = (double)scene->width;
        }
        if (y1 > (double)scene->height) {
            y1 = (double)scene->height;
        }
        if (x1 <= x0 || y1 <= y0 || rect->a == 0u) {
            continue;
        }

        colour[0] = channel_f(rect->r);
        colour[1] = channel_f(rect->g);
        colour[2] = channel_f(rect->b);
        colour[3] = channel_f(rect->a);

        /* Vulkan NDC y points down, matching a top-left display-list origin. */
        corners[0][0] = (float)(x0 / (double)scene->width * 2.0 - 1.0);
        corners[0][1] = (float)(y0 / (double)scene->height * 2.0 - 1.0);
        corners[1][0] = (float)(x1 / (double)scene->width * 2.0 - 1.0);
        corners[1][1] = corners[0][1];
        corners[2][0] = corners[0][0];
        corners[2][1] = (float)(y1 / (double)scene->height * 2.0 - 1.0);
        corners[3][0] = corners[1][0];
        corners[3][1] = corners[2][1];

        {
            const int order[6] = {0, 1, 2, 1, 3, 2};
            for (int v = 0; v < 6; v++) {
                Vertex *vertex = &vertices[count++];
                vertex->position[0] = corners[order[v]][0];
                vertex->position[1] = corners[order[v]][1];
                memcpy(vertex->color, colour, sizeof(colour));
            }
        }
    }

    *out_count = count;
    return vertices;
}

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

    if (optional != 0) {
        return find_memory_type(pd, type_bits, required, 0, out_index);
    }
    return 0;
}

static int read_spirv(const char *path, uint8_t **out_data, size_t *out_size)
{
    FILE *file;
    long size;
    uint8_t *data;

    file = fopen(path, "rb");
    if (file == NULL) {
        fprintf(stderr, "vulkan-error: cannot open SPIR-V '%s'\n", path);
        return 0;
    }
    if (fseek(file, 0, SEEK_END) != 0) {
        fprintf(stderr, "vulkan-error: cannot seek SPIR-V '%s'\n", path);
        fclose(file);
        return 0;
    }
    size = ftell(file);
    if (size <= 0 || (size % 4) != 0) {
        fprintf(stderr,
                "vulkan-error: SPIR-V '%s' has invalid size %ld (must be a "
                "non-empty multiple of 4)\n",
                path, size);
        fclose(file);
        return 0;
    }
    rewind(file);

    data = malloc((size_t)size);
    if (data == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        fclose(file);
        return 0;
    }
    if (fread(data, 1, (size_t)size, file) != (size_t)size) {
        fprintf(stderr, "vulkan-error: short read from SPIR-V '%s'\n", path);
        free(data);
        fclose(file);
        return 0;
    }
    fclose(file);

    *out_data = data;
    *out_size = (size_t)size;
    return 1;
}

static int create_shader_module(VkDevice device, const char *path,
                                VkShaderModule *out_module)
{
    uint8_t *data = NULL;
    size_t size = 0;
    VkShaderModuleCreateInfo info;
    VkResult result;

    if (!read_spirv(path, &data, &size)) {
        return 0;
    }

    memset(&info, 0, sizeof(info));
    info.sType = VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO;
    info.codeSize = size;
    info.pCode = (const uint32_t *)data;

    result = vkCreateShaderModule(device, &info, NULL, out_module);
    free(data);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateShaderModule('%s') failed (%d)\n",
                path, (int)result);
        return 0;
    }
    return 1;
}

static int create_pipeline(Context *ctx)
{
    VkPipelineShaderStageCreateInfo stages[2];
    VkVertexInputBindingDescription binding;
    VkVertexInputAttributeDescription attributes[2];
    VkPipelineVertexInputStateCreateInfo vertex_input;
    VkPipelineInputAssemblyStateCreateInfo input_assembly;
    VkPipelineViewportStateCreateInfo viewport_state;
    VkPipelineRasterizationStateCreateInfo rasterizer;
    VkPipelineMultisampleStateCreateInfo multisample;
    VkPipelineColorBlendAttachmentState blend_attachment;
    VkPipelineColorBlendStateCreateInfo blend;
    VkDynamicState dynamic_states[2];
    VkPipelineDynamicStateCreateInfo dynamic;
    VkPipelineLayoutCreateInfo layout_info;
    VkGraphicsPipelineCreateInfo pipeline_info;
    VkResult result;

    if (!create_shader_module(ctx->device, ctx->vert_path, &ctx->vert_module) ||
        !create_shader_module(ctx->device, ctx->frag_path, &ctx->frag_module)) {
        return 0;
    }

    memset(&layout_info, 0, sizeof(layout_info));
    layout_info.sType = VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO;
    result = vkCreatePipelineLayout(ctx->device, &layout_info, NULL,
                                    &ctx->pipeline_layout);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreatePipelineLayout failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(stages, 0, sizeof(stages));
    stages[0].sType = VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO;
    stages[0].stage = VK_SHADER_STAGE_VERTEX_BIT;
    stages[0].module = ctx->vert_module;
    stages[0].pName = "main";
    stages[1].sType = VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO;
    stages[1].stage = VK_SHADER_STAGE_FRAGMENT_BIT;
    stages[1].module = ctx->frag_module;
    stages[1].pName = "main";

    memset(&binding, 0, sizeof(binding));
    binding.binding = 0;
    binding.stride = sizeof(Vertex);
    binding.inputRate = VK_VERTEX_INPUT_RATE_VERTEX;

    memset(attributes, 0, sizeof(attributes));
    attributes[0].location = 0;
    attributes[0].binding = 0;
    attributes[0].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[0].offset = offsetof(Vertex, position);
    attributes[1].location = 1;
    attributes[1].binding = 0;
    attributes[1].format = VK_FORMAT_R32G32B32A32_SFLOAT;
    attributes[1].offset = offsetof(Vertex, color);

    memset(&vertex_input, 0, sizeof(vertex_input));
    vertex_input.sType =
        VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO;
    vertex_input.vertexBindingDescriptionCount = 1;
    vertex_input.pVertexBindingDescriptions = &binding;
    vertex_input.vertexAttributeDescriptionCount = 2;
    vertex_input.pVertexAttributeDescriptions = attributes;

    memset(&input_assembly, 0, sizeof(input_assembly));
    input_assembly.sType =
        VK_STRUCTURE_TYPE_PIPELINE_INPUT_ASSEMBLY_STATE_CREATE_INFO;
    input_assembly.topology = VK_PRIMITIVE_TOPOLOGY_TRIANGLE_LIST;
    input_assembly.primitiveRestartEnable = VK_FALSE;

    memset(&viewport_state, 0, sizeof(viewport_state));
    viewport_state.sType =
        VK_STRUCTURE_TYPE_PIPELINE_VIEWPORT_STATE_CREATE_INFO;
    viewport_state.viewportCount = 1;
    viewport_state.scissorCount = 1;

    memset(&rasterizer, 0, sizeof(rasterizer));
    rasterizer.sType =
        VK_STRUCTURE_TYPE_PIPELINE_RASTERIZATION_STATE_CREATE_INFO;
    rasterizer.depthClampEnable = VK_FALSE;
    rasterizer.rasterizerDiscardEnable = VK_FALSE;
    rasterizer.polygonMode = VK_POLYGON_MODE_FILL;
    rasterizer.cullMode = VK_CULL_MODE_NONE;
    rasterizer.frontFace = VK_FRONT_FACE_COUNTER_CLOCKWISE;
    rasterizer.depthBiasEnable = VK_FALSE;
    rasterizer.lineWidth = 1.0f;

    memset(&multisample, 0, sizeof(multisample));
    multisample.sType =
        VK_STRUCTURE_TYPE_PIPELINE_MULTISAMPLE_STATE_CREATE_INFO;
    multisample.rasterizationSamples = VK_SAMPLE_COUNT_1_BIT;
    multisample.sampleShadingEnable = VK_FALSE;

    memset(&blend_attachment, 0, sizeof(blend_attachment));
    blend_attachment.blendEnable = VK_TRUE;
    blend_attachment.srcColorBlendFactor = VK_BLEND_FACTOR_SRC_ALPHA;
    blend_attachment.dstColorBlendFactor =
        VK_BLEND_FACTOR_ONE_MINUS_SRC_ALPHA;
    blend_attachment.colorBlendOp = VK_BLEND_OP_ADD;
    blend_attachment.srcAlphaBlendFactor = VK_BLEND_FACTOR_ONE;
    blend_attachment.dstAlphaBlendFactor = VK_BLEND_FACTOR_ZERO;
    blend_attachment.alphaBlendOp = VK_BLEND_OP_ADD;
    blend_attachment.colorWriteMask =
        VK_COLOR_COMPONENT_R_BIT | VK_COLOR_COMPONENT_G_BIT |
        VK_COLOR_COMPONENT_B_BIT | VK_COLOR_COMPONENT_A_BIT;

    memset(&blend, 0, sizeof(blend));
    blend.sType = VK_STRUCTURE_TYPE_PIPELINE_COLOR_BLEND_STATE_CREATE_INFO;
    blend.logicOpEnable = VK_FALSE;
    blend.attachmentCount = 1;
    blend.pAttachments = &blend_attachment;

    dynamic_states[0] = VK_DYNAMIC_STATE_VIEWPORT;
    dynamic_states[1] = VK_DYNAMIC_STATE_SCISSOR;
    memset(&dynamic, 0, sizeof(dynamic));
    dynamic.sType = VK_STRUCTURE_TYPE_PIPELINE_DYNAMIC_STATE_CREATE_INFO;
    dynamic.dynamicStateCount = 2;
    dynamic.pDynamicStates = dynamic_states;

    memset(&pipeline_info, 0, sizeof(pipeline_info));
    pipeline_info.sType = VK_STRUCTURE_TYPE_GRAPHICS_PIPELINE_CREATE_INFO;
    pipeline_info.stageCount = 2;
    pipeline_info.pStages = stages;
    pipeline_info.pVertexInputState = &vertex_input;
    pipeline_info.pInputAssemblyState = &input_assembly;
    pipeline_info.pViewportState = &viewport_state;
    pipeline_info.pRasterizationState = &rasterizer;
    pipeline_info.pMultisampleState = &multisample;
    pipeline_info.pColorBlendState = &blend;
    pipeline_info.pDynamicState = &dynamic;
    pipeline_info.layout = ctx->pipeline_layout;
    pipeline_info.renderPass = ctx->render_pass;
    pipeline_info.subpass = 0;

    result = vkCreateGraphicsPipelines(ctx->device, VK_NULL_HANDLE, 1,
                                       &pipeline_info, NULL, &ctx->pipeline);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateGraphicsPipelines failed (%d)\n",
                (int)result);
        return 0;
    }
    return 1;
}

static int create_buffer(Context *ctx, VkDeviceSize size, VkBufferUsageFlags usage,
                         VkBuffer *buffer, VkDeviceMemory *memory,
                         VkMemoryPropertyFlags properties)
{
    VkBufferCreateInfo info;
    VkMemoryRequirements reqs;
    VkMemoryAllocateInfo alloc;
    VkResult result;
    uint32_t memory_type = 0;

    memset(&info, 0, sizeof(info));
    info.sType = VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO;
    info.size = size;
    info.usage = usage;
    info.sharingMode = VK_SHARING_MODE_EXCLUSIVE;

    result = vkCreateBuffer(ctx->device, &info, NULL, buffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateBuffer failed (%d)\n",
                (int)result);
        return 0;
    }

    vkGetBufferMemoryRequirements(ctx->device, *buffer, &reqs);
    if (!find_memory_type(ctx->physical_device, reqs.memoryTypeBits, properties,
                          0, &memory_type)) {
        fprintf(stderr,
                "vulkan-error: no memory type for buffer properties 0x%x\n",
                (unsigned)properties);
        return 0;
    }

    memset(&alloc, 0, sizeof(alloc));
    alloc.sType = VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO;
    alloc.allocationSize = reqs.size;
    alloc.memoryTypeIndex = memory_type;

    result = vkAllocateMemory(ctx->device, &alloc, NULL, memory);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkAllocateMemory(buffer) failed (%d)\n",
                (int)result);
        return 0;
    }
    result = vkBindBufferMemory(ctx->device, *buffer, *memory, 0);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBindBufferMemory failed (%d)\n",
                (int)result);
        return 0;
    }
    return 1;
}

static uint64_t fnv1a(const uint8_t *data, size_t size)
{
    uint64_t hash = 1469598103934665603ULL;
    size_t i;

    for (i = 0; i < size; i++) {
        hash ^= data[i];
        hash *= 1099511628211ULL;
    }
    return hash;
}

int main(int argc, char **argv)
{
    Scene scene;
    Context ctx;
    Vertex *vertices = NULL;
    uint32_t vertex_count = 0;
    uint8_t *pixels = NULL;
    const char *display_list_path;
    const char *output_path;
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
    VkCommandPoolCreateInfo pool_info;
    VkCommandBufferAllocateInfo cmd_alloc_info;
    VkCommandBufferBeginInfo begin_info;
    VkClearValue clear_value;
    VkRenderPassBeginInfo render_pass_begin;
    VkImageMemoryBarrier barrier;
    VkBufferImageCopy copy_region;
    VkSubmitInfo submit_info;
    VkFenceCreateInfo fence_info;
    VkViewport viewport;
    VkRect2D scissor;
    VkDeviceSize vertex_offset = 0;
    VkFormat format = VK_FORMAT_R8G8B8A8_UNORM;
    VkResult result;
    uint32_t physical_device_count = 0;
    uint32_t queue_family_count = 0;
    uint32_t memory_type = 0;
    int rc = 1;
    FILE *out_file = NULL;

    if (argc != 5) {
        fprintf(stderr,
                "vulkan-error: usage: %s <display-list> <vert.spv> <frag.spv> "
                "<out.rgba>\n",
                argv[0]);
        return 1;
    }
    display_list_path = argv[1];
    output_path = argv[4];

    memset(&ctx, 0, sizeof(ctx));
    ctx.vert_path = argv[2];
    ctx.frag_path = argv[3];

    if (!parse_scene(display_list_path, &scene)) {
        return 1;
    }

    vertices = build_vertices(&scene, &vertex_count);
    if (vertices == NULL) {
        goto cleanup;
    }
    if (vertex_count == 0) {
        fprintf(stderr,
                "vulkan-error: every rectangle was clipped away; nothing to "
                "draw\n");
        goto cleanup;
    }

    /* ---- Instance (headless: no surface, no extensions, no layers) ---- */
    memset(&app_info, 0, sizeof(app_info));
    app_info.sType = VK_STRUCTURE_TYPE_APPLICATION_INFO;
    app_info.pApplicationName = "alap-vulkan-displaylist";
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
        goto cleanup;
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

    for (uint32_t i = 0; i < physical_device_count; i++) {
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
                (flags & VK_QUEUE_GRAPHICS_BIT) != 0) {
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
                "vulkan-skip: no Vulkan device with a graphics queue\n");
        rc = EXIT_SKIP;
        goto cleanup;
    }

    /* ---- Device + single queue ---- */
    {
        float priority = 1.0f;
        VkDeviceQueueCreateInfo queue_info;
        VkDeviceCreateInfo device_info;

        memset(&queue_info, 0, sizeof(queue_info));
        queue_info.sType = VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO;
        queue_info.queueFamilyIndex = ctx.queue_family;
        queue_info.queueCount = 1;
        queue_info.pQueuePriorities = &priority;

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
        vkGetDeviceQueue(ctx.device, ctx.queue_family, 0, &ctx.queue);
    }

    /* ---- Offscreen colour image ---- */
    memset(&image_info, 0, sizeof(image_info));
    image_info.sType = VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO;
    image_info.imageType = VK_IMAGE_TYPE_2D;
    image_info.format = format;
    image_info.extent.width = (uint32_t)scene.width;
    image_info.extent.height = (uint32_t)scene.height;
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
                          VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT, 0,
                          &memory_type)) {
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
    framebuffer_info.width = (uint32_t)scene.width;
    framebuffer_info.height = (uint32_t)scene.height;
    framebuffer_info.layers = 1;

    result = vkCreateFramebuffer(ctx.device, &framebuffer_info, NULL,
                                 &ctx.framebuffer);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateFramebuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    if (!create_pipeline(&ctx)) {
        goto cleanup;
    }

    /* ---- Host-visible vertex and readback buffers ---- */
    if (!create_buffer(&ctx, (VkDeviceSize)vertex_count * sizeof(Vertex),
                       VK_BUFFER_USAGE_VERTEX_BUFFER_BIT,
                       &ctx.vertex_buffer, &ctx.vertex_memory,
                       VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                           VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
        goto cleanup;
    }
    result = vkMapMemory(ctx.device, ctx.vertex_memory, 0, VK_WHOLE_SIZE, 0,
                         &ctx.mapped);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkMapMemory(vertex) failed (%d)\n",
                (int)result);
        goto cleanup;
    }
    memcpy(ctx.mapped, vertices, (size_t)vertex_count * sizeof(Vertex));
    vkUnmapMemory(ctx.device, ctx.vertex_memory);
    ctx.mapped = NULL;

    if (!create_buffer(&ctx,
                       (VkDeviceSize)scene.width * (VkDeviceSize)scene.height *
                           4u,
                       VK_BUFFER_USAGE_TRANSFER_DST_BIT, &ctx.readback_buffer,
                       &ctx.readback_memory,
                       VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                           VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
        goto cleanup;
    }
    result = vkMapMemory(ctx.device, ctx.readback_memory, 0, VK_WHOLE_SIZE, 0,
                         &ctx.mapped);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkMapMemory(readback) failed (%d)\n",
                (int)result);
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

    /* ---- Record: clear, bind pipeline, draw quads, copy to buffer ---- */
    memset(&begin_info, 0, sizeof(begin_info));
    begin_info.sType = VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO;
    begin_info.flags = VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT;

    result = vkBeginCommandBuffer(ctx.command_buffer, &begin_info);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBeginCommandBuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    memset(&clear_value, 0, sizeof(clear_value));
    clear_value.color.float32[0] = (float)scene.clear[0] / 255.0f;
    clear_value.color.float32[1] = (float)scene.clear[1] / 255.0f;
    clear_value.color.float32[2] = (float)scene.clear[2] / 255.0f;
    clear_value.color.float32[3] = (float)scene.clear[3] / 255.0f;

    memset(&render_pass_begin, 0, sizeof(render_pass_begin));
    render_pass_begin.sType = VK_STRUCTURE_TYPE_RENDER_PASS_BEGIN_INFO;
    render_pass_begin.renderPass = ctx.render_pass;
    render_pass_begin.framebuffer = ctx.framebuffer;
    render_pass_begin.renderArea.offset.x = 0;
    render_pass_begin.renderArea.offset.y = 0;
    render_pass_begin.renderArea.extent.width = (uint32_t)scene.width;
    render_pass_begin.renderArea.extent.height = (uint32_t)scene.height;
    render_pass_begin.clearValueCount = 1;
    render_pass_begin.pClearValues = &clear_value;

    vkCmdBeginRenderPass(ctx.command_buffer, &render_pass_begin,
                         VK_SUBPASS_CONTENTS_INLINE);

    memset(&viewport, 0, sizeof(viewport));
    viewport.x = 0.0f;
    viewport.y = 0.0f;
    viewport.width = (float)scene.width;
    viewport.height = (float)scene.height;
    viewport.minDepth = 0.0f;
    viewport.maxDepth = 1.0f;

    memset(&scissor, 0, sizeof(scissor));
    scissor.offset.x = 0;
    scissor.offset.y = 0;
    scissor.extent.width = (uint32_t)scene.width;
    scissor.extent.height = (uint32_t)scene.height;

    vkCmdSetViewport(ctx.command_buffer, 0, 1, &viewport);
    vkCmdSetScissor(ctx.command_buffer, 0, 1, &scissor);
    vkCmdBindPipeline(ctx.command_buffer, VK_PIPELINE_BIND_POINT_GRAPHICS,
                      ctx.pipeline);
    vkCmdBindVertexBuffers(ctx.command_buffer, 0, 1, &ctx.vertex_buffer,
                           &vertex_offset);
    vkCmdDraw(ctx.command_buffer, vertex_count, 1, 0, 0);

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
    copy_region.imageExtent.width = (uint32_t)scene.width;
    copy_region.imageExtent.height = (uint32_t)scene.height;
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

    /* ---- Write raw RGBA and a deterministic checksum ---- */
    pixels = malloc((size_t)scene.width * (size_t)scene.height * 4u);
    if (pixels == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        goto cleanup;
    }
    memcpy(pixels, ctx.mapped,
           (size_t)scene.width * (size_t)scene.height * 4u);

    out_file = fopen(output_path, "wb");
    if (out_file == NULL) {
        fprintf(stderr, "vulkan-error: cannot open output '%s'\n", output_path);
        goto cleanup;
    }
    if (fwrite(pixels, 1, (size_t)scene.width * (size_t)scene.height * 4u,
               out_file) !=
        (size_t)scene.width * (size_t)scene.height * 4u) {
        fprintf(stderr, "vulkan-error: short write to '%s'\n", output_path);
        goto cleanup;
    }
    fclose(out_file);
    out_file = NULL;

    {
        uint64_t hash =
            fnv1a(pixels, (size_t)scene.width * (size_t)scene.height * 4u);
        printf("vulkan-displaylist-ok size=%dx%d rects=%d vertices=%u "
               "hash=%016llx format=VK_FORMAT_R8G8B8A8_UNORM\n",
               scene.width, scene.height, scene.rect_count,
               (unsigned)vertex_count, (unsigned long long)hash);
    }

    rc = 0;

cleanup:
    if (out_file != NULL) {
        fclose(out_file);
    }
    if (ctx.device != VK_NULL_HANDLE) {
        vkDeviceWaitIdle(ctx.device);
    }
    if (ctx.mapped != NULL) {
        vkUnmapMemory(ctx.device, ctx.readback_memory);
        ctx.mapped = NULL;
    }
    if (ctx.device != VK_NULL_HANDLE) {
        if (ctx.pipeline != VK_NULL_HANDLE) {
            vkDestroyPipeline(ctx.device, ctx.pipeline, NULL);
        }
        if (ctx.pipeline_layout != VK_NULL_HANDLE) {
            vkDestroyPipelineLayout(ctx.device, ctx.pipeline_layout, NULL);
        }
        if (ctx.frag_module != VK_NULL_HANDLE) {
            vkDestroyShaderModule(ctx.device, ctx.frag_module, NULL);
        }
        if (ctx.vert_module != VK_NULL_HANDLE) {
            vkDestroyShaderModule(ctx.device, ctx.vert_module, NULL);
        }
        if (ctx.fence != VK_NULL_HANDLE) {
            vkDestroyFence(ctx.device, ctx.fence, NULL);
        }
        if (ctx.readback_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.readback_buffer, NULL);
        }
        if (ctx.readback_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.readback_memory, NULL);
        }
        if (ctx.vertex_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.vertex_buffer, NULL);
        }
        if (ctx.vertex_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.vertex_memory, NULL);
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
    free(vertices);
    free(physical_devices);
    free(queue_families);
    return rc;
}
