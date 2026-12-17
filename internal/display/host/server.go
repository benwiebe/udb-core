package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"time"

	"github.com/benwiebe/udb-core/internal/display/device"
)

// Driver opens a display and reports its actual dimensions. An elevated driver
// prepares the device resources it will need after the worker drops privileges.
type Driver struct {
	Open            func(cfg device.Config, prepareSleep bool) (device.Display, image.Point, error)
	ElevatedStartup bool
}

type Registry map[string]Driver

// Serve handles one driver and then closes it. Ready is called after the driver opens.
func Serve(conn net.Conn, drivers Registry, elevated bool, ready func() error) error {
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(startupTimeout)); err != nil {
		return err
	}
	op, length, err := readHeader(conn, maxControl)
	if err != nil {
		return err
	}
	if op != opOpen {
		return errors.New("first display message must open a driver")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(conn, data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var req openRequest
	if err := dec.Decode(&req); err != nil {
		return failOpen(conn, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return failOpen(conn, errors.New("unexpected data after display options"))
	}
	if req.Version != Version {
		return failOpen(conn, fmt.Errorf("unsupported display protocol version %d", req.Version))
	}
	pixels, err := pixelCount(req.Display.Width, req.Display.Height)
	if err != nil {
		return failOpen(conn, err)
	}
	if req.Display.Brightness < 0 || req.Display.Brightness > 100 {
		return failOpen(conn, errors.New("display brightness must be between 1 and 100 when specified"))
	}
	driver, ok := drivers[req.Display.Type]
	if !ok {
		return failOpen(conn, fmt.Errorf("unknown display type %q", req.Display.Type))
	}
	if driver.ElevatedStartup && !elevated {
		return failOpen(conn, ErrNeedsElevation)
	}
	if elevated && !driver.ElevatedStartup {
		return failOpen(conn, fmt.Errorf("display %q does not accept elevated startup", req.Display.Type))
	}
	d, size, err := driver.Open(req.Display, req.PrepareSleep)
	if err != nil {
		return failOpen(conn, err)
	}
	defer d.CloseDisplay()
	if size.X != req.Display.Width || size.Y != req.Display.Height {
		return failOpen(conn, fmt.Errorf("driver opened at %dx%d, expected %dx%d", size.X, size.Y, req.Display.Width, req.Display.Height))
	}
	if err := ready(); err != nil {
		return failOpen(conn, err)
	}

	scheduled, hasSleep := d.(device.ScheduledDisplay)
	brightness, hasBrightness := d.(device.BrightnessSetter)
	response, err := json.Marshal(capabilities{size.X, size.Y, hasSleep, hasBrightness})
	if err != nil {
		return err
	}
	if err := respond(conn, nil, response); err != nil {
		return err
	}
	frame := &device.RGB{Pix: make([]byte, 3*pixels), Rect: image.Rectangle{Max: size}}
	for {
		if err := conn.SetReadDeadline(time.Time{}); err != nil {
			if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return err
		}
		var opcode [1]byte
		_, err := io.ReadFull(conn, opcode[:])
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(operationTimeout)); err != nil {
			return err
		}
		op, length, err := readLength(opcode[0], conn, len(frame.Pix))
		if err != nil {
			return err
		}
		switch {
		case op == opFrame && length == len(frame.Pix):
			if _, err := io.ReadFull(conn, frame.Pix); err != nil {
				return err
			}
			err = d.Render(frame)
		case op == opBrightness && length == 1 && hasBrightness:
			var level [1]byte
			if _, err := io.ReadFull(conn, level[:]); err != nil {
				return err
			}
			if level[0] < 1 || level[0] > 100 {
				return errors.New("invalid brightness level")
			}
			brightness.SetBrightness(int(level[0]))
		case op == opSleep && length == 0 && hasSleep:
			err = scheduled.Sleep()
		case op == opWake && length == 0 && hasSleep:
			err = scheduled.Wake()
		case op == opClose && length == 0:
			return respond(conn, nil, nil)
		default:
			return fmt.Errorf("invalid display message: %s with %d bytes", operationName(op), length)
		}
		if err := respond(conn, err, nil); err != nil {
			return err
		}
	}
}

func respond(conn net.Conn, err error, payload []byte) error {
	if deadlineErr := conn.SetWriteDeadline(time.Now().Add(operationTimeout)); deadlineErr != nil {
		return deadlineErr
	}
	return reply(conn, err, payload)
}

func failOpen(conn net.Conn, err error) error {
	_ = respond(conn, err, nil)
	return err
}
