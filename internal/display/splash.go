package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"

	"github.com/benwiebe/udb-plugin-library/fonts"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// StartupProgressSplash displays the number of startup items processed.
func StartupProgressSplash(width, height, completed, total int, warning, hadError bool) image.Image {
	progress := startupProgress{
		completed: min(max(completed, 0), max(total, 0)),
		total:     total,
		warning:   warning,
		hadError:  hadError,
	}
	return startupFrame(width, height, "UDB", "LOADING", color.RGBA{R: 0x53, G: 0xdf, B: 0xff, A: 0xff}, progress)
}

type startupProgress struct {
	completed int
	total     int
	warning   bool
	hadError  bool
}

// StartupFailure draws the shutdown notice for a fatal startup error.
func StartupFailure(width, height int) image.Image {
	return startupFrame(width, height, "ERROR", "STOPPING", color.RGBA{R: 0xff, G: 0x59, B: 0x59, A: 0xff}, startupProgress{})
}

// StartupDegraded is shown while configured boards are unavailable.
func StartupDegraded(width, height int) image.Image {
	return startupFrame(width, height, "UDB", "NO BOARDS", color.RGBA{R: 0xff, G: 0xbe, B: 0x55, A: 0xff}, startupProgress{})
}

func startupFrame(width, height int, title, status string, titleColor color.Color, progress startupProgress) image.Image {
	frame := image.NewRGBA(image.Rect(0, 0, max(0, width), max(0, height)))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)

	statusColor := color.RGBA{R: 0xdd, G: 0xed, B: 0xf7, A: 0xff}
	barColor := titleColor
	trackColor := color.RGBA{R: 0x25, G: 0x42, B: 0x4e, A: 0xff}
	amber := color.RGBA{R: 0xff, G: 0xbe, B: 0x55, A: 0xff}
	if progress.hadError || progress.warning {
		barColor = amber
		trackColor = color.RGBA{R: 0x5b, G: 0x3a, B: 0x1b, A: 0xff}
	}
	if progress.warning {
		status = "ERROR"
		statusColor = amber
	}
	fontBook := fonts.GetUdbFonts()
	scale := max(1, min(width/64, height/32))
	gap := 3 * scale
	barSpace := 0
	if progress.total > 0 {
		status = fmt.Sprintf("%s %d/%d", status, progress.completed, progress.total)
		gap = 2 * scale
		barSpace = 4 * scale
	}
	statusFace := fontBook.PixelFace(fonts.PixelFaceOptions{Style: fonts.PixelFontCondensed, Scale: scale, LetterSpacing: 1})
	statusBounds, _ := font.BoundString(statusFace, status)
	if progress.total > 0 && statusBounds.Max.X.Ceil() > width {
		status = fmt.Sprintf("%d/%d", progress.completed, progress.total)
		statusBounds, _ = font.BoundString(statusFace, status)
	}
	statusHeight := statusBounds.Max.Y.Ceil() - statusBounds.Min.Y.Floor()
	if height < 7+gap+statusHeight+barSpace {
		barSpace = 0
	}

	maxTitleHeight := min(14*scale, height, max(7, height-statusHeight-gap-barSpace))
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
	top := (height - titleHeight - gap - statusHeight - barSpace) / 2
	drawSplashLine(frame, title, titleFace, titleBounds, top, titleColor)
	statusTop := top + titleHeight + gap
	drawSplashLine(frame, status, statusFace, statusBounds, statusTop, statusColor)
	if barSpace > 0 {
		barWidth := min(42*scale, width)
		barX := (width - barWidth) / 2
		barY := statusTop + statusHeight + 2*scale
		track := image.Rect(barX, barY, barX+barWidth, barY+2*scale)
		filled := image.Rect(barX, barY, barX+barWidth*progress.completed/progress.total, track.Max.Y)
		draw.Draw(frame, track, image.NewUniform(trackColor), image.Point{}, draw.Src)
		draw.Draw(frame, filled, image.NewUniform(barColor), image.Point{}, draw.Src)
	}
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
