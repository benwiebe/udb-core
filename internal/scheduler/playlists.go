package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
)

type playlist struct {
	id       string
	priority int
	boards   []plugins.BoardEntry
}

// PlaylistSchedule selects an ordered rotation for each minute of the local week.
type PlaylistSchedule struct {
	location *time.Location
	fallback *playlist
	byMinute [minutesPerWeek]*playlist
}

// NewPlaylistSchedule resolves playlist references against initialized boards.
// A nil schedule uses the top-level board rotation directly.
func NewPlaylistSchedule(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry) (*PlaylistSchedule, error) {
	if len(scheduling.Playlists) == 0 && scheduling.DefaultPlaylist == "" {
		return nil, nil
	}
	location, err := scheduleLocation(scheduling.Timezone)
	if err != nil {
		return nil, err
	}

	boardsByID := make(map[string]*plugins.BoardEntry)
	for _, board := range configured {
		if board.ID == "" {
			continue
		}
		if _, exists := boardsByID[board.ID]; exists {
			return nil, fmt.Errorf("duplicate board id %q", board.ID)
		}
		boardsByID[board.ID] = nil
	}
	for i := range initialized {
		if id := initialized[i].Config.ID; id != "" {
			boardsByID[id] = &initialized[i]
		}
	}

	schedule := &PlaylistSchedule{location: location, fallback: &playlist{boards: initialized}}
	playlistsByID := make(map[string]*playlist, len(scheduling.Playlists))

	// Process lower priorities first so equal-priority overlaps are detected
	// even if a higher-priority playlist covers the same time.
	playlists := slices.Clone(scheduling.Playlists)
	slices.SortStableFunc(playlists, func(a, b config.PlaylistConfig) int {
		return cmp.Compare(a.Priority, b.Priority)
	})
	for _, cfg := range playlists {
		if cfg.ID == "" {
			return nil, fmt.Errorf("playlist id must be nonempty")
		}
		if _, exists := playlistsByID[cfg.ID]; exists {
			return nil, fmt.Errorf("duplicate playlist id %q", cfg.ID)
		}
		if len(cfg.Boards) == 0 {
			return nil, fmt.Errorf("playlist %q must reference at least one board", cfg.ID)
		}

		p := &playlist{id: cfg.ID, priority: cfg.Priority, boards: make([]plugins.BoardEntry, 0, len(cfg.Boards))}
		for _, ref := range cfg.Boards {
			board, exists := boardsByID[ref.Board]
			if !exists {
				return nil, fmt.Errorf("playlist %q references unknown board %q", cfg.ID, ref.Board)
			}
			if board == nil {
				return nil, fmt.Errorf("playlist %q references board %q that could not be initialized", cfg.ID, ref.Board)
			}
			entry := *board
			if ref.DurationSeconds != nil {
				seconds := *ref.DurationSeconds
				if seconds < 0 || int64(seconds) > math.MaxInt64/int64(time.Second) {
					return nil, fmt.Errorf("playlist %q, board %q: durationSeconds must be between 0 and %d", cfg.ID, ref.Board, math.MaxInt64/int64(time.Second))
				}
				entry.Config.DurationSeconds = seconds
			}
			p.boards = append(p.boards, entry)
		}

		for i, window := range cfg.Windows {
			var overlap *playlist
			if err := eachWindowMinute(window, func(minute int) {
				current := schedule.byMinute[minute]
				if current != nil && current != p && current.priority == p.priority {
					overlap = current
					return
				}
				schedule.byMinute[minute] = p
			}); err != nil {
				return nil, fmt.Errorf("playlist %q, windows[%d]: %w", cfg.ID, i, err)
			}
			if overlap != nil {
				return nil, fmt.Errorf("playlists %q and %q overlap at priority %d", overlap.id, p.id, p.priority)
			}
		}
		playlistsByID[p.id] = p
	}
	if id := scheduling.DefaultPlaylist; id != "" {
		fallback := playlistsByID[id]
		if fallback == nil {
			return nil, fmt.Errorf("scheduling.default_playlist references unknown playlist %q", id)
		}
		schedule.fallback = fallback
	}
	return schedule, nil
}

func (s *PlaylistSchedule) at(now time.Time) *playlist {
	if p := s.byMinute[minuteOfWeek(now.In(s.location))]; p != nil {
		return p
	}
	return s.fallback
}

func (s *PlaylistSchedule) waitForChange(ctx context.Context, active *playlist) {
	for ctx.Err() == nil {
		now := time.Now().In(s.location)
		if s.at(now) != active {
			return
		}
		wait(ctx, untilNextScheduleCheck(now))
	}
}
