#version 450

// Rounded image vertex shader. Position/UV/colour are the textured quad, while
// local/size/radius let the fragment shader compute a rounded-rectangle SDF in
// pixel space. This is geometry-based clipping, not a pre-baked alpha mask.

layout(location = 0) in vec2 in_position;
layout(location = 1) in vec2 in_uv;
layout(location = 2) in vec4 in_color;
layout(location = 3) in vec2 in_local;
layout(location = 4) in vec2 in_size;
layout(location = 5) in float in_radius;

layout(location = 0) out vec2 frag_uv;
layout(location = 1) out vec4 frag_color;
layout(location = 2) out vec2 frag_local;
layout(location = 3) out vec2 frag_size;
layout(location = 4) out float frag_radius;

void main() {
    frag_uv = in_uv;
    frag_color = in_color;
    frag_local = in_local;
    frag_size = in_size;
    frag_radius = in_radius;
    gl_Position = vec4(in_position, 0.0, 1.0);
}
