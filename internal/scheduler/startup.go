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
	Boards     []plugins.BoardEntry
	Plan       RotationPlan
	Alerts     *AlertQueue
	AllowEmpty bool
	Degraded   bool
	Playback   *PlaybackController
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
		takeReady := func() {
			if result != nil {
				return
			}
			select {
			case initialized := <-ready:
				result = &initialized
				reload.takeStartup(result)
			default:
			}
		}
		runDisplaySchedule(ctx, d, power, reload, func() {
			allowInitialization()
			takeReady()
			if result != nil {
				result.Playback.sleep()
			}
		}, func(active context.Context) {
			r := newBoardRotation(active, d, power)
			defer r.stopBrightnessTimer()
			takeReady()
			if result == nil {
				result = r.showStartup(active, splashFrame, allowInitialization, warnings, updates, ready)
				reload.takeStartup(result)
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
			if result.AllowEmpty || reload != nil || result.Alerts.HasRoutes() || (result.Plan.playlists != nil && result.Plan.playlists.conditional) {
				r.blank = image.NewGray(splashFrame(false).Bounds())
				if result.Degraded {
					size := splashFrame(false).Bounds().Size()
					r.degraded = display.StartupDegraded(size.X, size.Y)
				}
			}
			r.alerts = result.Alerts
			r.reload = reload
			r.playback = result.Playback
			plan, boards := &result.Plan, result.Boards
			if reload != nil {
				plan, boards = reload.current, reload.legacyBoards
			}
			if plan.managesBoards {
				boards = plan.boards
			}
			r.run(active, boards, plan.playlists, plan.overrides)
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
	hasBoards := len(result.Boards) > 0
	if result.Plan.managesBoards {
		hasBoards = len(result.Plan.boards) > 0 || len(result.Plan.alerts) > 0
	}
	if result.err == nil && !result.AllowEmpty && !hasBoards && !result.Alerts.HasRoutes() {
		result.err = errors.New("no boards to display")
	}
	if result.err != nil {
		slog.Error("startup failed", "err", result.err)
	} else {
		slog.Info("display loop started")
	}
	startupErr := result.err
	ready <- result
	if plans != nil {
		// Let the display loop take ownership while the display is asleep.
		plans.notify()
	}
	if startupErr != nil {
		wait(ctx, startupFailureDuration)
		cancel()
	}
	<-done
	return startupErr
}

func (r *rotationReload) takeStartup(result *startupResult) {
	if result == nil || result.err != nil {
		return
	}
	if r == nil {
		if result.Playback != nil {
			result.Playback.setPlan(result.Boards, result.Plan.playlists)
		}
		return
	}
	r.updates.SetInitial(result.Plan)
	if r.current == nil {
		plan := result.Plan
		r.current = &plan
	}
	r.alerts = result.Alerts
	r.playback = result.Playback
	if r.current.managesBoards {
		if r.alerts != nil {
			r.alerts.replaceRoutes(r.current.alerts)
		}
	} else {
		r.legacyBoards = result.Boards
	}
	r.refreshPlaybackCatalog()
	result.Plan = RotationPlan{}
	result.Boards = nil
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
