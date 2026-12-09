#version 450

// Text vertex shader for the offscreen bitmap-font atlas pipeline.
//
// Each glyph is a quad with a UV rectangle into the R8 font atlas. The CPU
// converts display-list pixel coordinates to Vulkan NDC and passes the text
// colour per vertex.

layout(location = 0) in vec2 in_position;
layout(location = 1) in vec2 in_uv;
layout(location = 2) in vec4 in_color;

layout(location = 0) out vec2 frag_uv;
layout(location = 1) out vec4 frag_color;

void main() {
    frag_uv = in_uv;
    frag_color = in_color;
    gl_Position = vec4(in_position, 0.0, 1.0);
}
