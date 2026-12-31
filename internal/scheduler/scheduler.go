package scheduler

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"time"

	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/display/frames"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

// Run displays the active playlist or the fallback board rotation until ctx is cancelled.
func Run(ctx context.Context, d display.Display, boards []plugins.BoardEntry, playlists *PlaylistSchedule) {
	runRotation(ctx, d, boards, playlists, nil)
}

func runRotation(ctx context.Context, d display.Display, boards []plugins.BoardEntry, playlists *PlaylistSchedule, power *PowerController) {
	r := newBoardRotation(ctx, d, power)
	defer r.stopBrightnessTimer()
	r.run(ctx, boards, playlists, nil)
}

func newBoardRotation(ctx context.Context, d display.Display, power *PowerController) *boardRotation {
	setter, _ := d.(display.BrightnessSetter)
	r := &boardRotation{display: d, power: power, brightness: setter}
	r.syncBrightness(ctx)
	return r
}

func (r *boardRotation) stopBrightnessTimer() {
	if r.brightnessTimer != nil {
		r.brightnessTimer.Stop()
	}
}

func (r *boardRotation) run(ctx context.Context, boards []plugins.BoardEntry, playlists *PlaylistSchedule, overrides *BoardOverrideSchedule) {
	tracked := false
	for _, entry := range boards {
		if entry.Instance != nil {
			tracked = true
			break
		}
	}
	if tracked || len(boards) == 0 || r.reload != nil || r.playback != nil || r.alerts != nil || overrides != nil || (playlists != nil && playlists.conditional) {
		r.runWithConditions(ctx, boards, playlists, overrides)
		return
	}
	r.playlists = playlists
	if playlists == nil {
		r.runBoards(ctx, boards)
		return
	}
	for ctx.Err() == nil {
		now := time.Now()
		if r.power.isOff(now) {
			return
		}
		active := playlists.at(now)
		r.activePlaylist = active
		playlistCtx, cancel := context.WithCancel(ctx)
		go func() {
			playlists.waitForChange(playlistCtx, active)
			cancel()
		}()
		r.runBoards(playlistCtx, active.boards)
		cancel()
	}
}

// RunScheduled starts a new rotation on each wake and suspends rendering
// before closing the display. The caller owns final display shutdown.
func RunScheduled(ctx context.Context, d display.ScheduledDisplay, boards []plugins.BoardEntry, playlists *PlaylistSchedule, schedule *PowerSchedule) {
	power := NewPowerController(schedule)
	runDisplaySchedule(ctx, d, power, nil, nil, func(active context.Context) {
		runRotation(active, d, boards, playlists, power)
	})
}

func runDisplaySchedule(ctx context.Context, d display.ScheduledDisplay, power *PowerController, reload *rotationReload, onOffHours func(), run func(context.Context)) {
	if power == nil {
		run(ctx)
		return
	}
	awake := true
	for ctx.Err() == nil {
		reload.accept()
		if power.isOff(time.Now()) {
			if onOffHours != nil {
				onOffHours()
			}
			if awake {
				err := d.Sleep()
				power.recordTransition(true, err)
				if err != nil {
					slog.Error("failed to put display to sleep", "err", err)
					wait(ctx, 5*time.Second)
					continue
				}
				awake = false
				slog.Info("display asleep")
			}
			power.waitForChange(ctx, true, reload)
			continue
		}
		if !awake {
			err := d.Wake()
			power.recordTransition(false, err)
			if err != nil {
				slog.Error("failed to wake display", "err", err)
				wait(ctx, 5*time.Second)
				continue
			}
			awake = true
			slog.Info("display woke")
			continue
		}

		active, cancel := context.WithCancel(ctx)
		go func() {
			power.waitForChange(active, false, nil)
			cancel()
		}()
		run(active)
		cancel()
	}
}

type boardRotation struct {
	display          display.Display
	blank            image.Image
	degraded         image.Image
	playlists        *PlaylistSchedule
	activePlaylist   *playlist
	power            *PowerController
	schedule         *PowerSchedule
	brightness       display.BrightnessSetter
	brightnessTimer  *time.Timer
	brightnessChecks <-chan time.Time
	brightnessLevel  int
	selectionChecks  <-chan time.Time
	alerts           *AlertQueue
	alertChecks      <-chan struct{}
	reload           *rotationReload
	reloadChecks     <-chan struct{}
	playback         *PlaybackController
	playbackChecks   <-chan struct{}
	playbackExpiry   <-chan time.Time
	checkVisit       func() bool
}

func (r *boardRotation) runBoards(ctx context.Context, boards []plugins.BoardEntry) {
	for ctx.Err() == nil {
		for _, entry := range boards {
			if ctx.Err() != nil {
				return
			}
			r.runBoard(ctx, entry)
		}
	}
}

var (
	errInvalidFrame         = errors.New("invalid board frame")
	errInvalidFrameDuration = errors.New("invalid frame duration")
	errNoValidFrame         = errors.New("visit ended without a valid frame")
)

type visitOutcome uint8

const (
	visitInterrupted visitOutcome = iota
	visitCompleted
	visitFailed
)

func finishVisit(parent, visit context.Context, deadline time.Time, valid, displayFailure bool, renderErr error) (visitOutcome, error) {
	if parent.Err() != nil {
		return visitInterrupted, nil
	}
	if renderErr != nil {
		return visitFailed, renderErr
	}
	if !deadline.IsZero() && (!time.Now().Before(deadline) || errors.Is(visit.Err(), context.DeadlineExceeded)) {
		if displayFailure {
			return visitInterrupted, nil
		}
		if valid {
			return visitCompleted, nil
		}
		return visitFailed, errNoValidFrame
	}
	return visitInterrupted, nil
}

func recordBoardVisit(health *plugins.BoardHealth, boardID string, outcome visitOutcome, err error) {
	switch outcome {
	case visitCompleted:
		health.Succeeded()
	case visitFailed:
		reason := "The board renderer returned an error."
		switch {
		case errors.Is(err, errInvalidFrame):
			reason = "The board returned a nil or incorrectly sized frame."
		case errors.Is(err, errInvalidFrameDuration):
			reason = "The board returned a non-positive frame duration."
		case errors.Is(err, errNoValidFrame):
			reason = "The visit ended without a valid frame."
		}
		count, disabled := health.FailedReason(reason)
		slog.Error("board visit failed", "board", boardID, "reason", reason, "err", err, "consecutiveFailures", count, "disabled", disabled)
		if disabled {
			slog.Error("board disabled; reinitialize it or restart Core to retry", "board", boardID)
		}
	}
}

// runBoard dispatches through the board's rendering interface.
func (r *boardRotation) runBoard(ctx context.Context, entry plugins.BoardEntry) visitOutcome {
	return r.renderBoardVisit(ctx, entry, time.Duration(entry.Config.EffectiveDurationSeconds())*time.Second, false)
}

func (r *boardRotation) renderBoardVisit(parent context.Context, entry plugins.BoardEntry, duration time.Duration, pinned bool) (outcome visitOutcome) {
	ctx := parent
	var cancel context.CancelFunc
	var deadline time.Time
	if duration > 0 && !pinned {
		deadline = time.Now().Add(duration)
		ctx, cancel = context.WithDeadline(parent, deadline)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	defer cancel()
	boardID := entry.Config.ID
	if boardID == "" {
		boardID = entry.Config.BoardId
	}
	var valid, displayFailure bool
	var renderErr error
	defer func() {
		outcome, renderErr = finishVisit(parent, ctx, deadline, valid, displayFailure, renderErr)
		recordBoardVisit(entry.Health(), boardID, outcome, renderErr)
	}()
	switch board := entry.Board.(type) {
	case types.StaticBoard:
		var raw image.Image
		var err error
		r.callBoard(ctx, func() { raw, err = board.Render(ctx) })
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			renderErr = err
			return
		}
		frame, err := transformFrame(entry.Transform, raw)
		if err != nil {
			renderErr = errInvalidFrame
			return
		}
		valid = true
		if !r.render(ctx, frame, boardID) && ctx.Err() == nil {
			displayFailure = true
		}
		if pinned || duration == 0 {
			r.holdFrame(ctx, nil, nil, func() { r.render(ctx, frame, boardID) })
		} else {
			r.waitForFrame(ctx, duration, nil, frame, boardID)
		}
	case types.DynamicBoard:
		var changed <-chan struct{}
		if entry.Datasource != nil {
			changed = entry.Datasource.DataChanged()
		}
		valid, displayFailure, renderErr = r.runDynamic(ctx, boardID, duration, changed, entry.Transform, board.Render)
	default:
		renderErr = errors.New("board does not implement a rendering interface")
	}
	return
}

func (r *boardRotation) runDynamic(ctx context.Context, boardID string, duration time.Duration, changed <-chan struct{}, plan frames.Plan, render func(context.Context, types.RenderContext) (types.AnimationFrame, error)) (valid, displayFailure bool, renderErr error) {
	started := time.Now()
	deadline := started.Add(duration)
	overruns := 0
	for now := started; ctx.Err() == nil && (duration == 0 || now.Before(deadline)); now = time.Now() {
		var frame types.AnimationFrame
		var err error
		r.callBoard(ctx, func() {
			frame, err = render(ctx, types.RenderContext{Now: now, Elapsed: now.Sub(started), SlotDuration: duration})
		})
		if ctx.Err() != nil || (duration > 0 && !time.Now().Before(deadline)) {
			return
		}
		if err != nil {
			renderErr = err
			return
		}
		if frame.Duration <= 0 {
			renderErr = errInvalidFrameDuration
			return
		}
		transformed, err := transformFrame(plan, frame.Img)
		if err != nil {
			renderErr = errInvalidFrame
			return
		}
		valid = true
		if !r.render(ctx, transformed, boardID) && ctx.Err() == nil {
			displayFailure = true
		}
		sleep := time.Until(now.Add(frame.Duration))
		wakeOnChange := changed
		if sleep <= 0 {
			overruns++
			if overruns == 3 {
				slog.Warn("board rendering repeatedly exceeded its frame duration", "board", boardID)
			}
			// Bound a sustained overrun even if the datasource continuously signals.
			sleep = 10 * time.Millisecond
			wakeOnChange = nil
		} else {
			overruns = 0
		}
		if duration > 0 {
			sleep = min(sleep, time.Until(deadline))
		}
		r.waitForFrame(ctx, sleep, wakeOnChange, transformed, boardID)
	}
	return
}

// callBoard lets scheduler events cancel a cooperative render without making
// another call into the same board. The watcher owns scheduler state only while
// the render call is in progress; the display loop joins it before continuing.
func (r *boardRotation) callBoard(ctx context.Context, call func()) {
	if r.checkVisit == nil {
		call()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-r.alertChecks:
			case <-r.reloadChecks:
				if r.reload.acceptPowerOnly() {
					r.syncBrightness(ctx)
				}
			case <-r.selectionChecks:
			case <-r.playbackChecks:
			case <-r.playbackExpiry:
			}
			if !r.checkVisit() {
				return
			}
		}
	}()
	call()
	close(stop)
	<-done
}

func transformFrame(plan frames.Plan, frame image.Image) (image.Image, error) {
	// Hand-built scheduler entries in callers without initialization have no
	// sizing plan. Initialized application boards always carry one.
	if plan.Native.Width == 0 {
		if frame == nil {
			return nil, errors.New("board returned a nil frame")
		}
		return frame, nil
	}
	return plan.Apply(frame)
}

func (r *boardRotation) render(ctx context.Context, img image.Image, boardID string) bool {
	if r.reload.acceptPowerOnly() {
		r.syncBrightness(ctx)
	}
	if ctx.Err() != nil || (r.playlists != nil && r.playlists.at(time.Now()) != r.activePlaylist) ||
		(r.checkVisit != nil && !r.checkVisit()) {
		return false
	}
	select {
	case <-r.brightnessChecks:
		r.checkBrightness()
	default:
	}
	if err := r.display.Render(img); err != nil {
		slog.Error("render error", "board", boardID, "err", err)
		return false
	}
	r.power.recordBoard(boardID)
	return true
}

func (r *boardRotation) waitForFrame(ctx context.Context, duration time.Duration, changed <-chan struct{}, frame image.Image, boardID string) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	r.holdFrame(ctx, timer.C, changed, func() {
		// The board still owns this slot and its original frame deadline.
		r.render(ctx, frame, boardID)
	})
}

func (r *boardRotation) holdFrame(ctx context.Context, deadline <-chan time.Time, changed <-chan struct{}, redraw func()) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline:
			return
		case <-changed:
			return
		case <-r.alertChecks:
			if r.checkVisit != nil && !r.checkVisit() {
				return
			}
		case <-r.reloadChecks:
			if r.reload.acceptPowerOnly() && r.syncBrightness(ctx) {
				redraw()
			}
			if r.checkVisit != nil && !r.checkVisit() {
				return
			}
		case <-r.selectionChecks:
			if r.checkVisit != nil && !r.checkVisit() {
				return
			}
		case <-r.playbackChecks:
			if r.checkVisit != nil && !r.checkVisit() {
				return
			}
		case <-r.playbackExpiry:
			if r.checkVisit != nil && !r.checkVisit() {
				return
			}
		case <-r.brightnessChecks:
			if ctx.Err() == nil && r.checkBrightness() {
				redraw()
			}
		}
	}
}

func (r *boardRotation) checkBrightness() bool {
	now := time.Now().In(r.schedule.location)
	r.brightnessTimer.Reset(untilNextScheduleCheck(now))
	return r.setBrightness(now)
}

func (r *boardRotation) syncBrightness(ctx context.Context) bool {
	if r.brightness == nil || ctx.Err() != nil {
		return false
	}
	state, _ := r.power.snapshot()
	r.schedule = state.schedule
	now := time.Now()
	if r.schedule != nil && r.schedule.brightness != nil {
		delay := untilNextScheduleCheck(now.In(r.schedule.location))
		if r.brightnessTimer == nil {
			r.brightnessTimer = time.NewTimer(delay)
			r.brightnessChecks = r.brightnessTimer.C
		} else {
			r.brightnessTimer.Reset(delay)
		}
		return r.setBrightness(now)
	}
	r.stopBrightnessTimer()
	r.brightnessTimer, r.brightnessChecks = nil, nil
	return r.brightnessLevel != 0 && r.setBrightness(now)
}

func (r *boardRotation) setBrightness(now time.Time) bool {
	if r.power.isOff(now) {
		return false
	}
	level := r.schedule.brightnessAt(now)
	if level == r.brightnessLevel {
		return false
	}
	r.brightness.SetBrightness(level)
	r.brightnessLevel = level
	slog.Info("display brightness set", "brightness", level)
	return true
}
