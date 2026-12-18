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
	activePlaylist := &playlist{boards: boards}
	var nextCheck, evaluatedAt time.Time
	refresh := func(now time.Time) {
		if now.Before(nextCheck) {
			return
		}
		readSchedulingFacts(sources, facts)
		overridesSelection.refresh(now, facts)
		if playlists != nil {
			activePlaylist = playlists.choose(now, facts)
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

	var normal *playlist
	nextNormal := 0
	lastOverride := -1

	for ctx.Err() == nil {
		now := time.Now()
		if r.reload.rotationPending() || r.power.isOff(now) {
			return
		}
		if r.alerts != nil && r.alerts.hasPending(now) {
			if r.runAlerts(ctx) {
				nextCheck = time.Time{}
			}
			continue
		}
		refresh(now)
		var entry plugins.BoardEntry
		currentOverride, currentEntry := -1, -1
		if overridesSelection.active {
			currentOverride, entry = overridesSelection.next(lastOverride)
			lastOverride = currentOverride
			slog.Debug("showing board override", "board", entry.Config.ID, "priority", overridesSelection.priority)
		} else {
			if lastOverride >= 0 && activePlaylist != nil {
				slog.Info("resuming playlist after board override", "playlist", activePlaylist.id)
			}
			lastOverride = -1
			if activePlaylist != normal {
				normal = activePlaylist
				nextNormal = 0
			}
			if normal != nil {
				currentEntry = normal.nextEntry(nextNormal, evaluatedAt, facts)
				if currentEntry >= 0 {
					entry = normal.boards[currentEntry]
					nextNormal = (currentEntry + 1) % len(normal.boards)
				}
			}
		}

		visit, cancel := context.WithCancel(ctx)
		r.checkVisit = func() bool {
			now := time.Now()
			if r.reload.rotationPending() || r.power.isOff(now) {
				cancel()
				return false
			}
			if r.alerts != nil && r.alerts.hasPending(now) {
				cancel()
				return false
			}
			refresh(now)
			var valid bool
			if currentOverride >= 0 {
				valid = overridesSelection.active && overridesSelection.eligible(currentOverride)
			} else {
				valid = !overridesSelection.active && activePlaylist == normal &&
					(currentEntry < 0 || normal.entryEligible(currentEntry, evaluatedAt, facts))
			}
			if !valid {
				cancel()
			}
			return valid
		}
		if currentOverride < 0 && currentEntry < 0 {
			if r.blank == nil {
				r.blank = image.NewGray(image.Rect(0, 0, 1, 1))
			}
			draw := func() { r.render(visit, r.blank, "") }
			draw()
			r.holdFrame(visit, nil, nil, draw)
		} else {
			r.runBoard(visit, entry)
		}
		cancel()
		r.checkVisit = nil
	}
}
