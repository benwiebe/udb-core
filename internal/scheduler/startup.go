package scheduler

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"sync"
	"time"

	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
)

const (
	startupWarningDuration = 2 * time.Second
	startupFailureDuration = 3 * time.Second
)

type startupResult struct {
	boards    []plugins.BoardEntry
	playlists *PlaylistSchedule
	err       error
}

// RunWithSplash holds the splash during initialization, then runs the board rotation
// on the same display. Initialization starts after the first splash render, or
// immediately during off-hours. A fatal startup error ends the display loop.
func RunWithSplash(ctx context.Context, d display.ScheduledDisplay, schedule *PowerSchedule, splash image.Image, initialize func(plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	start := make(chan struct{})
	allowInitialization := sync.OnceFunc(func() { close(start) })
	warnings := make(chan struct{}, 1)
	ready := make(chan startupResult, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var result *startupResult
		runDisplaySchedule(ctx, d, schedule, allowInitialization, func(active context.Context) {
			r := newBoardRotation(active, d, schedule)
			defer r.stopBrightnessTimer()
			if result == nil {
				select {
				case initialized := <-ready:
					result = &initialized
				default:
					result = r.showStartup(active, splash, allowInitialization, warnings, ready)
				}
			}
			if result == nil || active.Err() != nil {
				return
			}
			if result.err != nil {
				frame := display.StartupError(splash.Bounds().Dx(), splash.Bounds().Dy(), true)
				draw := func() { r.renderStartup(active, frame) }
				draw()
				r.holdFrame(active, nil, nil, draw)
				return
			}
			r.run(active, result.boards, result.playlists, schedule)
		})
	}()

	var result startupResult
	select {
	case <-start:
		if ctx.Err() == nil {
			result.boards, result.playlists, result.err = initialize(func() {
				select {
				case warnings <- struct{}{}:
				default:
				}
			})
		}
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		<-done
		return nil
	}
	if result.err == nil && len(result.boards) == 0 {
		result.err = errors.New("no boards to display")
	}
	if result.err != nil {
		slog.Error("startup failed", "err", result.err)
	} else {
		slog.Info("display loop started")
	}
	ready <- result
	if result.err != nil {
		wait(ctx, startupFailureDuration)
		cancel()
	}
	<-done
	return result.err
}

func (r *boardRotation) renderStartup(ctx context.Context, frame image.Image) {
	if ctx.Err() != nil {
		return
	}
	if err := r.display.Render(frame); err != nil {
		slog.Warn("failed to render startup screen", "err", err)
	}
}

func (r *boardRotation) showStartup(ctx context.Context, splash image.Image, allowInitialization func(), warnings <-chan struct{}, ready <-chan startupResult) *startupResult {
	frame := splash
	r.renderStartup(ctx, frame)
	allowInitialization()

	var result *startupResult
	var warningTimer *time.Timer
	var warningEnd <-chan time.Time
	defer func() {
		if warningTimer != nil {
			warningTimer.Stop()
		}
	}()
	showWarning := func() {
		if warningEnd == nil {
			frame = display.StartupError(splash.Bounds().Dx(), splash.Bounds().Dy(), false)
			r.renderStartup(ctx, frame)
			warningTimer = time.NewTimer(startupWarningDuration)
			warningEnd = warningTimer.C
		}
	}
	for {
		select {
		case <-ctx.Done():
			return result
		case initialized := <-ready:
			result = &initialized
			if result.err != nil {
				return result
			}
			ready = nil
			// Initialization may have reported a warning just before finishing.
			select {
			case <-warnings:
				showWarning()
			default:
			}
			if warningEnd == nil {
				return result
			}
		case <-warnings:
			showWarning()
		case <-warningEnd:
			if result != nil {
				return result
			}
			warningEnd = nil
			frame = splash
			r.renderStartup(ctx, frame)
		case <-r.brightnessChecks:
			if ctx.Err() == nil && r.checkBrightness() {
				r.renderStartup(ctx, frame)
			}
		}
	}
}
