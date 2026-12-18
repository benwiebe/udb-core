package scheduler

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
)

const (
	startupWarningDuration = 2 * time.Second
	startupFailureDuration = 3 * time.Second
)

// StartupRotation contains the initialized boards and schedules for display handoff.
type StartupRotation struct {
	Boards []plugins.BoardEntry
	Plan   RotationPlan
	Alerts *AlertQueue
}

type startupResult struct {
	StartupRotation
	err error
}

// RunWithSplash holds the splash during initialization, then runs the board rotation
// on the same display. Initialization starts after the first splash render, or
// immediately during off-hours. A fatal startup error ends the display loop.
func RunWithSplash(ctx context.Context, d display.ScheduledDisplay, power *PowerController, splash func(warning, hadError bool) image.Image, updates <-chan struct{}, plans *ScheduleUpdates, initialize func(plugins.StartupErrorReporter) (StartupRotation, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	start := make(chan struct{})
	allowInitialization := sync.OnceFunc(func() { close(start) })
	warnings := make(chan struct{}, 1)
	ready := make(chan startupResult, 1)
	done := make(chan struct{})
	var reload *rotationReload
	if plans != nil {
		if power == nil {
			power = NewPowerController(nil)
		}
		reload = &rotationReload{updates: plans, power: power}
	}
	var hadError atomic.Bool
	splashFrame := func(warning bool) image.Image {
		return splash(warning, hadError.Load())
	}
	go func() {
		defer close(done)
		var result *startupResult
		runDisplaySchedule(ctx, d, power, reload, allowInitialization, func(active context.Context) {
			r := newBoardRotation(active, d, power)
			defer r.stopBrightnessTimer()
			if result == nil {
				select {
				case initialized := <-ready:
					result = &initialized
				default:
					result = r.showStartup(active, splashFrame, allowInitialization, warnings, updates, ready)
				}
			}
			if result == nil || active.Err() != nil {
				return
			}
			if result.err != nil {
				size := splashFrame(false).Bounds().Size()
				frame := display.StartupFailure(size.X, size.Y)
				draw := func() { r.renderStartup(active, frame) }
				draw()
				r.holdFrame(active, nil, nil, draw)
				return
			}
			if reload != nil || result.Alerts != nil || (result.Plan.playlists != nil && result.Plan.playlists.conditional) {
				r.blank = image.NewGray(splashFrame(false).Bounds())
			}
			r.alerts = result.Alerts
			r.reload = reload
			if reload != nil && reload.current == nil {
				reload.current = &result.Plan
			}
			r.run(active, result.Boards, result.Plan.playlists, result.Plan.overrides)
		})
	}()

	var result startupResult
	select {
	case <-start:
		if ctx.Err() == nil {
			result.StartupRotation, result.err = initialize(func() {
				hadError.Store(true)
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
	if result.err == nil && len(result.Boards) == 0 && result.Alerts == nil {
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

func (r *boardRotation) showStartup(ctx context.Context, splash func(warning bool) image.Image, allowInitialization func(), warnings, updates <-chan struct{}, ready <-chan startupResult) *startupResult {
	frame := splash(false)
	drawProgress := func(warning bool) {
		frame = splash(warning)
		r.renderStartup(ctx, frame)
	}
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
			drawProgress(true)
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
		case <-updates:
			if warningEnd == nil {
				select {
				case <-warnings:
					showWarning()
					continue
				default:
				}
			}
			drawProgress(warningEnd != nil)
		case <-warningEnd:
			if result != nil {
				return result
			}
			warningEnd = nil
			drawProgress(false)
		case <-r.brightnessChecks:
			if ctx.Err() == nil && r.checkBrightness() {
				r.renderStartup(ctx, frame)
			}
		}
	}
}
