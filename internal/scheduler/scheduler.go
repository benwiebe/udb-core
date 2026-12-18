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
	if len(boards) == 0 || r.reload != nil || r.playback != nil || r.alerts != nil || overrides != nil || (playlists != nil && playlists.conditional) {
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

// runBoard dispatches to the correct render path based on board type and holds
// for the configured duration before returning.
func (r *boardRotation) runBoard(ctx context.Context, entry plugins.BoardEntry) {
	r.renderBoardVisit(ctx, entry, time.Duration(entry.Config.DurationSeconds)*time.Second, false)
}

func (r *boardRotation) renderBoardVisit(ctx context.Context, entry plugins.BoardEntry, duration time.Duration, pinned bool) {
	boardID := entry.Config.ID
	if boardID == "" {
		boardID = entry.Config.BoardId
	}

	switch entry.Board.GetType() {
	case types.BoardTypeStatic:
		staticBoard, ok := entry.Board.(types.StaticBoard)
		if !ok {
			slog.Warn("board declared static but doesn't implement StaticBoard", "board", entry.Config.BoardId)
			return
		}
		frame := staticBoard.Render()
		r.render(ctx, frame, boardID)
		if pinned {
			r.holdFrame(ctx, nil, nil, func() { r.render(ctx, frame, boardID) })
		} else if duration > 0 {
			r.waitForFrame(ctx, duration, nil, frame, boardID)
		}

	case types.BoardTypeAnimated:
		animBoard, ok := entry.Board.(types.AnimatedBoard)
		if !ok {
			slog.Warn("board declared animated but doesn't implement AnimatedBoard", "board", entry.Config.BoardId)
			return
		}
		frames := animBoard.Render()
		if len(frames) == 0 {
			if pinned {
				r.holdFrame(ctx, nil, nil, func() {})
			}
			return
		}
		deadline := time.Now().Add(duration)
		for ctx.Err() == nil && (duration == 0 || time.Now().Before(deadline)) {
			for _, frame := range frames {
				if ctx.Err() != nil || (duration > 0 && !time.Now().Before(deadline)) {
					break
				}
				r.render(ctx, frame.Img, boardID)
				sleep := frame.Duration
				if duration > 0 {
					if remaining := time.Until(deadline); remaining < sleep {
						sleep = remaining
					}
				}
				r.waitForFrame(ctx, sleep, nil, frame.Img, boardID)
			}
			if duration == 0 && !pinned {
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
		r.runDynamic(ctx, boardID, duration, changed, dynBoard.Render)
	}
}

func (r *boardRotation) runDynamic(ctx context.Context, boardID string, duration time.Duration, changed <-chan struct{}, render func(types.RenderContext) types.AnimationFrame) {
	started := time.Now()
	deadline := started.Add(duration)
	for now := started; ctx.Err() == nil && (duration == 0 || now.Before(deadline)); now = time.Now() {
		frame := render(types.RenderContext{
			Now:          now,
			Elapsed:      now.Sub(started),
			SlotDuration: duration,
		})
		r.render(ctx, frame.Img, boardID)
		// Frame duration is measured from the render time, so slow renders don't drift.
		sleep := time.Until(now.Add(frame.Duration))
		if duration > 0 {
			sleep = min(sleep, time.Until(deadline))
		}
		r.waitForFrame(ctx, sleep, changed, frame.Img, boardID)
	}
}

func (r *boardRotation) render(ctx context.Context, img image.Image, boardID string) {
	if r.reload.acceptPowerOnly() {
		r.syncBrightness(ctx)
	}
	if ctx.Err() != nil || (r.playlists != nil && r.playlists.at(time.Now()) != r.activePlaylist) ||
		(r.checkVisit != nil && !r.checkVisit()) {
		return
	}
	select {
	case <-r.brightnessChecks:
		r.checkBrightness()
	default:
	}
	if err := r.display.Render(img); err != nil {
		slog.Error("render error", "board", boardID, "err", err)
		return
	}
	r.power.recordBoard(boardID)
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
