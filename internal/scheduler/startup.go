package scheduler

import (
	"context"
	"image"
	"log/slog"
	"sync"

	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
)

// RunWithSplash holds the splash during initialization, then runs the board rotation
// on the same display. Initialization starts after the first splash render, or
// immediately during off-hours. Returning no boards ends the display loop.
func RunWithSplash(ctx context.Context, d display.ScheduledDisplay, schedule *PowerSchedule, splash image.Image, initialize func() ([]plugins.BoardEntry, *PlaylistSchedule)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	start := make(chan struct{})
	allowInitialization := sync.OnceFunc(func() { close(start) })
	ready := make(chan struct{})
	done := make(chan struct{})
	var boards []plugins.BoardEntry
	var playlists *PlaylistSchedule
	go func() {
		defer close(done)
		runDisplaySchedule(ctx, d, schedule, allowInitialization, func(active context.Context) {
			r := newBoardRotation(active, d, schedule)
			defer r.stopBrightnessTimer()
			select {
			case <-ready:
			default:
				drawSplash := func() {
					if active.Err() != nil {
						return
					}
					if err := d.Render(splash); err != nil {
						slog.Warn("failed to render startup splash", "err", err)
					}
				}
				drawSplash()
				allowInitialization()
				r.holdFrame(active, nil, ready, drawSplash)
			}
			if active.Err() == nil {
				r.run(active, boards, playlists, schedule)
			}
		})
	}()

	select {
	case <-start:
		if ctx.Err() == nil {
			boards, playlists = initialize()
		}
	case <-ctx.Done():
	}
	if len(boards) == 0 {
		cancel()
	} else {
		close(ready)
	}
	<-done
}
