#version 450

// Rounded image fragment shader. Samples an RGBA8 texture, applies the tint
// colour, and discards fragments outside a rounded-rectangle SDF computed in
// pixel space. This proves rounded clipping in the shader, not via a pre-baked
// alpha mask.

layout(set = 0, binding = 0) uniform sampler2D image_texture;

layout(location = 0) in vec2 frag_uv;
layout(location = 1) in vec4 frag_color;
layout(location = 2) in vec2 frag_local;
layout(location = 3) in vec2 frag_size;
layout(location = 4) in float frag_radius;

layout(location = 0) out vec4 out_color;

void main() {
    float radius = min(frag_radius, min(frag_size.x, frag_size.y) * 0.5);
    vec2 p = frag_local - frag_size * 0.5;
    vec2 q = abs(p) - (frag_size * 0.5 - vec2(radius));
    float distance = length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - radius;
    if (distance > 0.0) {
        discard;
    }

    vec4 texel = texture(image_texture, frag_uv);
    out_color = texel * frag_color;
}
