//go:build linux

// This file contains the real Hub75 LED matrix display implementation using the
// go-rpi-rgb-led-matrix library. It is only compiled on Linux (i.e. Raspberry Pi).
// For local development on other platforms, see stubdisplay.go.

package display

import (
	"fmt"
	"image"
	"image/draw"

	"github.com/benwiebe/udb-core/internal/config"
	rgbmatrix "github.com/tfk1410/go-rpi-rgb-led-matrix"
	"golang.org/x/sys/unix"
)

func init() {
	defaultType = "hub75"
	register("hub75", driver{open: newHub75Display, prepareSleep: prepareHub75Sleep})
}

type Hub75Display struct {
	config rgbmatrix.HardwareConfig
	matrix rgbmatrix.Matrix
}

func prepareHub75Sleep() error {
	const refreshPriority = 99
	var limit unix.Rlimit
	if err := unix.Prlimit(0, unix.RLIMIT_RTPRIO, nil, &limit); err != nil {
		return fmt.Errorf("read HUB75 real-time priority limit: %w", err)
	}
	if limit.Cur >= refreshPriority {
		return nil
	}
	// The native driver drops privileges at the first open. The limit lets
	// later refresh threads request FIFO priority after that drop.
	limit.Cur = refreshPriority
	limit.Max = max(limit.Max, refreshPriority)
	if err := unix.Prlimit(0, unix.RLIMIT_RTPRIO, &limit, nil); err != nil {
		return fmt.Errorf("raise HUB75 real-time priority limit for scheduled wake: %w", err)
	}
	return nil
}

func newHub75Display(displayConfig config.DisplayConfig) (Display, error) {
	hwConfig := rgbmatrix.DefaultConfig
	hwConfig.Cols = displayConfig.Width
	hwConfig.Rows = displayConfig.Height
	if displayConfig.Brightness > 0 {
		hwConfig.Brightness = displayConfig.Brightness
	}
	if displayConfig.GpioMapping != "" {
		hwConfig.HardwareMapping = displayConfig.GpioMapping
	}
	hwConfig.DisableHardwarePulsing = displayConfig.DisableHardwarePulsing
	d := &Hub75Display{config: hwConfig}
	if err := d.Wake(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Hub75Display) Render(img image.Image) error {
	canvas := rgbmatrix.NewCanvas(d.matrix)
	draw.Draw(canvas, canvas.Bounds(), img, image.Point{}, draw.Src)
	return canvas.Render()
}

func (d *Hub75Display) SetBrightness(brightness int) {
	d.matrix.SetBrightness(brightness)
}

func (d *Hub75Display) CloseDisplay() {
	_ = d.Sleep()
}

func (d *Hub75Display) Sleep() error {
	if d.matrix == nil {
		return nil
	}
	if err := d.matrix.Close(); err != nil {
		return err
	}
	d.matrix = nil
	return nil
}

func (d *Hub75Display) Wake() error {
	if d.matrix != nil {
		return nil
	}
	matrix, err := rgbmatrix.NewRGBLedMatrix(&d.config)
	if err != nil {
		return err
	}
	d.matrix = matrix
	return nil
}
