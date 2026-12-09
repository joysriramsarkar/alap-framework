//go:build ignore

/*
 * Offscreen Vulkan display-list renderer for Alap.
 *
 * This program records real programmable graphics pipelines from a compact
 * display list produced by Alap's `ui/render.BuildDisplayList`:
 *
 *   rect commands -> flat-coloured triangle quads
 *   glyph commands -> per-glyph textured quads sampled from an R8 atlas
 *
 * Both pipelines use real SPIR-V shader modules, vertex buffers, a render pass,
 * vkCmdDraw, an offscreen image, image-to-buffer copy, and host readback. The
 * glyph path adds a sampled texture, a sampler, a descriptor set, and alpha
 * blending. It is still headless: no VkSurfaceKHR, swapchain, window, present
 * loop, OpenType shaping, complex-script coverage, or Metal path.
 *
 * Display-list format:
 *
 *   size <width> <height>
 *   clear <r> <g> <b> <a>
 *   atlas <atlas-width> <atlas-height> <path-to-r8-atlas>
 *   texture <width> <height> <path-to-rgba8-texture>
 *   rect <x> <y> <w> <h> <r> <g> <b> <a>
 *   image <x> <y> <w> <h> <r> <g> <b> <a> [radius]
 *   glyph <x> <y> <w> <h> <r> <g> <b> <a> <u0> <v0> <u1> <v1>
 *   # comment
 *
 * The atlas/texture lines are optional; a rect-only display list uses only the
 * solid-colour pipeline. Glyph UVs are produced by the Go TTF layout pass, so
 * C does not contain font metrics or a character map. Colours are 0..255.
 * Coordinates are display-list pixels with a top-left origin and are clipped to
 * the image.
 *
 * Build:
 *   cc -O2 -std=c11 -o vulkan_displaylist vulkan_displaylist.c -lvulkan
 *
 * Run:
 *   ./vulkan_displaylist <display-list> <vert.spv> <frag.spv> \
 *       <text-vert.spv> <text-frag.spv> <out.rgba>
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
#define MAX_GLYPHS 8192
#define MAX_IMAGES 256
#define MAX_DIM 4096
#define MAX_ATLAS_DIM 4096
#define EXIT_SKIP 77

typedef struct {
    double x, y, w, h;
    unsigned r, g, b, a;
} Rect;

typedef struct {
    double x, y, w, h;
    unsigned r, g, b, a;
    double u0, v0, u1, v1;
} GlyphQuad;

typedef struct {
    double x, y, w, h;
    unsigned r, g, b, a;
    double radius;
} ImageQuad;

typedef struct {
    int width;
    int height;
    int have_size;
    int have_clear;
    double clear[4];

    Rect rects[MAX_RECTS];
    int rect_count;

    int have_atlas;
    int atlas_width;
    int atlas_height;
    char atlas_path[1024];

    GlyphQuad glyphs[MAX_GLYPHS];
    int glyph_count;

    int have_texture;
    int texture_width;
    int texture_height;
    char texture_path[1024];

    ImageQuad images[MAX_IMAGES];
    int image_count;
} Scene;

typedef struct {
    float position[2];
    float color[4];
} RectVertex;

typedef struct {
    float position[2];
    float uv[2];
    float color[4];
} TextVertex;

typedef struct {
    float position[2];
    float uv[2];
    float color[4];
    float local[2];
    float size[2];
    float radius;
} ImageVertex;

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
    VkBuffer text_vertex_buffer;
    VkDeviceMemory text_vertex_memory;
    VkBuffer image_vertex_buffer;
    VkDeviceMemory image_vertex_memory;
    VkBuffer readback_buffer;
    VkDeviceMemory readback_memory;
    VkShaderModule vert_module;
    VkShaderModule frag_module;
    VkShaderModule text_vert_module;
    VkShaderModule text_frag_module;
    VkPipelineLayout pipeline_layout;
    VkPipeline pipeline;
    VkPipelineLayout text_pipeline_layout;
    VkPipeline text_pipeline;
    VkImage atlas_image;
    VkDeviceMemory atlas_memory;
    VkImageView atlas_view;
    VkSampler atlas_sampler;
    VkBuffer atlas_staging;
    VkDeviceMemory atlas_staging_memory;
    VkDescriptorSetLayout descriptor_layout;
    VkDescriptorPool descriptor_pool;
    VkDescriptorSet descriptor_set;
    VkImage image_texture_image;
    VkDeviceMemory image_texture_memory;
    VkImageView image_texture_view;
    VkSampler image_texture_sampler;
    VkBuffer image_texture_staging;
    VkDeviceMemory image_texture_staging_memory;
    VkDescriptorPool image_descriptor_pool;
    VkDescriptorSet image_descriptor_set;
    VkShaderModule image_vert_module;
    VkShaderModule image_frag_module;
    VkPipeline image_pipeline;
    void *mapped;
    VkFence fence;
    const char *vert_path;
    const char *frag_path;
    const char *text_vert_path;
    const char *text_frag_path;
    const char *image_vert_path;
    const char *image_frag_path;
} Context;

static int parse_scene(const char *path, Scene *scene)
{
    FILE *file;
    char line[2048];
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

        if (strcmp(directive, "atlas") == 0) {
            if (sscanf(line, "atlas %d %d %1023s", &scene->atlas_width,
                       &scene->atlas_height, scene->atlas_path) != 3 ||
                scene->atlas_width <= 0 || scene->atlas_height <= 0 ||
                scene->atlas_width > MAX_ATLAS_DIM ||
                scene->atlas_height > MAX_ATLAS_DIM) {
                fprintf(stderr,
                        "vulkan-error: line %d: atlas needs two dimensions in "
                        "1..%d and a path\n",
                        line_number, MAX_ATLAS_DIM);
                fclose(file);
                return 0;
            }
            scene->have_atlas = 1;
            continue;
        }

        if (strcmp(directive, "texture") == 0) {
            if (sscanf(line, "texture %d %d %1023s", &scene->texture_width,
                       &scene->texture_height, scene->texture_path) != 3 ||
                scene->texture_width <= 0 || scene->texture_height <= 0 ||
                scene->texture_width > MAX_ATLAS_DIM ||
                scene->texture_height > MAX_ATLAS_DIM) {
                fprintf(stderr,
                        "vulkan-error: line %d: texture needs two dimensions "
                        "in 1..%d and a path\n",
                        line_number, MAX_ATLAS_DIM);
                fclose(file);
                return 0;
            }
            scene->have_texture = 1;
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

        if (strcmp(directive, "glyph") == 0) {
            GlyphQuad *glyph;

            if (scene->glyph_count >= MAX_GLYPHS) {
                fprintf(stderr,
                        "vulkan-error: line %d: too many glyphs (max %d)\n",
                        line_number, MAX_GLYPHS);
                fclose(file);
                return 0;
            }
            glyph = &scene->glyphs[scene->glyph_count];
            if (sscanf(line,
                       "glyph %lf %lf %lf %lf %u %u %u %u %lf %lf %lf %lf",
                       &glyph->x, &glyph->y, &glyph->w, &glyph->h,
                       &glyph->r, &glyph->g, &glyph->b, &glyph->a,
                       &glyph->u0, &glyph->v0, &glyph->u1, &glyph->v1) != 12) {
                fprintf(stderr,
                        "vulkan-error: line %d: glyph needs x y w h r g b a "
                        "u0 v0 u1 v1\n",
                        line_number);
                fclose(file);
                return 0;
            }
            if (glyph->w <= 0.0 || glyph->h <= 0.0 || glyph->r > 255u ||
                glyph->g > 255u || glyph->b > 255u || glyph->a > 255u ||
                glyph->u0 < 0.0 || glyph->v0 < 0.0 || glyph->u1 > 1.0 ||
                glyph->v1 > 1.0 || glyph->u1 < glyph->u0 ||
                glyph->v1 < glyph->v0) {
                fprintf(stderr,
                        "vulkan-error: line %d: glyph bounds/UVs are invalid\n",
                        line_number);
                fclose(file);
                return 0;
            }
            scene->glyph_count++;
            continue;
        }

        if (strcmp(directive, "image") == 0) {
            ImageQuad *image;

            if (scene->image_count >= MAX_IMAGES) {
                fprintf(stderr,
                        "vulkan-error: line %d: too many images (max %d)\n",
                        line_number, MAX_IMAGES);
                fclose(file);
                return 0;
            }
            image = &scene->images[scene->image_count];
            {
                int matched = sscanf(line,
                                     "image %lf %lf %lf %lf %u %u %u %u %lf",
                                     &image->x, &image->y, &image->w,
                                     &image->h, &image->r, &image->g,
                                     &image->b, &image->a, &image->radius);
                if (matched == 8) {
                    image->radius = 0.0;
                } else if (matched != 9) {
                    fprintf(stderr,
                            "vulkan-error: line %d: image needs x y w h r g b "
                            "a [radius]\n",
                            line_number);
                    fclose(file);
                    return 0;
                }
            }
            if (image->w <= 0.0 || image->h <= 0.0 || image->r > 255u ||
                image->g > 255u || image->b > 255u || image->a > 255u ||
                image->radius < 0.0) {
                fprintf(stderr,
                        "vulkan-error: line %d: image bounds/colour/radius "
                        "are invalid\n",
                        line_number);
                fclose(file);
                return 0;
            }
            scene->image_count++;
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
    if (scene->rect_count == 0 && scene->glyph_count == 0 &&
        scene->image_count == 0) {
        fprintf(stderr,
                "vulkan-error: display list has no rectangles, images, or "
                "glyphs\n");
        return 0;
    }
    if (scene->glyph_count > 0 && !scene->have_atlas) {
        fprintf(stderr,
                "vulkan-error: glyph rendering requires an atlas line\n");
        return 0;
    }
    if (scene->image_count > 0 && !scene->have_texture) {
        fprintf(stderr,
                "vulkan-error: image rendering requires a texture line\n");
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

static double max_double(double a, double b) { return a > b ? a : b; }
static double min_double(double a, double b) { return a < b ? a : b; }

/* Build two triangles per visible rectangle, converting pixel space to NDC. */
static RectVertex *build_rect_vertices(const Scene *scene, uint32_t *out_count)
{
    RectVertex *vertices;
    uint32_t count = 0;

    vertices = calloc((size_t)scene->rect_count * 6u, sizeof(*vertices));
    if (vertices == NULL && scene->rect_count > 0) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        return NULL;
    }

    for (int i = 0; i < scene->rect_count; i++) {
        const Rect *rect = &scene->rects[i];
        double x0 = max_double(rect->x, 0.0);
        double y0 = max_double(rect->y, 0.0);
        double x1 = min_double(rect->x + rect->w, (double)scene->width);
        double y1 = min_double(rect->y + rect->h, (double)scene->height);
        float colour[4];
        float corners[4][2];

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
                RectVertex *vertex = &vertices[count++];
                vertex->position[0] = corners[order[v]][0];
                vertex->position[1] = corners[order[v]][1];
                memcpy(vertex->color, colour, sizeof(colour));
            }
        }
    }

    *out_count = count;
    return vertices;
}

/* Build one textured quad per glyph. The Go layout pass already clips glyph
 * quads to the text-run bounds; C additionally clips to the viewport and
 * adjusts UVs proportionally. */
static TextVertex *build_glyph_vertices(const Scene *scene, uint32_t *out_count)
{
    TextVertex *vertices;
    uint32_t count = 0;

    *out_count = 0;
    if (scene->glyph_count == 0) {
        return NULL;
    }

    vertices = calloc((size_t)scene->glyph_count * 6u, sizeof(*vertices));
    if (vertices == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        return NULL;
    }

    for (int i = 0; i < scene->glyph_count; i++) {
        const GlyphQuad *glyph = &scene->glyphs[i];
        double dx0 = glyph->x;
        double dy0 = glyph->y;
        double dx1 = glyph->x + glyph->w;
        double dy1 = glyph->y + glyph->h;
        double cx0 = max_double(dx0, 0.0);
        double cy0 = max_double(dy0, 0.0);
        double cx1 = min_double(dx1, (double)scene->width);
        double cy1 = min_double(dy1, (double)scene->height);
        double span_x = glyph->u1 - glyph->u0;
        double span_y = glyph->v1 - glyph->v0;
        double u0, v0, u1, v1;
        float colour[4];
        float corners[4][2];
        float uvs[4][2];

        if (cx1 <= cx0 || cy1 <= cy0) {
            continue;
        }

        u0 = glyph->u0 + span_x * ((cx0 - dx0) / glyph->w);
        u1 = glyph->u0 + span_x * ((cx1 - dx0) / glyph->w);
        v0 = glyph->v0 + span_y * ((cy0 - dy0) / glyph->h);
        v1 = glyph->v0 + span_y * ((cy1 - dy0) / glyph->h);

        colour[0] = channel_f(glyph->r);
        colour[1] = channel_f(glyph->g);
        colour[2] = channel_f(glyph->b);
        colour[3] = channel_f(glyph->a);

        corners[0][0] = (float)(cx0 / (double)scene->width * 2.0 - 1.0);
        corners[0][1] = (float)(cy0 / (double)scene->height * 2.0 - 1.0);
        corners[1][0] = (float)(cx1 / (double)scene->width * 2.0 - 1.0);
        corners[1][1] = corners[0][1];
        corners[2][0] = corners[0][0];
        corners[2][1] = (float)(cy1 / (double)scene->height * 2.0 - 1.0);
        corners[3][0] = corners[1][0];
        corners[3][1] = corners[2][1];

        uvs[0][0] = (float)u0;
        uvs[0][1] = (float)v0;
        uvs[1][0] = (float)u1;
        uvs[1][1] = (float)v0;
        uvs[2][0] = (float)u0;
        uvs[2][1] = (float)v1;
        uvs[3][0] = (float)u1;
        uvs[3][1] = (float)v1;

        {
            const int order[6] = {0, 1, 2, 1, 3, 2};
            for (int v = 0; v < 6; v++) {
                TextVertex *vertex = &vertices[count++];
                vertex->position[0] = corners[order[v]][0];
                vertex->position[1] = corners[order[v]][1];
                vertex->uv[0] = uvs[order[v]][0];
                vertex->uv[1] = uvs[order[v]][1];
                memcpy(vertex->color, colour, sizeof(colour));
            }
        }
    }

    *out_count = count;
    return vertices;
}

/* Build two triangles per visible image quad, UV 0..1 over the RGBA texture. */
static ImageVertex *build_image_vertices(const Scene *scene, uint32_t *out_count)
{
    ImageVertex *vertices;
    uint32_t count = 0;

    *out_count = 0;
    if (scene->image_count == 0) {
        return NULL;
    }

    vertices = calloc((size_t)scene->image_count * 6u, sizeof(*vertices));
    if (vertices == NULL) {
        fprintf(stderr, "vulkan-error: out of memory\n");
        return NULL;
    }

    for (int i = 0; i < scene->image_count; i++) {
        const ImageQuad *image = &scene->images[i];
        double dx0 = image->x;
        double dy0 = image->y;
        double dx1 = image->x + image->w;
        double dy1 = image->y + image->h;
        double cx0 = max_double(dx0, 0.0);
        double cy0 = max_double(dy0, 0.0);
        double cx1 = min_double(dx1, (double)scene->width);
        double cy1 = min_double(dy1, (double)scene->height);
        double u0, v0, u1, v1;
        float colour[4];
        float corners[4][2];
        float uvs[4][2];
        float locals[4][2];

        if (cx1 <= cx0 || cy1 <= cy0 || image->a == 0u) {
            continue;
        }

        u0 = (cx0 - dx0) / image->w;
        u1 = (cx1 - dx0) / image->w;
        v0 = (cy0 - dy0) / image->h;
        v1 = (cy1 - dy0) / image->h;

        colour[0] = channel_f(image->r);
        colour[1] = channel_f(image->g);
        colour[2] = channel_f(image->b);
        colour[3] = channel_f(image->a);

        corners[0][0] = (float)(cx0 / (double)scene->width * 2.0 - 1.0);
        corners[0][1] = (float)(cy0 / (double)scene->height * 2.0 - 1.0);
        corners[1][0] = (float)(cx1 / (double)scene->width * 2.0 - 1.0);
        corners[1][1] = corners[0][1];
        corners[2][0] = corners[0][0];
        corners[2][1] = (float)(cy1 / (double)scene->height * 2.0 - 1.0);
        corners[3][0] = corners[1][0];
        corners[3][1] = corners[2][1];

        uvs[0][0] = (float)u0;
        uvs[0][1] = (float)v0;
        uvs[1][0] = (float)u1;
        uvs[1][1] = (float)v0;
        uvs[2][0] = (float)u0;
        uvs[2][1] = (float)v1;
        uvs[3][0] = (float)u1;
        uvs[3][1] = (float)v1;

        locals[0][0] = (float)(cx0 - dx0);
        locals[0][1] = (float)(cy0 - dy0);
        locals[1][0] = (float)(cx1 - dx0);
        locals[1][1] = locals[0][1];
        locals[2][0] = locals[0][0];
        locals[2][1] = (float)(cy1 - dy0);
        locals[3][0] = locals[1][0];
        locals[3][1] = locals[2][1];

        {
            const int order[6] = {0, 1, 2, 1, 3, 2};
            for (int v = 0; v < 6; v++) {
                ImageVertex *vertex = &vertices[count++];
                vertex->position[0] = corners[order[v]][0];
                vertex->position[1] = corners[order[v]][1];
                vertex->uv[0] = uvs[order[v]][0];
                vertex->uv[1] = uvs[order[v]][1];
                memcpy(vertex->color, colour, sizeof(colour));
                vertex->local[0] = locals[order[v]][0];
                vertex->local[1] = locals[order[v]][1];
                vertex->size[0] = (float)image->w;
                vertex->size[1] = (float)image->h;
                vertex->radius = (float)image->radius;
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

static int create_graphics_pipeline(Context *ctx, VkShaderModule vert,
                                    VkShaderModule frag, VkPipelineLayout layout,
                                    VkVertexInputBindingDescription *binding,
                                    VkVertexInputAttributeDescription *attributes,
                                    uint32_t attribute_count,
                                    VkPipeline *out_pipeline)
{
    VkPipelineShaderStageCreateInfo stages[2];
    VkPipelineVertexInputStateCreateInfo vertex_input;
    VkPipelineInputAssemblyStateCreateInfo input_assembly;
    VkPipelineViewportStateCreateInfo viewport_state;
    VkPipelineRasterizationStateCreateInfo rasterizer;
    VkPipelineMultisampleStateCreateInfo multisample;
    VkPipelineColorBlendAttachmentState blend_attachment;
    VkPipelineColorBlendStateCreateInfo blend;
    VkDynamicState dynamic_states[2];
    VkPipelineDynamicStateCreateInfo dynamic;
    VkGraphicsPipelineCreateInfo pipeline_info;
    VkResult result;

    memset(stages, 0, sizeof(stages));
    stages[0].sType = VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO;
    stages[0].stage = VK_SHADER_STAGE_VERTEX_BIT;
    stages[0].module = vert;
    stages[0].pName = "main";
    stages[1].sType = VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO;
    stages[1].stage = VK_SHADER_STAGE_FRAGMENT_BIT;
    stages[1].module = frag;
    stages[1].pName = "main";

    memset(&vertex_input, 0, sizeof(vertex_input));
    vertex_input.sType =
        VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO;
    vertex_input.vertexBindingDescriptionCount = 1;
    vertex_input.pVertexBindingDescriptions = binding;
    vertex_input.vertexAttributeDescriptionCount = attribute_count;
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
    blend_attachment.dstAlphaBlendFactor =
        VK_BLEND_FACTOR_ONE_MINUS_SRC_ALPHA;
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
    pipeline_info.layout = layout;
    pipeline_info.renderPass = ctx->render_pass;
    pipeline_info.subpass = 0;

    result = vkCreateGraphicsPipelines(ctx->device, VK_NULL_HANDLE, 1,
                                       &pipeline_info, NULL, out_pipeline);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateGraphicsPipelines failed (%d)\n",
                (int)result);
        return 0;
    }
    return 1;
}

static int create_rect_pipeline(Context *ctx)
{
    VkPipelineLayoutCreateInfo layout_info;
    VkVertexInputBindingDescription binding;
    VkVertexInputAttributeDescription attributes[2];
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

    memset(&binding, 0, sizeof(binding));
    binding.binding = 0;
    binding.stride = sizeof(RectVertex);
    binding.inputRate = VK_VERTEX_INPUT_RATE_VERTEX;

    memset(attributes, 0, sizeof(attributes));
    attributes[0].location = 0;
    attributes[0].binding = 0;
    attributes[0].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[0].offset = offsetof(RectVertex, position);
    attributes[1].location = 1;
    attributes[1].binding = 0;
    attributes[1].format = VK_FORMAT_R32G32B32A32_SFLOAT;
    attributes[1].offset = offsetof(RectVertex, color);

    return create_graphics_pipeline(ctx, ctx->vert_module,
                                    ctx->frag_module, ctx->pipeline_layout,
                                    &binding, attributes, 2, &ctx->pipeline);
}

static int create_texture_pipeline_layout(Context *ctx)
{
    VkDescriptorSetLayoutBinding descriptor_binding;
    VkDescriptorSetLayoutCreateInfo descriptor_info;
    VkPipelineLayoutCreateInfo layout_info;
    VkResult result;

    memset(&descriptor_binding, 0, sizeof(descriptor_binding));
    descriptor_binding.binding = 0;
    descriptor_binding.descriptorType = VK_DESCRIPTOR_TYPE_COMBINED_IMAGE_SAMPLER;
    descriptor_binding.descriptorCount = 1;
    descriptor_binding.stageFlags = VK_SHADER_STAGE_FRAGMENT_BIT;

    memset(&descriptor_info, 0, sizeof(descriptor_info));
    descriptor_info.sType =
        VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO;
    descriptor_info.bindingCount = 1;
    descriptor_info.pBindings = &descriptor_binding;

    result = vkCreateDescriptorSetLayout(ctx->device, &descriptor_info, NULL,
                                         &ctx->descriptor_layout);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkCreateDescriptorSetLayout failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&layout_info, 0, sizeof(layout_info));
    layout_info.sType = VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO;
    layout_info.setLayoutCount = 1;
    layout_info.pSetLayouts = &ctx->descriptor_layout;
    result = vkCreatePipelineLayout(ctx->device, &layout_info, NULL,
                                    &ctx->text_pipeline_layout);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkCreatePipelineLayout(texture) failed (%d)\n",
                (int)result);
        return 0;
    }
    return 1;
}

static int create_text_pipeline(Context *ctx)
{
    VkVertexInputBindingDescription binding;
    VkVertexInputAttributeDescription attributes[3];

    if (!create_shader_module(ctx->device, ctx->text_vert_path,
                              &ctx->text_vert_module) ||
        !create_shader_module(ctx->device, ctx->text_frag_path,
                              &ctx->text_frag_module)) {
        return 0;
    }

    memset(&binding, 0, sizeof(binding));
    binding.binding = 0;
    binding.stride = sizeof(TextVertex);
    binding.inputRate = VK_VERTEX_INPUT_RATE_VERTEX;

    memset(attributes, 0, sizeof(attributes));
    attributes[0].location = 0;
    attributes[0].binding = 0;
    attributes[0].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[0].offset = offsetof(TextVertex, position);
    attributes[1].location = 1;
    attributes[1].binding = 0;
    attributes[1].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[1].offset = offsetof(TextVertex, uv);
    attributes[2].location = 2;
    attributes[2].binding = 0;
    attributes[2].format = VK_FORMAT_R32G32B32A32_SFLOAT;
    attributes[2].offset = offsetof(TextVertex, color);

    return create_graphics_pipeline(ctx, ctx->text_vert_module,
                                    ctx->text_frag_module,
                                    ctx->text_pipeline_layout, &binding,
                                    attributes, 3, &ctx->text_pipeline);
}

static int create_image_pipeline(Context *ctx)
{
    VkVertexInputBindingDescription binding;
    VkVertexInputAttributeDescription attributes[6];

    if (!create_shader_module(ctx->device, ctx->image_vert_path,
                              &ctx->image_vert_module) ||
        !create_shader_module(ctx->device, ctx->image_frag_path,
                              &ctx->image_frag_module)) {
        return 0;
    }

    memset(&binding, 0, sizeof(binding));
    binding.binding = 0;
    binding.stride = sizeof(ImageVertex);
    binding.inputRate = VK_VERTEX_INPUT_RATE_VERTEX;

    memset(attributes, 0, sizeof(attributes));
    attributes[0].location = 0;
    attributes[0].binding = 0;
    attributes[0].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[0].offset = offsetof(ImageVertex, position);
    attributes[1].location = 1;
    attributes[1].binding = 0;
    attributes[1].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[1].offset = offsetof(ImageVertex, uv);
    attributes[2].location = 2;
    attributes[2].binding = 0;
    attributes[2].format = VK_FORMAT_R32G32B32A32_SFLOAT;
    attributes[2].offset = offsetof(ImageVertex, color);
    attributes[3].location = 3;
    attributes[3].binding = 0;
    attributes[3].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[3].offset = offsetof(ImageVertex, local);
    attributes[4].location = 4;
    attributes[4].binding = 0;
    attributes[4].format = VK_FORMAT_R32G32_SFLOAT;
    attributes[4].offset = offsetof(ImageVertex, size);
    attributes[5].location = 5;
    attributes[5].binding = 0;
    attributes[5].format = VK_FORMAT_R32_SFLOAT;
    attributes[5].offset = offsetof(ImageVertex, radius);

    return create_graphics_pipeline(ctx, ctx->image_vert_module,
                                    ctx->image_frag_module,
                                    ctx->text_pipeline_layout, &binding,
                                    attributes, 6, &ctx->image_pipeline);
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

static int load_into_mapped(const char *path, void *dst, size_t expected)
{
    FILE *file;
    size_t read;

    file = fopen(path, "rb");
    if (file == NULL) {
        fprintf(stderr, "vulkan-error: cannot open atlas '%s'\n", path);
        return 0;
    }
    read = fread(dst, 1, expected, file);
    fclose(file);
    if (read != expected) {
        fprintf(stderr,
                "vulkan-error: atlas '%s' is shorter than the declared %zu "
                "bytes\n",
                path, expected);
        return 0;
    }
    return 1;
}

static int create_atlas_resources(Context *ctx, const Scene *scene)
{
    VkImageCreateInfo image_info;
    VkMemoryRequirements reqs;
    VkMemoryAllocateInfo alloc;
    VkImageViewCreateInfo view_info;
    VkSamplerCreateInfo sampler_info;
    VkDescriptorPoolSize pool_size;
    VkDescriptorPoolCreateInfo pool_info;
    VkDescriptorSetAllocateInfo set_alloc;
    VkDescriptorImageInfo image_info_desc;
    VkWriteDescriptorSet write;
    VkResult result;
    uint32_t memory_type = 0;
    size_t atlas_bytes =
        (size_t)scene->atlas_width * (size_t)scene->atlas_height;

    if (!create_buffer(ctx, (VkDeviceSize)atlas_bytes,
                       VK_BUFFER_USAGE_TRANSFER_SRC_BIT, &ctx->atlas_staging,
                       &ctx->atlas_staging_memory,
                       VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                           VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
        return 0;
    }
    result = vkMapMemory(ctx->device, ctx->atlas_staging_memory, 0,
                         VK_WHOLE_SIZE, 0, &ctx->mapped);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkMapMemory(atlas) failed (%d)\n",
                (int)result);
        return 0;
    }
    if (!load_into_mapped(scene->atlas_path, ctx->mapped, atlas_bytes)) {
        vkUnmapMemory(ctx->device, ctx->atlas_staging_memory);
        ctx->mapped = NULL;
        return 0;
    }
    vkUnmapMemory(ctx->device, ctx->atlas_staging_memory);
    ctx->mapped = NULL;

    memset(&image_info, 0, sizeof(image_info));
    image_info.sType = VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO;
    image_info.imageType = VK_IMAGE_TYPE_2D;
    image_info.format = VK_FORMAT_R8_UNORM;
    image_info.extent.width = (uint32_t)scene->atlas_width;
    image_info.extent.height = (uint32_t)scene->atlas_height;
    image_info.extent.depth = 1;
    image_info.mipLevels = 1;
    image_info.arrayLayers = 1;
    image_info.samples = VK_SAMPLE_COUNT_1_BIT;
    image_info.tiling = VK_IMAGE_TILING_OPTIMAL;
    image_info.usage =
        VK_IMAGE_USAGE_TRANSFER_DST_BIT | VK_IMAGE_USAGE_SAMPLED_BIT;
    image_info.sharingMode = VK_SHARING_MODE_EXCLUSIVE;
    image_info.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;

    result = vkCreateImage(ctx->device, &image_info, NULL, &ctx->atlas_image);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateImage(atlas) failed (%d)\n",
                (int)result);
        return 0;
    }

    vkGetImageMemoryRequirements(ctx->device, ctx->atlas_image, &reqs);
    if (!find_memory_type(ctx->physical_device, reqs.memoryTypeBits,
                          VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT, 0,
                          &memory_type)) {
        fprintf(stderr,
                "vulkan-error: no DEVICE_LOCAL memory type for atlas\n");
        return 0;
    }
    memset(&alloc, 0, sizeof(alloc));
    alloc.sType = VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO;
    alloc.allocationSize = reqs.size;
    alloc.memoryTypeIndex = memory_type;
    result = vkAllocateMemory(ctx->device, &alloc, NULL, &ctx->atlas_memory);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkAllocateMemory(atlas) failed (%d)\n",
                (int)result);
        return 0;
    }
    result = vkBindImageMemory(ctx->device, ctx->atlas_image,
                               ctx->atlas_memory, 0);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBindImageMemory(atlas) failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&view_info, 0, sizeof(view_info));
    view_info.sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO;
    view_info.image = ctx->atlas_image;
    view_info.viewType = VK_IMAGE_VIEW_TYPE_2D;
    view_info.format = VK_FORMAT_R8_UNORM;
    view_info.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    view_info.subresourceRange.baseMipLevel = 0;
    view_info.subresourceRange.levelCount = 1;
    view_info.subresourceRange.baseArrayLayer = 0;
    view_info.subresourceRange.layerCount = 1;
    result = vkCreateImageView(ctx->device, &view_info, NULL,
                               &ctx->atlas_view);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateImageView(atlas) failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&sampler_info, 0, sizeof(sampler_info));
    sampler_info.sType = VK_STRUCTURE_TYPE_SAMPLER_CREATE_INFO;
    sampler_info.magFilter = VK_FILTER_NEAREST;
    sampler_info.minFilter = VK_FILTER_NEAREST;
    sampler_info.mipmapMode = VK_SAMPLER_MIPMAP_MODE_NEAREST;
    sampler_info.addressModeU = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.addressModeV = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.addressModeW = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.maxLod = 0.0f;
    result = vkCreateSampler(ctx->device, &sampler_info, NULL,
                             &ctx->atlas_sampler);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateSampler failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&pool_size, 0, sizeof(pool_size));
    pool_size.type = VK_DESCRIPTOR_TYPE_COMBINED_IMAGE_SAMPLER;
    pool_size.descriptorCount = 1;
    memset(&pool_info, 0, sizeof(pool_info));
    pool_info.sType = VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO;
    pool_info.maxSets = 1;
    pool_info.poolSizeCount = 1;
    pool_info.pPoolSizes = &pool_size;
    result = vkCreateDescriptorPool(ctx->device, &pool_info, NULL,
                                    &ctx->descriptor_pool);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateDescriptorPool failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&set_alloc, 0, sizeof(set_alloc));
    set_alloc.sType = VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO;
    set_alloc.descriptorPool = ctx->descriptor_pool;
    set_alloc.descriptorSetCount = 1;
    set_alloc.pSetLayouts = &ctx->descriptor_layout;
    result = vkAllocateDescriptorSets(ctx->device, &set_alloc,
                                      &ctx->descriptor_set);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkAllocateDescriptorSets failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&image_info_desc, 0, sizeof(image_info_desc));
    image_info_desc.sampler = ctx->atlas_sampler;
    image_info_desc.imageView = ctx->atlas_view;
    image_info_desc.imageLayout = VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;

    memset(&write, 0, sizeof(write));
    write.sType = VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET;
    write.dstSet = ctx->descriptor_set;
    write.dstBinding = 0;
    write.descriptorCount = 1;
    write.descriptorType = VK_DESCRIPTOR_TYPE_COMBINED_IMAGE_SAMPLER;
    write.pImageInfo = &image_info_desc;
    vkUpdateDescriptorSets(ctx->device, 1, &write, 0, NULL);

    return 1;
}

static int create_image_resources(Context *ctx, const Scene *scene)
{
    VkImageCreateInfo image_info;
    VkMemoryRequirements reqs;
    VkMemoryAllocateInfo alloc;
    VkImageViewCreateInfo view_info;
    VkSamplerCreateInfo sampler_info;
    VkDescriptorPoolSize pool_size;
    VkDescriptorPoolCreateInfo pool_info;
    VkDescriptorSetAllocateInfo set_alloc;
    VkDescriptorImageInfo image_info_desc;
    VkWriteDescriptorSet write;
    VkResult result;
    uint32_t memory_type = 0;
    size_t texture_bytes = (size_t)scene->texture_width *
                           (size_t)scene->texture_height * 4u;

    if (!create_buffer(ctx, (VkDeviceSize)texture_bytes,
                       VK_BUFFER_USAGE_TRANSFER_SRC_BIT,
                       &ctx->image_texture_staging,
                       &ctx->image_texture_staging_memory,
                       VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                           VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
        return 0;
    }
    result = vkMapMemory(ctx->device, ctx->image_texture_staging_memory, 0,
                         VK_WHOLE_SIZE, 0, &ctx->mapped);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkMapMemory(image-texture) failed (%d)\n",
                (int)result);
        return 0;
    }
    if (!load_into_mapped(scene->texture_path, ctx->mapped, texture_bytes)) {
        vkUnmapMemory(ctx->device, ctx->image_texture_staging_memory);
        ctx->mapped = NULL;
        return 0;
    }
    vkUnmapMemory(ctx->device, ctx->image_texture_staging_memory);
    ctx->mapped = NULL;

    memset(&image_info, 0, sizeof(image_info));
    image_info.sType = VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO;
    image_info.imageType = VK_IMAGE_TYPE_2D;
    image_info.format = VK_FORMAT_R8G8B8A8_UNORM;
    image_info.extent.width = (uint32_t)scene->texture_width;
    image_info.extent.height = (uint32_t)scene->texture_height;
    image_info.extent.depth = 1;
    image_info.mipLevels = 1;
    image_info.arrayLayers = 1;
    image_info.samples = VK_SAMPLE_COUNT_1_BIT;
    image_info.tiling = VK_IMAGE_TILING_OPTIMAL;
    image_info.usage =
        VK_IMAGE_USAGE_TRANSFER_DST_BIT | VK_IMAGE_USAGE_SAMPLED_BIT;
    image_info.sharingMode = VK_SHARING_MODE_EXCLUSIVE;
    image_info.initialLayout = VK_IMAGE_LAYOUT_UNDEFINED;

    result = vkCreateImage(ctx->device, &image_info, NULL,
                           &ctx->image_texture_image);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateImage(texture) failed (%d)\n",
                (int)result);
        return 0;
    }

    vkGetImageMemoryRequirements(ctx->device, ctx->image_texture_image, &reqs);
    if (!find_memory_type(ctx->physical_device, reqs.memoryTypeBits,
                          VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT, 0,
                          &memory_type)) {
        fprintf(stderr,
                "vulkan-error: no DEVICE_LOCAL memory type for texture\n");
        return 0;
    }
    memset(&alloc, 0, sizeof(alloc));
    alloc.sType = VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO;
    alloc.allocationSize = reqs.size;
    alloc.memoryTypeIndex = memory_type;
    result = vkAllocateMemory(ctx->device, &alloc, NULL,
                              &ctx->image_texture_memory);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkAllocateMemory(texture) failed (%d)\n",
                (int)result);
        return 0;
    }
    result = vkBindImageMemory(ctx->device, ctx->image_texture_image,
                               ctx->image_texture_memory, 0);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkBindImageMemory(texture) failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&view_info, 0, sizeof(view_info));
    view_info.sType = VK_STRUCTURE_TYPE_IMAGE_VIEW_CREATE_INFO;
    view_info.image = ctx->image_texture_image;
    view_info.viewType = VK_IMAGE_VIEW_TYPE_2D;
    view_info.format = VK_FORMAT_R8G8B8A8_UNORM;
    view_info.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    view_info.subresourceRange.baseMipLevel = 0;
    view_info.subresourceRange.levelCount = 1;
    view_info.subresourceRange.baseArrayLayer = 0;
    view_info.subresourceRange.layerCount = 1;
    result = vkCreateImageView(ctx->device, &view_info, NULL,
                               &ctx->image_texture_view);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkCreateImageView(texture) failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&sampler_info, 0, sizeof(sampler_info));
    sampler_info.sType = VK_STRUCTURE_TYPE_SAMPLER_CREATE_INFO;
    sampler_info.magFilter = VK_FILTER_NEAREST;
    sampler_info.minFilter = VK_FILTER_NEAREST;
    sampler_info.mipmapMode = VK_SAMPLER_MIPMAP_MODE_NEAREST;
    sampler_info.addressModeU = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.addressModeV = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.addressModeW = VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_EDGE;
    sampler_info.maxLod = 0.0f;
    result = vkCreateSampler(ctx->device, &sampler_info, NULL,
                             &ctx->image_texture_sampler);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateSampler(texture) failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&pool_size, 0, sizeof(pool_size));
    pool_size.type = VK_DESCRIPTOR_TYPE_COMBINED_IMAGE_SAMPLER;
    pool_size.descriptorCount = 1;
    memset(&pool_info, 0, sizeof(pool_info));
    pool_info.sType = VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO;
    pool_info.maxSets = 1;
    pool_info.poolSizeCount = 1;
    pool_info.pPoolSizes = &pool_size;
    result = vkCreateDescriptorPool(ctx->device, &pool_info, NULL,
                                    &ctx->image_descriptor_pool);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkCreateDescriptorPool failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&set_alloc, 0, sizeof(set_alloc));
    set_alloc.sType = VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO;
    set_alloc.descriptorPool = ctx->image_descriptor_pool;
    set_alloc.descriptorSetCount = 1;
    set_alloc.pSetLayouts = &ctx->descriptor_layout;
    result = vkAllocateDescriptorSets(ctx->device, &set_alloc,
                                      &ctx->image_descriptor_set);
    if (result != VK_SUCCESS) {
        fprintf(stderr,
                "vulkan-error: vkAllocateDescriptorSets failed (%d)\n",
                (int)result);
        return 0;
    }

    memset(&image_info_desc, 0, sizeof(image_info_desc));
    image_info_desc.sampler = ctx->image_texture_sampler;
    image_info_desc.imageView = ctx->image_texture_view;
    image_info_desc.imageLayout = VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;

    memset(&write, 0, sizeof(write));
    write.sType = VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET;
    write.dstSet = ctx->image_descriptor_set;
    write.dstBinding = 0;
    write.descriptorCount = 1;
    write.descriptorType = VK_DESCRIPTOR_TYPE_COMBINED_IMAGE_SAMPLER;
    write.pImageInfo = &image_info_desc;
    vkUpdateDescriptorSets(ctx->device, 1, &write, 0, NULL);

    return 1;
}

static void record_image_texture_upload(VkCommandBuffer cmd, Context *ctx,
                                        const Scene *scene)
{
    VkImageMemoryBarrier barrier;
    VkBufferImageCopy copy;

    memset(&barrier, 0, sizeof(barrier));
    barrier.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
    barrier.oldLayout = VK_IMAGE_LAYOUT_UNDEFINED;
    barrier.newLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL;
    barrier.srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.image = ctx->image_texture_image;
    barrier.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    barrier.subresourceRange.baseMipLevel = 0;
    barrier.subresourceRange.levelCount = 1;
    barrier.subresourceRange.baseArrayLayer = 0;
    barrier.subresourceRange.layerCount = 1;
    barrier.dstAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    vkCmdPipelineBarrier(cmd, VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT,
                         VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, NULL, 0, NULL,
                         1, &barrier);

    memset(&copy, 0, sizeof(copy));
    copy.imageSubresource.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    copy.imageSubresource.mipLevel = 0;
    copy.imageSubresource.baseArrayLayer = 0;
    copy.imageSubresource.layerCount = 1;
    copy.imageExtent.width = (uint32_t)scene->texture_width;
    copy.imageExtent.height = (uint32_t)scene->texture_height;
    copy.imageExtent.depth = 1;
    vkCmdCopyBufferToImage(cmd, ctx->image_texture_staging,
                           ctx->image_texture_image,
                           VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, 1, &copy);

    memset(&barrier, 0, sizeof(barrier));
    barrier.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
    barrier.oldLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL;
    barrier.newLayout = VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;
    barrier.srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.image = ctx->image_texture_image;
    barrier.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    barrier.subresourceRange.baseMipLevel = 0;
    barrier.subresourceRange.levelCount = 1;
    barrier.subresourceRange.baseArrayLayer = 0;
    barrier.subresourceRange.layerCount = 1;
    barrier.srcAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    barrier.dstAccessMask = VK_ACCESS_SHADER_READ_BIT;
    vkCmdPipelineBarrier(cmd, VK_PIPELINE_STAGE_TRANSFER_BIT,
                         VK_PIPELINE_STAGE_FRAGMENT_SHADER_BIT, 0, 0, NULL, 0,
                         NULL, 1, &barrier);
}

static void record_atlas_upload(VkCommandBuffer cmd, Context *ctx,
                                const Scene *scene)
{
    VkImageMemoryBarrier barrier;
    VkBufferImageCopy copy;

    memset(&barrier, 0, sizeof(barrier));
    barrier.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
    barrier.oldLayout = VK_IMAGE_LAYOUT_UNDEFINED;
    barrier.newLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL;
    barrier.srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.image = ctx->atlas_image;
    barrier.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    barrier.subresourceRange.baseMipLevel = 0;
    barrier.subresourceRange.levelCount = 1;
    barrier.subresourceRange.baseArrayLayer = 0;
    barrier.subresourceRange.layerCount = 1;
    barrier.dstAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    vkCmdPipelineBarrier(cmd, VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT,
                         VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, NULL, 0, NULL,
                         1, &barrier);

    memset(&copy, 0, sizeof(copy));
    copy.imageSubresource.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    copy.imageSubresource.mipLevel = 0;
    copy.imageSubresource.baseArrayLayer = 0;
    copy.imageSubresource.layerCount = 1;
    copy.imageExtent.width = (uint32_t)scene->atlas_width;
    copy.imageExtent.height = (uint32_t)scene->atlas_height;
    copy.imageExtent.depth = 1;
    vkCmdCopyBufferToImage(cmd, ctx->atlas_staging, ctx->atlas_image,
                           VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, 1, &copy);

    memset(&barrier, 0, sizeof(barrier));
    barrier.sType = VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER;
    barrier.oldLayout = VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL;
    barrier.newLayout = VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL;
    barrier.srcQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.dstQueueFamilyIndex = VK_QUEUE_FAMILY_IGNORED;
    barrier.image = ctx->atlas_image;
    barrier.subresourceRange.aspectMask = VK_IMAGE_ASPECT_COLOR_BIT;
    barrier.subresourceRange.baseMipLevel = 0;
    barrier.subresourceRange.levelCount = 1;
    barrier.subresourceRange.baseArrayLayer = 0;
    barrier.subresourceRange.layerCount = 1;
    barrier.srcAccessMask = VK_ACCESS_TRANSFER_WRITE_BIT;
    barrier.dstAccessMask = VK_ACCESS_SHADER_READ_BIT;
    vkCmdPipelineBarrier(cmd, VK_PIPELINE_STAGE_TRANSFER_BIT,
                         VK_PIPELINE_STAGE_FRAGMENT_SHADER_BIT, 0, 0, NULL, 0,
                         NULL, 1, &barrier);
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
    RectVertex *rect_vertices = NULL;
    TextVertex *text_vertices = NULL;
    ImageVertex *image_vertices = NULL;
    uint32_t rect_vertex_count = 0;
    uint32_t text_vertex_count = 0;
    uint32_t image_vertex_count = 0;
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

    if (argc != 9) {
        fprintf(stderr,
                "vulkan-error: usage: %s <display-list> <vert.spv> <frag.spv> "
                "<text-vert.spv> <text-frag.spv> <image-vert.spv> "
                "<image-frag.spv> <out.rgba>\n",
                argv[0]);
        return 1;
    }
    display_list_path = argv[1];
    output_path = argv[8];

    memset(&ctx, 0, sizeof(ctx));
    ctx.vert_path = argv[2];
    ctx.frag_path = argv[3];
    ctx.text_vert_path = argv[4];
    ctx.text_frag_path = argv[5];
    ctx.image_vert_path = argv[6];
    ctx.image_frag_path = argv[7];

    if (!parse_scene(display_list_path, &scene)) {
        return 1;
    }

    rect_vertices = build_rect_vertices(&scene, &rect_vertex_count);
    if (rect_vertices == NULL && rect_vertex_count > 0) {
        goto cleanup;
    }
    if (scene.glyph_count > 0) {
        text_vertices = build_glyph_vertices(&scene, &text_vertex_count);
        if (text_vertices == NULL && text_vertex_count > 0) {
            goto cleanup;
        }
    }
    if (scene.image_count > 0) {
        image_vertices = build_image_vertices(&scene, &image_vertex_count);
        if (image_vertices == NULL && image_vertex_count > 0) {
            goto cleanup;
        }
    }
    if (rect_vertex_count == 0 && text_vertex_count == 0 &&
        image_vertex_count == 0) {
        fprintf(stderr,
                "vulkan-error: every rectangle, image, and glyph was clipped "
                "away; nothing to draw\n");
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
            rc = EXIT_SKIP;
            goto cleanup;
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

    if (!create_rect_pipeline(&ctx)) {
        goto cleanup;
    }

    /* ---- Host-visible vertex and readback buffers ---- */
    if (rect_vertex_count > 0) {
        if (!create_buffer(&ctx,
                           (VkDeviceSize)rect_vertex_count *
                               sizeof(RectVertex),
                           VK_BUFFER_USAGE_VERTEX_BUFFER_BIT,
                           &ctx.vertex_buffer, &ctx.vertex_memory,
                           VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                               VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
            goto cleanup;
        }
        result = vkMapMemory(ctx.device, ctx.vertex_memory, 0, VK_WHOLE_SIZE,
                             0, &ctx.mapped);
        if (result != VK_SUCCESS) {
            fprintf(stderr, "vulkan-error: vkMapMemory(vertex) failed (%d)\n",
                    (int)result);
            goto cleanup;
        }
        memcpy(ctx.mapped, rect_vertices,
               (size_t)rect_vertex_count * sizeof(RectVertex));
        vkUnmapMemory(ctx.device, ctx.vertex_memory);
        ctx.mapped = NULL;
    }

    if (text_vertex_count > 0 || image_vertex_count > 0) {
        if (!create_texture_pipeline_layout(&ctx)) {
            goto cleanup;
        }
    }

    if (text_vertex_count > 0) {
        if (!create_text_pipeline(&ctx)) {
            goto cleanup;
        }
        if (!create_atlas_resources(&ctx, &scene)) {
            goto cleanup;
        }
        if (!create_buffer(&ctx,
                           (VkDeviceSize)text_vertex_count *
                               sizeof(TextVertex),
                           VK_BUFFER_USAGE_VERTEX_BUFFER_BIT,
                           &ctx.text_vertex_buffer, &ctx.text_vertex_memory,
                           VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                               VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
            goto cleanup;
        }
        result = vkMapMemory(ctx.device, ctx.text_vertex_memory, 0,
                             VK_WHOLE_SIZE, 0, &ctx.mapped);
        if (result != VK_SUCCESS) {
            fprintf(stderr,
                    "vulkan-error: vkMapMemory(text-vertex) failed (%d)\n",
                    (int)result);
            goto cleanup;
        }
        memcpy(ctx.mapped, text_vertices,
               (size_t)text_vertex_count * sizeof(TextVertex));
        vkUnmapMemory(ctx.device, ctx.text_vertex_memory);
        ctx.mapped = NULL;
    }

    if (image_vertex_count > 0) {
        if (!create_image_pipeline(&ctx)) {
            goto cleanup;
        }
        if (!create_image_resources(&ctx, &scene)) {
            goto cleanup;
        }
        if (!create_buffer(&ctx,
                           (VkDeviceSize)image_vertex_count *
                               sizeof(ImageVertex),
                           VK_BUFFER_USAGE_VERTEX_BUFFER_BIT,
                           &ctx.image_vertex_buffer, &ctx.image_vertex_memory,
                           VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT |
                               VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) {
            goto cleanup;
        }
        result = vkMapMemory(ctx.device, ctx.image_vertex_memory, 0,
                             VK_WHOLE_SIZE, 0, &ctx.mapped);
        if (result != VK_SUCCESS) {
            fprintf(stderr,
                    "vulkan-error: vkMapMemory(image-vertex) failed (%d)\n",
                    (int)result);
            goto cleanup;
        }
        memcpy(ctx.mapped, image_vertices,
               (size_t)image_vertex_count * sizeof(ImageVertex));
        vkUnmapMemory(ctx.device, ctx.image_vertex_memory);
        ctx.mapped = NULL;
    }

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

    /* ---- Record: texture uploads, clear, draw rects, images, text, copy ---- */
    memset(&begin_info, 0, sizeof(begin_info));
    begin_info.sType = VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO;
    begin_info.flags = VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT;

    result = vkBeginCommandBuffer(ctx.command_buffer, &begin_info);
    if (result != VK_SUCCESS) {
        fprintf(stderr, "vulkan-error: vkBeginCommandBuffer failed (%d)\n",
                (int)result);
        goto cleanup;
    }

    if (text_vertex_count > 0) {
        record_atlas_upload(ctx.command_buffer, &ctx, &scene);
    }
    if (image_vertex_count > 0) {
        record_image_texture_upload(ctx.command_buffer, &ctx, &scene);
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

    if (rect_vertex_count > 0) {
        vkCmdBindPipeline(ctx.command_buffer, VK_PIPELINE_BIND_POINT_GRAPHICS,
                          ctx.pipeline);
        vkCmdBindVertexBuffers(ctx.command_buffer, 0, 1, &ctx.vertex_buffer,
                               &vertex_offset);
        vkCmdDraw(ctx.command_buffer, rect_vertex_count, 1, 0, 0);
    }

    if (image_vertex_count > 0) {
        vkCmdBindPipeline(ctx.command_buffer, VK_PIPELINE_BIND_POINT_GRAPHICS,
                          ctx.image_pipeline);
        vkCmdBindDescriptorSets(ctx.command_buffer,
                                VK_PIPELINE_BIND_POINT_GRAPHICS,
                                ctx.text_pipeline_layout, 0, 1,
                                &ctx.image_descriptor_set, 0, NULL);
        vkCmdBindVertexBuffers(ctx.command_buffer, 0, 1,
                               &ctx.image_vertex_buffer, &vertex_offset);
        vkCmdDraw(ctx.command_buffer, image_vertex_count, 1, 0, 0);
    }

    if (text_vertex_count > 0) {
        vkCmdBindPipeline(ctx.command_buffer, VK_PIPELINE_BIND_POINT_GRAPHICS,
                          ctx.text_pipeline);
        vkCmdBindDescriptorSets(ctx.command_buffer,
                                VK_PIPELINE_BIND_POINT_GRAPHICS,
                                ctx.text_pipeline_layout, 0, 1,
                                &ctx.descriptor_set, 0, NULL);
        vkCmdBindVertexBuffers(ctx.command_buffer, 0, 1,
                               &ctx.text_vertex_buffer, &vertex_offset);
        vkCmdDraw(ctx.command_buffer, text_vertex_count, 1, 0, 0);
    }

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
        printf("vulkan-displaylist-ok size=%dx%d rects=%d vertices=%u glyphs=%d "
               "text_vertices=%u images=%d image_vertices=%u "
               "hash=%016llx format=VK_FORMAT_R8G8B8A8_UNORM\n",
               scene.width, scene.height, scene.rect_count,
               (unsigned)rect_vertex_count, scene.glyph_count,
               (unsigned)text_vertex_count, scene.image_count,
               (unsigned)image_vertex_count, (unsigned long long)hash);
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
        if (ctx.image_pipeline != VK_NULL_HANDLE) {
            vkDestroyPipeline(ctx.device, ctx.image_pipeline, NULL);
        }
        if (ctx.text_pipeline != VK_NULL_HANDLE) {
            vkDestroyPipeline(ctx.device, ctx.text_pipeline, NULL);
        }
        if (ctx.text_pipeline_layout != VK_NULL_HANDLE) {
            vkDestroyPipelineLayout(ctx.device, ctx.text_pipeline_layout, NULL);
        }
        if (ctx.pipeline != VK_NULL_HANDLE) {
            vkDestroyPipeline(ctx.device, ctx.pipeline, NULL);
        }
        if (ctx.pipeline_layout != VK_NULL_HANDLE) {
            vkDestroyPipelineLayout(ctx.device, ctx.pipeline_layout, NULL);
        }
        if (ctx.image_descriptor_pool != VK_NULL_HANDLE) {
            vkDestroyDescriptorPool(ctx.device, ctx.image_descriptor_pool, NULL);
        }
        if (ctx.descriptor_pool != VK_NULL_HANDLE) {
            vkDestroyDescriptorPool(ctx.device, ctx.descriptor_pool, NULL);
        }
        if (ctx.descriptor_layout != VK_NULL_HANDLE) {
            vkDestroyDescriptorSetLayout(ctx.device, ctx.descriptor_layout,
                                         NULL);
        }
        if (ctx.image_texture_sampler != VK_NULL_HANDLE) {
            vkDestroySampler(ctx.device, ctx.image_texture_sampler, NULL);
        }
        if (ctx.image_texture_view != VK_NULL_HANDLE) {
            vkDestroyImageView(ctx.device, ctx.image_texture_view, NULL);
        }
        if (ctx.image_texture_image != VK_NULL_HANDLE) {
            vkDestroyImage(ctx.device, ctx.image_texture_image, NULL);
        }
        if (ctx.image_texture_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.image_texture_memory, NULL);
        }
        if (ctx.atlas_sampler != VK_NULL_HANDLE) {
            vkDestroySampler(ctx.device, ctx.atlas_sampler, NULL);
        }
        if (ctx.atlas_view != VK_NULL_HANDLE) {
            vkDestroyImageView(ctx.device, ctx.atlas_view, NULL);
        }
        if (ctx.atlas_image != VK_NULL_HANDLE) {
            vkDestroyImage(ctx.device, ctx.atlas_image, NULL);
        }
        if (ctx.atlas_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.atlas_memory, NULL);
        }
        if (ctx.text_frag_module != VK_NULL_HANDLE) {
            vkDestroyShaderModule(ctx.device, ctx.text_frag_module, NULL);
        }
        if (ctx.text_vert_module != VK_NULL_HANDLE) {
            vkDestroyShaderModule(ctx.device, ctx.text_vert_module, NULL);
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
        if (ctx.text_vertex_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.text_vertex_buffer, NULL);
        }
        if (ctx.text_vertex_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.text_vertex_memory, NULL);
        }
        if (ctx.image_vertex_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.image_vertex_buffer, NULL);
        }
        if (ctx.image_vertex_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.image_vertex_memory, NULL);
        }
        if (ctx.vertex_buffer != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.vertex_buffer, NULL);
        }
        if (ctx.vertex_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.vertex_memory, NULL);
        }
        if (ctx.atlas_staging != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.atlas_staging, NULL);
        }
        if (ctx.atlas_staging_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.atlas_staging_memory, NULL);
        }
        if (ctx.image_texture_staging != VK_NULL_HANDLE) {
            vkDestroyBuffer(ctx.device, ctx.image_texture_staging, NULL);
        }
        if (ctx.image_texture_staging_memory != VK_NULL_HANDLE) {
            vkFreeMemory(ctx.device, ctx.image_texture_staging_memory, NULL);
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
    free(rect_vertices);
    free(text_vertices);
    free(image_vertices);
    free(physical_devices);
    free(queue_families);
    return rc;
}
