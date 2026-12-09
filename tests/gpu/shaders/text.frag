#version 450

// Text fragment shader: sample the R8 glyph-atlas texture and combine it with
// the per-run text colour. The atlas is binary (basicfont masks), and the
// sampler uses nearest filtering, so lit texels produce the exact text colour
// and blank texels produce zero alpha.

layout(set = 0, binding = 0) uniform sampler2D glyph_atlas;

layout(location = 0) in vec2 frag_uv;
layout(location = 1) in vec4 frag_color;

layout(location = 0) out vec4 out_color;

void main() {
    float coverage = texture(glyph_atlas, frag_uv).r;
    out_color = vec4(frag_color.rgb, frag_color.a * coverage);
}
