package render

import (
	"image"
	"image/color"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
	nilrender "github.com/joysriramsarkar/nilLang/pkg/nilui/render"
)

// DisplayListOptions is an alias for PaintOptions. A display list is built by
// the same tree walk that paints a software frame, so the colour and font
// defaults are identical.
type DisplayListOptions = PaintOptions

// BuildDisplayList walks a laid-out widget tree and records the draw commands as
// a canonical NilLang display list. It is the software-to-display-list adapter:
// no GPU driver is involved and no Vulkan/Metal claim is made.
//
// Corner radius and stroke information that the canonical Cmd representation
// cannot express are intentionally flattened to rectangles. Unknown widget
// types behave exactly as in PaintTree (transparent containers). A nil tree
// yields an empty list.
func BuildDisplayList(root *engine.WidgetNode, opts DisplayListOptions) (*nilrender.DisplayList, error) {
	capture := &displayListRenderer{list: &nilrender.DisplayList{}}
	if err := capture.BeginFrame(0, 0); err != nil {
		return nil, err
	}
	if err := PaintTree(capture, root, opts); err != nil {
		return nil, err
	}
	if _, err := capture.EndFrame(); err != nil {
		return nil, err
	}
	return capture.list, nil
}

// RenderDisplayList executes a display list on a real software surface. It is a
// deterministic CPU rasteriser; callers that need a GPU present path must
// supply their own backend.
func RenderDisplayList(list *nilrender.DisplayList, width, height int) *nilrender.Surface {
	surface := nilrender.NewSurface(width, height)
	if list != nil {
		surface.Execute(list)
	}
	return surface
}

// displayListRenderer implements Renderer by appending canonical display-list
// commands instead of rasterising pixels.
type displayListRenderer struct {
	list   *nilrender.DisplayList
	active bool
	width  int
	height int
}

var _ Renderer = (*displayListRenderer)(nil)

func (r *displayListRenderer) BeginFrame(width, height int) error {
	r.active = true
	r.width = width
	r.height = height
	r.list.Clear()
	return nil
}

func (r *displayListRenderer) EndFrame() (*Frame, error) {
	if !r.active {
		return nil, ErrNoActiveFrame
	}
	r.active = false
	return &Frame{
		Width:     r.width,
		Height:    r.height,
		DrawCalls: len(r.list.Cmds),
	}, nil
}

func (r *displayListRenderer) DrawRect(rect engine.Rect, style Style) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	fill := style.Fill
	if fill == nil {
		fill = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}
	rgba := toRGBA(fill)
	r.list.Push(nilrender.Cmd{
		Kind: "rect",
		X:    rect.X,
		Y:    rect.Y,
		W:    rect.Width,
		H:    rect.Height,
		R:    rgba.R,
		G:    rgba.G,
		B:    rgba.B,
		A:    rgba.A,
	})
	return nil
}

func (r *displayListRenderer) DrawText(text string, style TextStyle, bounds engine.Rect) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	fill := style.Color
	if fill == nil {
		fill = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}
	rgba := toRGBA(fill)
	r.list.Push(nilrender.Cmd{
		Kind: "text",
		X:    bounds.X,
		Y:    bounds.Y,
		W:    bounds.Width,
		H:    bounds.Height,
		R:    rgba.R,
		G:    rgba.G,
		B:    rgba.B,
		A:    rgba.A,
		Text: text,
	})
	return nil
}

func (r *displayListRenderer) DrawImage(_ image.Image, bounds engine.Rect) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	return r.pushPlaceholder(bounds, Style{})
}

func (r *displayListRenderer) DrawImagePlaceholder(bounds engine.Rect, style Style) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	return r.pushPlaceholder(bounds, style)
}

func (r *displayListRenderer) pushPlaceholder(bounds engine.Rect, style Style) error {
	fill := style.Fill
	if fill == nil {
		fill = color.RGBA{R: 229, G: 229, B: 234, A: 255}
	}
	rgba := toRGBA(fill)
	r.list.Push(nilrender.Cmd{
		Kind: "rect",
		X:    bounds.X,
		Y:    bounds.Y,
		W:    bounds.Width,
		H:    bounds.Height,
		R:    rgba.R,
		G:    rgba.G,
		B:    rgba.B,
		A:    rgba.A,
	})
	return nil
}

func (r *displayListRenderer) requireActive() error {
	if r == nil || !r.active {
		return ErrNoActiveFrame
	}
	return nil
}

func toRGBA(c color.Color) color.RGBA {
	if c == nil {
		return color.RGBA{A: 255}
	}
	r, g, b, a := c.RGBA()
	return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}
}
