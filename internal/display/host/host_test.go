package host

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/display/device"
)

type testDriver struct {
	lastFrame []byte
	closed    bool
}

func (d *testDriver) Render(frame image.Image) error {
	d.lastFrame = slices.Clone(frame.(*device.RGB).Pix)
	return nil
}
func (d *testDriver) CloseDisplay() { d.closed = true }

type poweredDriver struct {
	testDriver
	brightness int
	sleeping   bool
}

func (d *poweredDriver) Sleep() error            { d.sleeping = true; return nil }
func (d *poweredDriver) Wake() error             { d.sleeping = false; return nil }
func (d *poweredDriver) SetBrightness(level int) { d.brightness = level }

var cfg = device.Config{Type: "test", Width: 2, Height: 1}

func serveTest(t *testing.T, drivers Registry, ready func() error) (net.Conn, <-chan error) {
	t.Helper()
	c, s := net.Pipe()
	t.Cleanup(func() { c.Close(); s.Close() })
	done := make(chan error, 1)
	go func() { done <- Serve(s, drivers, false, ready) }()
	return c, done
}

func TestFrameAndOptionalCapabilities(t *testing.T) {
	for _, full := range []bool{false, true} {
		driver := &poweredDriver{}
		conn, done := serveTest(t, Registry{"test": {Open: func(_ device.Config, sleep bool) (device.Display, image.Point, error) {
			if sleep != full {
				return nil, image.Point{}, errors.New("incorrect startup power settings")
			}
			if full {
				return driver, image.Pt(2, 1), nil
			}
			return &driver.testDriver, image.Pt(2, 1), nil
		}}}, func() error { return nil })
		d, err := Open(conn, cfg, full, nil)
		if err != nil {
			t.Fatal(err)
		}
		sleeper, sleepOK := d.(device.ScheduledDisplay)
		dimmer, brightnessOK := d.(device.BrightnessSetter)
		if sleepOK != full || brightnessOK != full {
			t.Fatalf("unexpected optional capabilities: sleep=%v brightness=%v", sleepOK, brightnessOK)
		}
		if full {
			if err := sleeper.Sleep(); err != nil {
				t.Fatal(err)
			}
			if err := sleeper.Wake(); err != nil {
				t.Fatal(err)
			}
			dimmer.SetBrightness(42)
		}
		frame := image.NewNRGBA(image.Rect(1, 0, 3, 1))
		frame.SetNRGBA(1, 0, color.NRGBA{R: 255, G: 128, A: 128})
		frame.SetNRGBA(2, 0, color.NRGBA{B: 255, A: 255})
		if err := d.Render(frame); err != nil {
			t.Fatal(err)
		}
		d.CloseDisplay()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if want := []byte{0, 0, 0, 128, 64, 0}; !slices.Equal(driver.lastFrame, want) || !driver.closed {
			t.Fatalf("wrong frame or display left open: %v, closed=%v", driver.lastFrame, driver.closed)
		}
		if full && (driver.sleeping || driver.brightness != 42) {
			t.Fatalf("incorrect power state: asleep=%v level=%d", driver.sleeping, driver.brightness)
		}
	}
}

func TestOpenFailureDoesNotReportReadiness(t *testing.T) {
	conn, done := serveTest(t, Registry{"test": {Open: func(device.Config, bool) (device.Display, image.Point, error) {
		return nil, image.Point{}, errors.New("GPIO unavailable")
	}}}, func() error {
		t.Error("driver reported ready after open failed")
		return nil
	})
	if _, err := Open(conn, cfg, false, nil); err == nil || !strings.Contains(err.Error(), "GPIO unavailable") {
		t.Fatalf("missing driver error: %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("host accepted a failed driver")
	}
}

func TestDisconnectClosesDisplay(t *testing.T) {
	driver := &testDriver{}
	conn, done := serveTest(t, Registry{"test": {Open: func(device.Config, bool) (device.Display, image.Point, error) {
		return driver, image.Pt(2, 1), nil
	}}}, func() error { return nil })
	if _, err := Open(conn, cfg, false, nil); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err := <-done; err != nil || !driver.closed {
		t.Fatalf("display did not close on disconnect: %v, closed=%v", err, driver.closed)
	}
}

func TestTransportTimeoutIsFatal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core, server := net.Pipe()
		defer server.Close()
		defer core.Close()
		stalled := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- Serve(server, Registry{"test": {Open: func(device.Config, bool) (device.Display, image.Point, error) {
				return &blockedDriver{stalled: stalled, release: release}, image.Pt(2, 1), nil
			}}}, false, func() error { return nil })
		}()
		defer func() {
			close(release)
			<-done
		}()
		var fatal error
		d, err := Open(core, cfg, false, func(err error) { fatal = err })
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err = d.Render(image.NewRGBA(image.Rect(0, 0, 2, 1)))
		select {
		case <-stalled:
		default:
			t.Fatal("frame did not reach the host")
		}
		if err == nil || fatal != err || time.Since(start) != operationTimeout {
			t.Fatalf("render failure=%v fatal=%v elapsed=%v", err, fatal, time.Since(start))
		}
	})
}

func TestWorkerRequestLeavesDriverMessageForHost(t *testing.T) {
	config := []byte(`{"Display":{"type":"fixture"}}`)
	var wire bytes.Buffer
	wire.WriteByte(launchRequest)
	if err := writeMessage(&wire, opOpen, config); err != nil {
		t.Fatal(err)
	}
	if requested, err := WorkerRequested(&wire); !requested || err != nil {
		t.Fatalf("worker request = %v, %v", requested, err)
	}
	if op, n, err := readHeader(&wire, maxControl); err != nil || op != opOpen || n != len(config) || !bytes.Equal(wire.Bytes(), config) {
		t.Fatalf("launcher read part of the driver's message: op=%v size=%d remaining=%q err=%v", op, n, wire.Bytes(), err)
	}
	if requested, err := WorkerRequested(&bytes.Buffer{}); requested || err != nil {
		t.Fatalf("Core closing without a request = %v, %v", requested, err)
	}
	if requested, err := WorkerRequested(bytes.NewReader([]byte{opOpen})); requested || err == nil {
		t.Fatalf("mismatched startup protocol = %v, %v", requested, err)
	}
}

type blockedDriver struct {
	testDriver
	stalled, release chan struct{}
}

func (d *blockedDriver) Render(image.Image) error {
	close(d.stalled)
	<-d.release
	return nil
}

func TestWorkerPermissionCheckPrecedesDriverOpen(t *testing.T) {
	for _, tc := range []struct {
		name               string
		elevated, required bool
	}{
		{name: "normal worker requests privilege", required: true},
		{name: "elevated worker rejects software backend", elevated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, worker := net.Pipe()
			defer core.Close()
			done := make(chan error, 1)
			go func() {
				done <- Serve(worker, Registry{"test": {
					ElevatedStartup: tc.required,
					Open: func(device.Config, bool) (device.Display, image.Point, error) {
						t.Error("driver opened with the wrong startup permissions")
						return nil, image.Point{}, errors.New("unexpected open")
					},
				}}, tc.elevated, func() error {
					t.Error("worker reported ready without opening a driver")
					return nil
				})
			}()
			_, err := Open(core, cfg, false, nil)
			if err == nil || errors.Is(err, ErrNeedsElevation) != tc.required {
				t.Fatalf("unexpected reply for mismatched startup permissions: %v", err)
			}
			if err := <-done; err == nil {
				t.Fatal("worker accepted mismatched startup permissions")
			}
		})
	}
}
