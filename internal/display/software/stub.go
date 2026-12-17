// StubDisplay is a no-op display implementation for local development and testing.
// It is always compiled in (no build tag) so it can be used on any platform,
// including Linux/Raspberry Pi when you want to run without hardware attached.

package software

import (
	"image"
	"log/slog"

	"github.com/benwiebe/udb-core/internal/display/device"
)

type StubDisplay struct{}

func OpenStub(cfg device.Config, _ bool) (device.Display, image.Point, error) {
	slog.Info("stub display initialized", "width", cfg.Width, "height", cfg.Height)
	return StubDisplay{}, image.Pt(cfg.Width, cfg.Height), nil
}

func (d StubDisplay) Render(img image.Image) error {
	slog.Debug("stub display render", "width", img.Bounds().Dx(), "height", img.Bounds().Dy())
	return nil
}

func (d StubDisplay) CloseDisplay() {
	slog.Info("stub display closed")
}
