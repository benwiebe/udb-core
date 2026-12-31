package scheduler

import (
	"context"
	"image"
	"log/slog"
	"time"

	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

const schedulingFactsInterval = time.Second
const boardRetryDelay = 250 * time.Millisecond

func (r *boardRotation) runWithConditions(ctx context.Context, boards []plugins.BoardEntry, playlists *PlaylistSchedule, overrides *BoardOverrideSchedule) {
	if r.alerts != nil {
		if r.reload != nil {
			r.reload.alerts = r.alerts
		}
		r.alerts.open(ctx, r.power)
		defer r.alerts.close()
		r.alertChecks = r.alerts.ready
		defer func() { r.alertChecks = nil }()
	}
	r.reloadChecks = r.reload.notifications()
	defer func() { r.reloadChecks = nil }()
	if r.playback != nil {
		r.playbackChecks = r.playback.changed
		defer func() { r.playbackChecks = nil }()
	}
	for ctx.Err() == nil && !r.power.isOff(time.Now()) {
		if r.reload != nil {
			r.reload.accept()
			r.syncBrightness(ctx)
			if plan := r.reload.current; plan != nil {
				playlists, overrides = plan.playlists, plan.overrides
				if plan.managesBoards {
					boards = plan.boards
				}
			}
		}
		r.runPlan(ctx, boards, playlists, overrides)
		if r.reload == nil {
			return
		}
	}
}

func (r *boardRotation) runPlan(ctx context.Context, boards []plugins.BoardEntry, playlists *PlaylistSchedule, overrides *BoardOverrideSchedule) {
	var sources []types.SchedulingDatasource
	if overrides != nil {
		sources = overrides.sources
	} else if playlists != nil {
		sources = playlists.sources
	}
	facts := make([]datasourceFacts, len(sources))
	overridesSelection := newOverrideSelection(overrides)
	var timer *time.Timer
	if overrides != nil || playlists != nil {
		timer = time.NewTimer(schedulingFactsInterval)
		defer timer.Stop()
		r.selectionChecks = timer.C
	}
	defer func() {
		r.selectionChecks = nil
		r.checkVisit = nil
	}()
	automatic := &playlist{boards: boards}
	var nextCheck, evaluatedAt time.Time
	refresh := func(now time.Time) {
		if now.Before(nextCheck) || (timer == nil && !evaluatedAt.IsZero()) {
			return
		}
		readSchedulingFacts(sources, facts)
		overridesSelection.refresh(now, facts)
		if playlists != nil {
			automatic = playlists.choose(now, facts)
		}
		evaluatedAt = now
		if timer != nil {
			delay := schedulingFactsInterval - time.Duration(now.Nanosecond())
			if overrides == nil && !playlists.conditional {
				delay = untilNextScheduleCheck(now.In(playlists.location))
			}
			nextCheck = now.Add(delay)
			timer.Reset(time.Until(nextCheck))
		}
	}

	var activePlaylist, lastPublished *playlist
	var publishedAt, expiryAt time.Time
	var expiry *time.Timer
	defer func() {
		if expiry != nil {
			expiry.Stop()
		}
		r.playbackExpiry = nil
	}()
	evaluate := func(now time.Time) playbackIntent {
		refresh(now)
		activePlaylist = automatic
		intent := r.playback.current(now)
		if intent.mode == PlaybackPlaylist && playlists != nil {
			if selected := playlists.byID[intent.playlist]; selected != nil && selected.eligible(evaluatedAt, facts) {
				activePlaylist = selected
			}
		}
		if r.playback != nil && (lastPublished != activePlaylist || publishedAt != evaluatedAt) {
			r.playback.recordOptions(activePlaylist, playlists, evaluatedAt, facts)
			lastPublished, publishedAt = activePlaylist, evaluatedAt
		}
		if expiryAt != intent.until {
			expiryAt = intent.until
			if expiryAt.IsZero() {
				expiry.Stop()
				r.playbackExpiry = nil
			} else if expiry == nil {
				expiry = time.NewTimer(expiryAt.Sub(now))
				r.playbackExpiry = expiry.C
			} else {
				expiry.Reset(expiryAt.Sub(now))
				r.playbackExpiry = expiry.C
			}
		}
		return intent
	}

	var normal *playlist
	var lastFailed *plugins.BoardHealth
	var retryAt time.Time
	nextNormal := 0
	lastOverride := -1

	for ctx.Err() == nil {
		now := time.Now()
		if r.reload.rotationPending() || r.power.isOff(now) {
			return
		}
		if r.alerts != nil && r.alerts.hasPending(now) {
			r.playback.recordSelection(sourceAlert, -1)
			if r.runAlerts(ctx) {
				nextCheck = time.Time{}
			}
			continue
		}
		intent := evaluate(now)
		pinned := intent.mode == PlaybackPin
		jumpTo := -1
		if jump := intent.jump; jump != nil {
			available := !pinned && !overridesSelection.active && activePlaylist != nil &&
				jump.playlist == activePlaylist.id && jump.visit < len(activePlaylist.boards) &&
				activePlaylist.entryEligible(jump.visit, evaluatedAt, facts)
			if r.playback.takeJump(jump, available) {
				jumpTo = jump.visit
			}
		}
		var entry plugins.BoardEntry
		currentOverride, currentEntry := -1, -1
		switch {
		case pinned:
			entry = boards[intent.board]
			if entry.Health().Disabled() {
				r.playback.releaseFailedPin()
				continue
			}
			r.playback.recordSelection(sourcePin, -1)
		case overridesSelection.active:
			currentOverride, entry = overridesSelection.next(lastOverride)
			lastOverride = currentOverride
			r.playback.recordSelection(sourceOverride, -1)
			slog.Debug("showing board override", "board", entry.Config.ID, "priority", overridesSelection.priority)
		default:
			if lastOverride >= 0 && activePlaylist != nil {
				slog.Info("resuming playlist after board override", "playlist", activePlaylist.id)
			}
			lastOverride = -1
			if activePlaylist != normal {
				normal = activePlaylist
				nextNormal = 0
			}
			if normal != nil {
				currentEntry = jumpTo
				if currentEntry < 0 {
					currentEntry = normal.nextEntry(nextNormal, evaluatedAt, facts)
				}
				if currentEntry >= 0 {
					entry = normal.boards[currentEntry]
					nextNormal = (currentEntry + 1) % len(normal.boards)
				}
			}
			if currentEntry < 0 {
				r.playback.recordSelection(sourceIdle, -1)
			} else {
				r.playback.recordSelection(sourcePlaylist, currentEntry)
			}
		}

		visit, cancel := context.WithCancel(ctx)
		indefinite := pinned || ((currentOverride >= 0 || currentEntry >= 0) && entry.Config.EffectiveDurationSeconds() == 0)
		health := entry.Health()
		retrying := health != nil && health == lastFailed && now.Before(retryAt)
		r.checkVisit = func() bool {
			now := time.Now()
			if (r.reload.rotationPending() && (retrying || indefinite || (currentOverride < 0 && currentEntry < 0))) || r.power.isOff(now) {
				cancel()
				return false
			}
			if r.alerts != nil && r.alerts.hasPending(now) {
				cancel()
				return false
			}
			next := evaluate(now)
			var valid bool
			switch {
			case next.jump != nil:
			case pinned:
				valid = next.mode == PlaybackPin && next.board == intent.board
			case next.mode == PlaybackPin:
			case currentOverride >= 0:
				valid = overridesSelection.active && overridesSelection.eligible(currentOverride)
			default:
				valid = !overridesSelection.active && activePlaylist == normal &&
					(currentEntry < 0 || normal.entryEligible(currentEntry, evaluatedAt, facts))
			}
			if !valid {
				cancel()
			}
			return valid
		}
		if retrying {
			timer := time.NewTimer(time.Until(retryAt))
			r.holdFrame(visit, timer.C, nil, func() {})
			timer.Stop()
			retrying = false
		}
		var outcome visitOutcome
		if visit.Err() != nil {
			outcome = visitInterrupted
		} else if pinned {
			outcome = r.renderBoardVisit(visit, entry, 0, true)
		} else if currentOverride < 0 && currentEntry < 0 {
			if r.blank == nil {
				r.blank = image.NewGray(image.Rect(0, 0, 1, 1))
			}
			idle := r.blank
			if r.degraded != nil && len(boards) == 0 && !r.alerts.HasRoutes() {
				idle = r.degraded
			}
			draw := func() { r.render(visit, idle, "") }
			draw()
			r.holdFrame(visit, nil, nil, draw)
		} else {
			outcome = r.runBoard(visit, entry)
		}
		if outcome == visitFailed {
			lastFailed, retryAt = health, time.Now().Add(boardRetryDelay)
			if pinned {
				r.playback.releaseFailedPin()
			}
			nextCheck, evaluatedAt = time.Time{}, time.Time{}
		}
		cancel()
		r.checkVisit = nil
	}
}
