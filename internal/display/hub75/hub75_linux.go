//go:build linux && cgo

// Package hub75 implements the matrix driver inside the display host.
package hub75

/*
#include <stdlib.h>
#include <led-matrix-c.h>

static struct RGBLedMatrix *open_matrix(struct RGBLedMatrixOptions *options) {
	struct RGBLedRuntimeOptions runtime = {0};
	// The native driver starts the refresh thread in foreground mode. The
	// display host handles credentials after the constructor returns.
	runtime.drop_privileges = -1;
	return led_matrix_create_from_options_and_rt_options(options, &runtime);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"unsafe"

	"github.com/benwiebe/udb-core/internal/display/device"
	"golang.org/x/sys/unix"
)

type matrix struct {
	cfg     device.Config
	active  *C.struct_RGBLedMatrix
	back    *C.struct_LedCanvas
	mapping *C.char
	size    image.Point
}

func Open(cfg device.Config) (device.Display, image.Point, error) {
	if strings.ContainsRune(cfg.GpioMapping, 0) {
		return nil, image.Point{}, errors.New("invalid HUB75 GPIO mapping")
	}
	if err := prepareSleep(); err != nil {
		return nil, image.Point{}, err
	}
	d := &matrix{cfg: cfg}
	if err := d.Wake(); err != nil {
		return nil, image.Point{}, err
	}
	return d, d.size, nil
}

func prepareSleep() error {
	const priority = 99
	var limit unix.Rlimit
	if err := unix.Prlimit(0, unix.RLIMIT_RTPRIO, nil, &limit); err != nil {
		return fmt.Errorf("read HUB75 real-time priority limit: %w", err)
	}
	if limit.Cur >= priority {
		return nil
	}
	limit.Cur = priority
	limit.Max = max(limit.Max, priority)
	if err := unix.Prlimit(0, unix.RLIMIT_RTPRIO, &limit, nil); err != nil {
		return fmt.Errorf("raise HUB75 real-time priority limit for display wake: %w (for a restricted service, set LimitRTPRIO=99)", err)
	}
	return nil
}

func (d *matrix) Wake() error {
	if d.active != nil {
		return nil
	}
	var opts C.struct_RGBLedMatrixOptions
	opts.rows, opts.cols = C.int(d.cfg.Height), C.int(d.cfg.Width)
	opts.brightness = C.int(d.cfg.Brightness)
	opts.disable_hardware_pulsing = C.bool(d.cfg.DisableHardwarePulsing)
	var mapping *C.char
	if d.cfg.GpioMapping != "" {
		mapping = C.CString(d.cfg.GpioMapping)
		opts.hardware_mapping = mapping
	}
	m := C.open_matrix(&opts)
	if m == nil {
		C.free(unsafe.Pointer(mapping))
		return errors.New("could not initialize HUB75 matrix; check GPIO permissions and display settings")
	}
	back := C.led_matrix_create_offscreen_canvas(m)
	if back == nil {
		C.led_matrix_delete(m)
		C.free(unsafe.Pointer(mapping))
		return errors.New("could not allocate HUB75 back buffer")
	}
	var w, h C.int
	C.led_canvas_get_size(back, &w, &h)
	size := image.Pt(int(w), int(h))
	if d.size != (image.Point{}) && d.size != size {
		C.led_matrix_delete(m)
		C.free(unsafe.Pointer(mapping))
		return fmt.Errorf("HUB75 dimensions changed on wake: %v to %v", d.size, size)
	}
	d.active, d.back, d.mapping, d.size = m, back, mapping, size
	return nil
}

func (d *matrix) Render(img image.Image) error {
	if d.active == nil {
		return errors.New("HUB75 display is asleep")
	}
	frame, ok := img.(*device.RGB)
	if !ok || frame.Rect != (image.Rectangle{Max: d.size}) || len(frame.Pix) != 3*d.size.X*d.size.Y {
		return errors.New("invalid HUB75 frame")
	}
	C.led_canvas_set_pixels(d.back, 0, 0, C.int(d.size.X), C.int(d.size.Y), (*C.struct_Color)(unsafe.Pointer(&frame.Pix[0])))
	d.back = C.led_matrix_swap_on_vsync(d.active, d.back)
	return nil
}

func (d *matrix) Sleep() error {
	if d.active != nil {
		C.led_matrix_delete(d.active)
		C.free(unsafe.Pointer(d.mapping))
		d.active, d.back, d.mapping = nil, nil, nil
	}
	return nil
}

func (d *matrix) CloseDisplay() { _ = d.Sleep() }
func (d *matrix) SetBrightness(level int) {
	if d.active != nil {
		C.led_matrix_set_brightness(d.active, C.uint8_t(level))
	}
}
