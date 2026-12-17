package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"sync"
	"time"

	"github.com/benwiebe/udb-core/internal/display/device"
)

type client struct {
	conn    net.Conn
	name    string
	mu      sync.Mutex
	bounds  image.Rectangle
	pixels  []byte
	timeout time.Duration
	fatal   func(error)
	closed  bool
}

// Open proxies the display, exposing only the optional capabilities the host
// advertised. Core still owns scheduling and any software blanking.
func Open(conn net.Conn, cfg device.Config, sleep bool, fatal func(error)) (device.Display, error) {
	count, err := pixelCount(cfg.Width, cfg.Height)
	if err != nil {
		return nil, err
	}
	req, err := json.Marshal(openRequest{Version, cfg, sleep})
	if err != nil {
		return nil, err
	}
	if len(req) > maxControl {
		return nil, errors.New("display configuration exceeds the host message limit")
	}
	c := &client{
		conn: conn, name: cfg.Type, fatal: fatal,
		bounds: image.Rect(0, 0, cfg.Width, cfg.Height), pixels: make([]byte, 3*count),
		timeout: startupTimeout,
	}
	payload, err := c.request(opOpen, req)
	if err != nil {
		return nil, err
	}
	var caps capabilities
	if err := json.Unmarshal(payload, &caps); err != nil {
		return nil, fmt.Errorf("decode display host capabilities: %w", err)
	}
	if caps.Width != cfg.Width || caps.Height != cfg.Height {
		return nil, fmt.Errorf("display host opened at %dx%d, expected %dx%d", caps.Width, caps.Height, cfg.Width, cfg.Height)
	}
	c.timeout = operationTimeout
	switch {
	case caps.Sleep && caps.Brightness:
		return &powerClient{sleepClient{c}}, nil
	case caps.Sleep:
		return &sleepClient{c}, nil
	case caps.Brightness:
		return &brightnessClient{c}, nil
	default:
		return c, nil
	}
}

func (c *client) request(op byte, data []byte) ([]byte, error) {
	if c.closed {
		return nil, driverError(c.name, op, net.ErrClosed)
	}
	status, payload, err := c.exchange(op, data)
	if err != nil {
		err = driverError(c.name, op, err)
		c.closed = true
		c.conn.Close()
		if op != opOpen && op != opClose && c.fatal != nil {
			c.fatal(err)
		}
		return nil, err
	}
	if status == statusNeedsElevation {
		return nil, driverError(c.name, op, ErrNeedsElevation)
	}
	if status == statusError {
		return nil, driverError(c.name, op, errors.New(string(payload)))
	}
	return payload, nil
}

func (c *client) exchange(op byte, data []byte) (byte, []byte, error) {
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, nil, err
	}
	if err := writeMessage(c.conn, op, data); err != nil {
		return 0, nil, err
	}
	status, length, err := readHeader(c.conn, maxControl)
	if err != nil {
		return 0, nil, err
	}
	if status > statusNeedsElevation || (status == statusOK && op != opOpen && length != 0) ||
		(status == statusNeedsElevation && (op != opOpen || length != 0)) {
		return 0, nil, errors.New("invalid reply from display host")
	}
	var payload []byte
	if length != 0 {
		payload = make([]byte, length)
		_, err = io.ReadFull(c.conn, payload)
	}
	return status, payload, err
}

func (c *client) Render(img image.Image) error {
	if img == nil {
		return errors.New("missing display frame")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	device.CopyRGB(c.pixels, c.bounds, img)
	_, err := c.request(opFrame, c.pixels)
	return err
}

func (c *client) CloseDisplay() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		_, _ = c.request(opClose, nil)
		c.closed = true
		c.conn.Close()
	}
}

func (c *client) operation(op byte, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.request(op, data)
	return err
}

func (c *client) brightness(level int) {
	// Core validates brightness configuration before running the scheduler.
	_ = c.operation(opBrightness, []byte{byte(level)})
}

type sleepClient struct{ *client }

func (c *sleepClient) Sleep() error { return c.operation(opSleep, nil) }
func (c *sleepClient) Wake() error  { return c.operation(opWake, nil) }

type brightnessClient struct{ *client }

func (c *brightnessClient) SetBrightness(level int) { c.brightness(level) }

type powerClient struct{ sleepClient }

func (c *powerClient) SetBrightness(level int) { c.brightness(level) }
