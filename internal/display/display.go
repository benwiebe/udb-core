package display

import (
	"image"
	"runtime"

	"github.com/benwiebe/udb-core/internal/display/device"
)

type Display = device.Display
type ScheduledDisplay = device.ScheduledDisplay
type BrightnessSetter = device.BrightnessSetter

func Type(configured string) string {
	if configured != "" {
		return configured
	}
	if runtime.GOOS == "linux" {
		return "hub75"
	}
	return "stub"
}

// WithSchedule wraps a display with software blanking if needed.
func WithSchedule(instance Display, cfg device.Config) ScheduledDisplay {
	if scheduled, ok := instance.(ScheduledDisplay); ok {
		return scheduled
	}
	blanking := blankingDisplay{
		Display: instance,
		black:   image.NewGray(image.Rect(0, 0, cfg.Width, cfg.Height)),
	}
	if setter, ok := instance.(BrightnessSetter); ok {
		return dimmableBlankingDisplay{blanking, setter}
	}
	return blanking
}

type blankingDisplay struct {
	Display
	black image.Image
}

func (d blankingDisplay) Sleep() error { return d.Render(d.black) }
func (d blankingDisplay) Wake() error  { return nil }

type dimmableBlankingDisplay struct {
	blankingDisplay
	BrightnessSetter
}
