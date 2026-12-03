package display

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/benwiebe/udb-plugin-library/fonts"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// StartupSplash draws UDB's startup frame at the display's native resolution.
func StartupSplash(width, height int) image.Image {
	return startupFrame(width, height, "UDB", "LOADING", color.RGBA{R: 0x53, G: 0xdf, B: 0xff, A: 0xff})
}

// StartupError draws a brief warning or a shutdown notice on the startup display.
func StartupError(width, height int, fatal bool) image.Image {
	if fatal {
		return startupFrame(width, height, "ERROR", "STOPPING", color.RGBA{R: 0xff, G: 0x59, B: 0x59, A: 0xff})
	}
	return startupFrame(width, height, "ERROR", "CHECK LOG", color.RGBA{R: 0xff, G: 0xbe, B: 0x55, A: 0xff})
}

func startupFrame(width, height int, title, status string, titleColor color.Color) image.Image {
	frame := image.NewRGBA(image.Rect(0, 0, max(0, width), max(0, height)))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)

	white := color.RGBA{R: 0xdd, G: 0xed, B: 0xf7, A: 0xff}
	fontBook := fonts.GetUdbFonts()
	scale := max(1, min(width/64, height/32))
	gap := 3 * scale
	statusFace := fontBook.PixelFace(fonts.PixelFaceOptions{Style: fonts.PixelFontCondensed, Scale: scale, LetterSpacing: 1})
	statusBounds, _ := font.BoundString(statusFace, status)
	statusHeight := statusBounds.Max.Y.Ceil() - statusBounds.Min.Y.Floor()

	maxTitleHeight := min(14*scale, height, max(7, height-statusHeight-gap))
	titleFace := fontBook.FitPixelFace(title, width, maxTitleHeight, fonts.PixelFontAuto)
	titleBounds, _ := font.BoundString(titleFace, title)
	titleHeight := titleBounds.Max.Y.Ceil() - titleBounds.Min.Y.Floor()
	if titleBounds.Max.X.Ceil() > width || titleHeight > height {
		return frame
	}
	if statusBounds.Max.X.Ceil() > width || titleHeight+gap+statusHeight > height {
		drawSplashLine(frame, title, titleFace, titleBounds, (height-titleHeight)/2, titleColor)
		return frame
	}
	top := (height - titleHeight - gap - statusHeight) / 2
	drawSplashLine(frame, title, titleFace, titleBounds, top, titleColor)
	drawSplashLine(frame, status, statusFace, statusBounds, top+titleHeight+gap, white)
	return frame
}

func drawSplashLine(frame *image.RGBA, text string, face font.Face, bounds fixed.Rectangle26_6, top int, ink color.Color) {
	width := bounds.Max.X.Ceil() - bounds.Min.X.Floor()
	left := (frame.Bounds().Dx() - width) / 2
	drawer := font.Drawer{
		Dst:  frame,
		Src:  image.NewUniform(ink),
		Face: face,
		Dot:  fixed.P(left-bounds.Min.X.Floor(), top-bounds.Min.Y.Floor()),
	}
	drawer.DrawString(text)
}
