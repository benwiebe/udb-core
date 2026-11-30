package scheduler

import (
	"context"
	"image"
	"log/slog"
	"time"

	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

// Run cycles through boards in sequence until ctx is cancelled.
func Run(ctx context.Context, d display.Display, boards []plugins.BoardEntry) {
	for ctx.Err() == nil {
		for _, entry := range boards {
			if ctx.Err() != nil {
				break
			}
			runBoard(ctx, d, entry)
		}
	}
}

// RunScheduled starts a new rotation on each wake and suspends rendering
// before closing the display. The caller owns final display shutdown.
func RunScheduled(ctx context.Context, d display.ScheduledDisplay, boards []plugins.BoardEntry, hours *OffHours) {
	awake := true
	for ctx.Err() == nil {
		if hours.isOff(time.Now()) {
			if awake {
				if err := d.Sleep(); err != nil {
					slog.Error("failed to put display to sleep", "err", err)
					wait(ctx, 5*time.Second)
					continue
				}
				awake = false
				slog.Info("display asleep for scheduled off-hours")
			}
			hours.waitForChange(ctx, true)
			continue
		}
		if !awake {
			if err := d.Wake(); err != nil {
				slog.Error("failed to wake display", "err", err)
				wait(ctx, 5*time.Second)
				continue
			}
			awake = true
			slog.Info("display woke after scheduled off-hours")
			continue
		}

		rotation, cancel := context.WithCancel(ctx)
		go func() {
			hours.waitForChange(rotation, false)
			cancel()
		}()
		Run(rotation, d, boards)
		cancel()
	}
}

// runBoard dispatches to the correct render path based on board type and holds
// for the configured duration before returning.
func runBoard(ctx context.Context, d display.Display, entry plugins.BoardEntry) {
	duration := time.Duration(entry.Config.DurationSeconds) * time.Second

	switch entry.Board.GetType() {
	case types.BoardTypeStatic:
		staticBoard, ok := entry.Board.(types.StaticBoard)
		if !ok {
			slog.Warn("board declared static but doesn't implement StaticBoard", "board", entry.Config.BoardId)
			return
		}
		render(ctx, d, staticBoard.Render(), entry.Config.BoardId)
		if duration > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(duration):
			}
		}

	case types.BoardTypeAnimated:
		animBoard, ok := entry.Board.(types.AnimatedBoard)
		if !ok {
			slog.Warn("board declared animated but doesn't implement AnimatedBoard", "board", entry.Config.BoardId)
			return
		}
		frames := animBoard.Render()
		deadline := time.Now().Add(duration)
		for ctx.Err() == nil && (duration == 0 || time.Now().Before(deadline)) {
			for _, frame := range frames {
				if ctx.Err() != nil || (duration > 0 && !time.Now().Before(deadline)) {
					break
				}
				render(ctx, d, frame.Img, entry.Config.BoardId)
				sleep := frame.Duration
				if duration > 0 {
					if remaining := time.Until(deadline); remaining < sleep {
						sleep = remaining
					}
				}
				select {
				case <-ctx.Done():
				case <-time.After(sleep):
				}
			}
			if duration == 0 {
				break
			}
		}

	case types.BoardTypeDynamic:
		dynBoard, ok := entry.Board.(types.DynamicBoard)
		if !ok {
			slog.Warn("board declared dynamic but doesn't implement DynamicBoard", "board", entry.Config.BoardId)
			return
		}
		var changed <-chan struct{}
		if entry.Datasource != nil {
			changed = entry.Datasource.DataChanged()
		}
		started := time.Now()
		deadline := started.Add(duration)
		for now := started; ctx.Err() == nil && (duration == 0 || now.Before(deadline)); now = time.Now() {
			frame := dynBoard.Render(types.RenderContext{
				Now:          now,
				Elapsed:      now.Sub(started),
				SlotDuration: duration,
			})
			render(ctx, d, frame.Img, entry.Config.BoardId)
			// Frame duration is measured from the render time, so slow renders don't drift.
			sleep := time.Until(now.Add(frame.Duration))
			if duration > 0 {
				if remaining := time.Until(deadline); remaining < sleep {
					sleep = remaining
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(sleep):
			case <-changed: // nil channel blocks forever — natural no-op when datasource has no push notifications
			}
		}
	}
}

func render(ctx context.Context, d display.Display, img image.Image, boardID string) {
	if ctx.Err() != nil {
		return
	}
	if err := d.Render(img); err != nil {
		slog.Error("render error", "board", boardID, "err", err)
	}
}
