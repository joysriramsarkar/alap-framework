package render

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

// Style describes how a rectangular region is painted by a Renderer.
//
// The zero value is valid: it paints an opaque black fill with no stroke. Use
// DefaultStyle for explicit defaults that are resilient to future field
// additions. A nil Fill is normalised to black; a nil Stroke disables stroking.
type Style struct {
	Fill         color.Color
	Stroke       color.Color
	StrokeWidth  float64
	CornerRadius float64
}

// DefaultStyle returns the default rectangle style used by renderers.
func DefaultStyle() Style {
	return Style{
		Fill:        color.RGBA{R: 0, G: 0, B: 0, A: 255},
		StrokeWidth: 1,
	}
}

// normalized fills in zero-value defaults while preserving explicit colours.
func (s Style) normalized() Style {
	if s.Fill == nil {
		s.Fill = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}
	if s.StrokeWidth <= 0 {
		s.StrokeWidth = 1
	}
	if s.CornerRadius < 0 {
		s.CornerRadius = 0
	}
	return s
}

// TextAlign controls the horizontal alignment of text inside its bounds.
type TextAlign int

const (
	AlignLeft TextAlign = iota
	AlignCenter
	AlignRight
)

// DefaultFontSize is the font size used when a TextStyle does not specify one.
const DefaultFontSize = 14.0

// TextStyle describes how glyphs are painted by a Renderer.
//
// The zero value is valid. FontFamily and Bold/Italic are accepted for backend
// parity but the software fallback uses a single built-in bitmap font.
type TextStyle struct {
	Color      color.Color
	FontSize   float64
	FontFamily string
	Bold       bool
	Italic     bool
	Align      TextAlign
}

// DefaultTextStyle returns the default text style used by renderers.
func DefaultTextStyle() TextStyle {
	return TextStyle{
		Color:    color.RGBA{R: 0, G: 0, B: 0, A: 255},
		FontSize: DefaultFontSize,
		Align:    AlignLeft,
	}
}

// normalized fills in zero-value defaults.
func (s TextStyle) normalized() TextStyle {
	if s.Color == nil {
		s.Color = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}
	if s.FontSize <= 0 {
		s.FontSize = DefaultFontSize
	}
	if s.Align < AlignLeft || s.Align > AlignRight {
		s.Align = AlignLeft
	}
	return s
}

// Frame is the output of a completed renderer frame.
type Frame struct {
	Width     int
	Height    int
	Image     *image.RGBA
	DrawCalls int
}

// Empty reports whether the frame contains no draw commands.
func (f *Frame) Empty() bool {
	return f == nil || f.DrawCalls == 0
}

// Bounds returns the frame's pixel bounds.
func (f *Frame) Bounds() image.Rectangle {
	if f == nil {
		return image.Rectangle{}
	}
	return image.Rect(0, 0, f.Width, f.Height)
}

// Renderer is the backend contract for drawing a single UI frame.
//
// A frame must be opened with BeginFrame, may contain any number of draw calls,
// and must be completed with EndFrame. Draw calls outside a frame return
// ErrNoActiveFrame. Implementations may be reused for successive frames.
type Renderer interface {
	BeginFrame(width, height int) error
	DrawRect(rect engine.Rect, style Style) error
	DrawText(text string, style TextStyle, bounds engine.Rect) error
	DrawImage(img image.Image, bounds engine.Rect) error
	DrawImagePlaceholder(bounds engine.Rect, style Style) error
	EndFrame() (*Frame, error)
}

// Frame lifecycle errors.
var (
	ErrNilRenderer        = errors.New("render: nil renderer")
	ErrFrameAlreadyActive = errors.New("render: frame already active")
	ErrNoActiveFrame      = errors.New("render: no active frame")
)

// SoftwareRenderer is a CPU-backed Renderer built on top of Canvas.
//
// It deliberately keeps the existing Canvas API intact so existing callers can
// continue to draw directly. SoftwareRenderer adds explicit frame lifecycle and
// clipping on top of the same raster surface.
type SoftwareRenderer struct {
	canvas    *Canvas
	active    bool
	drawCalls int
}

var _ Renderer = (*SoftwareRenderer)(nil)

// NewSoftwareRenderer returns a software renderer with no active frame.
func NewSoftwareRenderer() *SoftwareRenderer {
	return &SoftwareRenderer{}
}

// NewSoftwareRendererWithCanvas returns a software renderer that adopts canvas.
// The canvas is replaced when the next frame begins.
func NewSoftwareRendererWithCanvas(canvas *Canvas) *SoftwareRenderer {
	if canvas == nil {
		canvas = NewCanvas(0, 0)
	}
	return &SoftwareRenderer{canvas: canvas}
}

// Canvas returns the surface used by the current or most recent frame.
func (r *SoftwareRenderer) Canvas() *Canvas {
	if r == nil {
		return nil
	}
	return r.canvas
}

// BeginFrame starts a new frame and resets the render surface.
func (r *SoftwareRenderer) BeginFrame(width, height int) error {
	if r == nil {
		return ErrNilRenderer
	}
	if r.active {
		return ErrFrameAlreadyActive
	}
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	r.canvas = NewCanvas(width, height)
	r.active = true
	r.drawCalls = 0
	return nil
}

// EndFrame completes the active frame and returns a snapshot of its pixels.
//
// The returned image is a copy: starting another frame will not mutate it.
func (r *SoftwareRenderer) EndFrame() (*Frame, error) {
	if r == nil {
		return nil, ErrNilRenderer
	}
	if !r.active {
		return nil, ErrNoActiveFrame
	}
	canvas := r.canvas
	if canvas == nil {
		canvas = NewCanvas(0, 0)
	}
	snapshot := image.NewRGBA(canvas.Img.Bounds())
	draw.Draw(snapshot, snapshot.Bounds(), canvas.Img, canvas.Img.Bounds().Min, draw.Src)

	frame := &Frame{
		Width:     canvas.Width,
		Height:    canvas.Height,
		Image:     snapshot,
		DrawCalls: r.drawCalls,
	}
	r.active = false
	r.drawCalls = 0
	return frame, nil
}

// requireActive validates the frame lifecycle before a draw call.
func (r *SoftwareRenderer) requireActive() error {
	if r == nil {
		return ErrNilRenderer
	}
	if !r.active {
		return ErrNoActiveFrame
	}
	return nil
}

// DrawRect paints a rectangle, clipping it to the frame surface.
func (r *SoftwareRenderer) DrawRect(rect engine.Rect, style Style) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	b, ok := sanitizeRect(rect)
	if !ok {
		return nil
	}
	b, ok = clipToCanvas(r.canvas, b)
	if !ok {
		return nil
	}

	style = style.normalized()
	radius := math.Min(style.CornerRadius, math.Min(b.Width, b.Height)/2)
	if radius > 0 {
		r.canvas.DrawRoundedRect(b, radius, style.Fill)
	} else {
		r.canvas.DrawRect(b, style.Fill)
	}
	if style.Stroke != nil {
		r.strokeRect(b, style.StrokeWidth, style.Stroke)
	}
	r.drawCalls++
	return nil
}

// DrawText paints text inside bounds using the software bitmap font. Text that
// falls outside bounds or the frame surface is clipped. Newlines start a new
// line; word wrapping is intentionally not implemented.
func (r *SoftwareRenderer) DrawText(text string, style TextStyle, bounds engine.Rect) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	b, ok := sanitizeRect(bounds)
	if !ok {
		return nil
	}
	clip, ok := clipToCanvas(r.canvas, b)
	if !ok {
		return nil
	}

	style = style.normalized()
	scale := int(math.Round(style.FontSize / 7))
	if scale < 1 {
		scale = 1
	}
	advance := 4 * scale
	lineHeight := 7 * scale
	clipPixels := clip

	for lineIndex, line := range strings.Split(text, "\n") {
		runes := []rune(line)
		lineWidth := len(runes)*advance - scale
		if lineWidth < 0 {
			lineWidth = 0
		}

		x := b.X
		switch style.Align {
		case AlignCenter:
			x = b.X + (b.Width-float64(lineWidth))/2
		case AlignRight:
			x = b.X + b.Width - float64(lineWidth)
		}
		y := b.Y + float64(lineIndex*lineHeight)
		if y >= clipPixels.Y+clipPixels.Height {
			break
		}

		for _, rn := range runes {
			if x >= clipPixels.X+clipPixels.Width {
				break
			}
			glyph := glyphFor(rn)
			for row := 0; row < 5; row++ {
				for col := 0; col < 3; col++ {
					if glyph[row]&(1<<uint(2-col)) == 0 {
						continue
					}
					px := int(math.Round(x)) + col*scale
					py := int(math.Round(y)) + row*scale
					r.fillCell(px, py, scale, scale, style.Color, clipPixels)
				}
			}
			x += float64(advance)
		}
	}
	r.drawCalls++
	return nil
}

// DrawImage paints img scaled to bounds using nearest-neighbour sampling.
// A nil image draws the same placeholder as DrawImagePlaceholder.
func (r *SoftwareRenderer) DrawImage(img image.Image, bounds engine.Rect) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	if img == nil {
		return r.drawPlaceholder(bounds, Style{})
	}
	b, ok := sanitizeRect(bounds)
	if !ok {
		return nil
	}
	b, ok = clipToCanvas(r.canvas, b)
	if !ok {
		return nil
	}
	srcBounds := img.Bounds()
	if srcBounds.Dx() <= 0 || srcBounds.Dy() <= 0 {
		return nil
	}

	for y := int(math.Floor(b.Y)); y < int(math.Ceil(b.Y+b.Height)); y++ {
		ty := (float64(y) - b.Y) / b.Height
		sy := srcBounds.Min.Y + int(ty*float64(srcBounds.Dy()))
		if sy >= srcBounds.Max.Y {
			sy = srcBounds.Max.Y - 1
		}
		for x := int(math.Floor(b.X)); x < int(math.Ceil(b.X+b.Width)); x++ {
			tx := (float64(x) - b.X) / b.Width
			sx := srcBounds.Min.X + int(tx*float64(srcBounds.Dx()))
			if sx >= srcBounds.Max.X {
				sx = srcBounds.Max.X - 1
			}
			blendPixel(r.canvas.Img, x, y, img.At(sx, sy))
		}
	}
	r.drawCalls++
	return nil
}

// DrawImagePlaceholder paints a neutral placeholder box for missing images.
func (r *SoftwareRenderer) DrawImagePlaceholder(bounds engine.Rect, style Style) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	return r.drawPlaceholder(bounds, style)
}

func (r *SoftwareRenderer) drawPlaceholder(bounds engine.Rect, style Style) error {
	b, ok := sanitizeRect(bounds)
	if !ok {
		return nil
	}
	b, ok = clipToCanvas(r.canvas, b)
	if !ok {
		return nil
	}
	if style.Fill == nil {
		style.Fill = color.RGBA{R: 0xE5, G: 0xE5, B: 0xEA, A: 255}
	}
	style = style.normalized()
	r.canvas.DrawRect(b, style.Fill)

	lineColor := color.RGBA{R: 0x8E, G: 0x8E, B: 0x93, A: 255}
	clip := image.Rect(int(math.Floor(b.X)), int(math.Floor(b.Y)), int(math.Ceil(b.X+b.Width)), int(math.Ceil(b.Y+b.Height)))
	steps := int(math.Ceil(math.Max(b.Width, b.Height)))
	if steps < 1 {
		steps = 1
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		x1 := b.X + t*b.Width
		y1 := b.Y + t*b.Height
		x2 := b.X + t*b.Width
		y2 := b.Y + (1-t)*b.Height
		for _, p := range [][2]float64{{x1, y1}, {x2, y2}} {
			px, py := int(math.Round(p[0])), int(math.Round(p[1]))
			if image.Pt(px, py).In(clip) {
				blendPixel(r.canvas.Img, px, py, lineColor)
			}
		}
	}
	r.drawCalls++
	return nil
}

// fillCell paints a scale x scale block, clipped to clip.
func (r *SoftwareRenderer) fillCell(x, y, width, height int, col color.Color, clip engine.Rect) {
	x0 := int(math.Floor(clip.X))
	y0 := int(math.Floor(clip.Y))
	x1 := int(math.Ceil(clip.X + clip.Width))
	y1 := int(math.Ceil(clip.Y + clip.Height))
	for py := y; py < y+height; py++ {
		if py < y0 || py >= y1 {
			continue
		}
		for px := x; px < x+width; px++ {
			if px < x0 || px >= x1 {
				continue
			}
			blendPixel(r.canvas.Img, px, py, col)
		}
	}
}

// strokeRect draws the four edges of b. Rounded corners are not stroked.
func (r *SoftwareRenderer) strokeRect(b engine.Rect, width float64, col color.Color) {
	maxWidth := math.Min(b.Width, b.Height) / 2
	if width > maxWidth {
		width = maxWidth
	}
	if width <= 0 {
		return
	}
	edges := []engine.Rect{
		{X: b.X, Y: b.Y, Width: b.Width, Height: width},
		{X: b.X, Y: b.Y + b.Height - width, Width: b.Width, Height: width},
		{X: b.X, Y: b.Y, Width: width, Height: b.Height},
		{X: b.X + b.Width - width, Y: b.Y, Width: width, Height: b.Height},
	}
	for _, edge := range edges {
		r.canvas.DrawRect(edge, col)
	}
}

// sanitizeRect normalises negative sizes and rejects non-finite or empty rects.
func sanitizeRect(r engine.Rect) (engine.Rect, bool) {
	if !finite(r.X) || !finite(r.Y) || !finite(r.Width) || !finite(r.Height) {
		return engine.Rect{}, false
	}
	if r.Width < 0 {
		r.X += r.Width
		r.Width = -r.Width
	}
	if r.Height < 0 {
		r.Y += r.Height
		r.Height = -r.Height
	}
	if r.Width == 0 || r.Height == 0 {
		return r, false
	}
	return r, true
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// clipToCanvas intersects rect with the canvas bounds.
func clipToCanvas(c *Canvas, r engine.Rect) (engine.Rect, bool) {
	if c == nil {
		return engine.Rect{}, false
	}
	x0 := math.Max(r.X, 0)
	y0 := math.Max(r.Y, 0)
	x1 := math.Min(r.X+r.Width, float64(c.Width))
	y1 := math.Min(r.Y+r.Height, float64(c.Height))
	if x1 <= x0 || y1 <= y0 {
		return engine.Rect{}, false
	}
	return engine.Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}, true
}

// blendPixel composites col over the destination using source-over alpha.
func blendPixel(img *image.RGBA, x, y int, col color.Color) {
	if img == nil || col == nil || !image.Pt(x, y).In(img.Bounds()) {
		return
	}
	src := color.NRGBAModel.Convert(col).(color.NRGBA)
	if src.A == 0 {
		return
	}
	dst := img.RGBAAt(x, y)
	sa := uint32(src.A)
	inv := 255 - sa
	out := color.RGBA{
		R: uint8((uint32(src.R)*sa + uint32(dst.R)*inv) / 255),
		G: uint8((uint32(src.G)*sa + uint32(dst.G)*inv) / 255),
		B: uint8((uint32(src.B)*sa + uint32(dst.B)*inv) / 255),
		A: uint8(sa + uint32(dst.A)*inv/255),
	}
	img.SetRGBA(x, y, out)
}

// glyphFor returns a built-in 3x5 glyph. Lowercase ASCII is folded to uppercase
// and unknown runes render as a hollow box.
func glyphFor(r rune) [5]uint8 {
	if r >= 'a' && r <= 'z' {
		r = unicode.ToUpper(r)
	}
	if glyph, ok := glyphs3x5[r]; ok {
		return glyph
	}
	return glyphs3x5[0] // fallback glyph stored at key 0
}
