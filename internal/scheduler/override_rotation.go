package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/benwiebe/udb-core/internal/plugins"
)

const schedulingFactsInterval = time.Second

func (r *boardRotation) runWithOverrides(ctx context.Context, boards []plugins.BoardEntry, playlists *PlaylistSchedule, power *PowerSchedule, overrides *BoardOverrideSchedule) {
	selection := newOverrideSelection(overrides)
	timer := time.NewTimer(schedulingFactsInterval)
	defer timer.Stop()
	r.selectionChecks = timer.C
	var nextCheck time.Time
	refresh := func(now time.Time) {
		if !now.Before(nextCheck) {
			selection.refresh(now)
			nextCheck = now.Add(schedulingFactsInterval - time.Duration(now.Nanosecond()))
			timer.Reset(time.Until(nextCheck))
		}
	}
	defer func() {
		r.selectionChecks = nil
		r.checkVisit = nil
	}()

	fallback := &playlist{boards: boards}
	playlistAt := func(now time.Time) *playlist {
		if playlists != nil {
			return playlists.at(now)
		}
		return fallback
	}
	var normal *playlist
	nextNormal := 0
	lastOverride := -1

	for ctx.Err() == nil {
		now := time.Now()
		if power != nil && power.isOff(now) {
			return
		}
		refresh(now)
		var entry plugins.BoardEntry
		currentOverride := -1
		if selection.active {
			currentOverride, entry = selection.next(lastOverride)
			lastOverride = currentOverride
			slog.Debug("showing board override", "board", entry.Config.ID, "priority", selection.priority)
		} else {
			if lastOverride >= 0 {
				slog.Info("resuming playlist after board override", "playlist", playlistAt(now).id)
			}
			lastOverride = -1
			if active := playlistAt(now); active != normal {
				normal = active
				nextNormal = 0
			}
			entry = normal.boards[nextNormal]
			nextNormal = (nextNormal + 1) % len(normal.boards)
		}

		visit, cancel := context.WithCancel(ctx)
		r.checkVisit = func() bool {
			now := time.Now()
			refresh(now)
			var valid bool
			if currentOverride >= 0 {
				valid = selection.active && selection.eligible(currentOverride)
			} else {
				valid = !selection.active && playlistAt(now) == normal
			}
			if !valid || (power != nil && power.isOff(now)) {
				cancel()
				return false
			}
			return true
		}
		r.runBoard(visit, entry)
		cancel()
		r.checkVisit = nil
	}
}
