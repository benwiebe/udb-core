package display

import (
	"fmt"
	"image"

	"github.com/benwiebe/udb-core/internal/config"
)

// Display is the interface satisfied by all display implementations.
// The real hardware implementation is in hub75display.go (linux only).
// A no-op stub for local development is in stubdisplay.go.
// A Fyne window implementation would live in fynedisplay.go.
type Display interface {
	// Render pushes an image to the display.
	Render(img image.Image) error
	// CloseDisplay releases display resources.
	CloseDisplay()
}

// ScheduledDisplay can suspend and resume output without restarting UDB.
type ScheduledDisplay interface {
	Display
	Sleep() error
	Wake() error
}

// BrightnessSetter is implemented by displays with runtime brightness control.
type BrightnessSetter interface {
	SetBrightness(brightness int)
}

// defaultType is the display type used when none is specified in config.
// It is "stub" by default; hub75display.go overrides it to "hub75" on Linux.
var defaultType = "stub"

type driver struct {
	open         func(config.DisplayConfig) (Display, error)
	prepareSleep func() error
}

var registry = map[string]driver{}

func register(name string, d driver) {
	registry[name] = d
}

// NewDisplay instantiates the display implementation named by cfg.Type.
// If cfg.Type is empty the platform default is used ("hub75" on Linux, "stub" elsewhere).
// Returns an error if the requested type is unknown or not compiled in.
func NewDisplay(cfg config.DisplayConfig) (Display, error) {
	d, err := getDriver(cfg.Type)
	if err != nil {
		return nil, err
	}
	return d.open(cfg)
}

// NewScheduledDisplay opens a scheduled backend and prepares it for sleep if needed.
func NewScheduledDisplay(cfg config.DisplayConfig, sleep bool) (ScheduledDisplay, error) {
	d, err := getDriver(cfg.Type)
	if err != nil {
		return nil, err
	}
	if sleep && d.prepareSleep != nil {
		if err := d.prepareSleep(); err != nil {
			return nil, err
		}
	}
	instance, err := d.open(cfg)
	if err != nil {
		return nil, err
	}
	if scheduled, ok := instance.(ScheduledDisplay); ok {
		return scheduled, nil
	}
	return blankingDisplay{
		Display: instance,
		black:   image.NewGray(image.Rect(0, 0, cfg.Width, cfg.Height)),
	}, nil
}

func getDriver(t string) (driver, error) {
	if t == "" {
		t = defaultType
	}
	d, ok := registry[t]
	if !ok {
		return driver{}, fmt.Errorf("unknown display type %q (not compiled in for this platform?)", t)
	}
	return d, nil
}

type blankingDisplay struct {
	Display
	black image.Image
}

func (d blankingDisplay) Sleep() error { return d.Render(d.black) }
func (d blankingDisplay) Wake() error  { return nil }
