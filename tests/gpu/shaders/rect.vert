#version 450

// Offscreen display-list vertex shader.
//
// The CPU converts display-list pixel coordinates to normalised device
// coordinates before uploading the vertex buffer. Keeping the transform on the
// CPU avoids a uniform buffer/push constant and keeps this proof small; it is
// still a real programmable graphics pipeline (shader modules + vertex input +
// rasteriser), not vkCmdClearAttachments.

layout(location = 0) in vec2 in_position;
layout(location = 1) in vec4 in_color;

layout(location = 0) out vec4 frag_color;

void main() {
    frag_color = in_color;
    gl_Position = vec4(in_position, 0.0, 1.0);
}
