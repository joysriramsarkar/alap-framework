#version 450

// Image/texture fragment shader for the offscreen display-list renderer.
// Samples an RGBA8 texture and applies the per-quad tint colour. The Go test
// uses opaque white so the exact source texel values are preserved.

layout(set = 0, binding = 0) uniform sampler2D image_texture;

layout(location = 0) in vec2 frag_uv;
layout(location = 1) in vec4 frag_color;

layout(location = 0) out vec4 out_color;

void main() {
    vec4 texel = texture(image_texture, frag_uv);
    out_color = texel * frag_color;
}
