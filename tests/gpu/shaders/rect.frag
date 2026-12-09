#version 450

// Offscreen display-list fragment shader: emit the interpolated vertex colour.
// Rectangles are flat-coloured quads, so interpolation is constant across each
// primitive.

layout(location = 0) in vec4 frag_color;
layout(location = 0) out vec4 out_color;

void main() {
    out_color = frag_color;
}
