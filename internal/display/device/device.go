// Package device defines Core's internal display contracts.
package device

import (
	"image"
	"image/color"
)

type Display interface {
	Render(image.Image) error
	CloseDisplay()
}

type ScheduledDisplay interface {
	Display
	Sleep() error
	Wake() error
}

type BrightnessSetter interface {
	SetBrightness(int)
}

// RGB is an opaque, tightly packed frame at the configured display size.
type RGB struct {
	Pix  []byte
	Rect image.Rectangle
}

func (f *RGB) Bounds() image.Rectangle { return f.Rect }
func (*RGB) ColorModel() color.Model   { return color.RGBAModel }
func (f *RGB) At(x, y int) color.Color {
	if !(image.Pt(x, y).In(f.Rect)) {
		return color.RGBA{}
	}
	i := 3 * ((y-f.Rect.Min.Y)*f.Rect.Dx() + x - f.Rect.Min.X)
	return color.RGBA{R: f.Pix[i], G: f.Pix[i+1], B: f.Pix[i+2], A: 255}
}

// CopyRGB clips to the display coordinates and fills the uncovered area black.
func CopyRGB(dst []byte, bounds image.Rectangle, src image.Image) {
	clear(dst)
	visible := bounds.Intersect(src.Bounds())
	for y := visible.Min.Y; y < visible.Max.Y; y++ {
		i := 3 * ((y-bounds.Min.Y)*bounds.Dx() + visible.Min.X - bounds.Min.X)
		for x := visible.Min.X; x < visible.Max.X; x++ {
			r, g, b, _ := src.At(x, y).RGBA()
			dst[i], dst[i+1], dst[i+2] = byte(r>>8), byte(g>>8), byte(b>>8)
			i += 3
		}
	}
}
