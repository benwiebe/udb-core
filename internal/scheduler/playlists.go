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
	"github.com/benwiebe/udb-plugin-library/types"
)

type playlist struct {
	id              string
	priority        int
	boards          []plugins.BoardEntry
	when            *condition
	entryConditions []*condition
	window          *[(minutesPerWeek + 63) / 64]uint64
}

// PlaylistSchedule resolves the normal rotation from weekly windows and facts.
type PlaylistSchedule struct {
	location    *time.Location
	fallback    *playlist
	byMinute    [minutesPerWeek]*playlist
	ordered     []*playlist
	byID        map[string]*playlist
	conditional bool
	sources     []types.SchedulingDatasource
}

// NewSchedules validates playlist and override conditions against the same
// datasource catalogs, so each provider is read once per evaluation.
func NewSchedules(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry,
	datasources config.DatasourcesConfig, loaded, started map[string]types.Datasource,
) (*PlaylistSchedule, *BoardOverrideSchedule, error) {
	plan, err := NewScheduleCompiler(configured, initialized, datasources, loaded, started).Compile(scheduling, false)
	return plan.playlists, plan.overrides, err
}

// ScheduleCompiler snapshots datasource fact catalogs so a reload can compile
// independently of rendering and fact reads.
type ScheduleCompiler struct {
	configured  config.BoardsConfig
	initialized []plugins.BoardEntry
	catalog     map[string]schedulingSourceInfo
}

func NewScheduleCompiler(configured config.BoardsConfig, initialized []plugins.BoardEntry, datasources config.DatasourcesConfig,
	loaded, started map[string]types.Datasource,
) *ScheduleCompiler {
	compiler := NewRuntimeScheduleCompiler(datasources, loaded, started)
	compiler.configured, compiler.initialized = configured, initialized
	return compiler
}

// NewRuntimeScheduleCompiler builds a compiler for CompileRotation without
// retaining any board instances.
func NewRuntimeScheduleCompiler(datasources config.DatasourcesConfig, loaded, started map[string]types.Datasource) *ScheduleCompiler {
	return &ScheduleCompiler{catalog: schedulingCatalog(datasources, loaded, started)}
}

func NewRuntimeScheduleCompilerWithCatalog(datasources config.DatasourcesConfig, catalog map[string]plugins.DatasourceDescriptor, started map[string]types.Datasource) *ScheduleCompiler {
	return &ScheduleCompiler{catalog: schedulingCatalogFromDescriptors(datasources, catalog, started)}
}

func (c *ScheduleCompiler) Compile(scheduling config.SchedulingConfig, reloading bool) (RotationPlan, error) {
	return c.compile(scheduling, c.configured, c.initialized, nil, reloading, false)
}

// CompileRotation builds the complete runtime selection for a configuration.
func (c *ScheduleCompiler) CompileRotation(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry, alerts []plugins.AlertBoardEntry, reloading bool) (RotationPlan, error) {
	return c.compile(scheduling, configured, initialized, alerts, reloading, true)
}

func (c *ScheduleCompiler) compile(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry, alerts []plugins.AlertBoardEntry, reloading, managesBoards bool) (RotationPlan, error) {
	initialized = slices.Clone(initialized)
	sources := &schedulingSources{catalog: c.catalog, resolved: make(map[string]schedulingSource)}
	playlists, err := newPlaylistSchedule(scheduling, configured, initialized, sources, reloading)
	if err != nil {
		return RotationPlan{}, fmt.Errorf("invalid playlist schedule: %w", err)
	}
	overrides, err := newBoardOverrideSchedule(scheduling.BoardOverrides, configured, initialized, sources, reloading)
	if err != nil {
		return RotationPlan{}, fmt.Errorf("invalid board override schedule: %w", err)
	}
	if playlists != nil {
		playlists.sources = sources.providers
	}
	if overrides != nil {
		overrides.sources = sources.providers
	}
	return RotationPlan{
		playlists: playlists, overrides: overrides, config: scheduling,
		boards: initialized, alerts: slices.Clone(alerts), managesBoards: managesBoards,
		providerIDs: sources.providerIDs,
	}, nil
}

// NewPlaylistSchedule resolves playlist references against initialized boards.
// A nil schedule uses the top-level board rotation directly.
func NewPlaylistSchedule(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry) (*PlaylistSchedule, error) {
	return newPlaylistSchedule(scheduling, configured, initialized, &schedulingSources{}, true)
}

func newPlaylistSchedule(scheduling config.SchedulingConfig, configured config.BoardsConfig, initialized []plugins.BoardEntry, sources *schedulingSources, reloading bool) (*PlaylistSchedule, error) {
	location, err := scheduleLocation(scheduling.Timezone)
	if err != nil {
		return nil, err
	}
	if len(scheduling.Playlists) == 0 && scheduling.DefaultPlaylist == "" {
		return nil, nil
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

	schedule := &PlaylistSchedule{
		location: location, fallback: &playlist{boards: initialized}, byID: make(map[string]*playlist, len(scheduling.Playlists)),
	}

	for _, cfg := range scheduling.Playlists {
		if cfg.ID == "" {
			return nil, fmt.Errorf("playlist id must be nonempty")
		}
		if _, exists := schedule.byID[cfg.ID]; exists {
			return nil, fmt.Errorf("duplicate playlist id %q", cfg.ID)
		}
		if len(cfg.Boards) == 0 {
			return nil, fmt.Errorf("playlist %q must reference at least one board", cfg.ID)
		}

		p := &playlist{id: cfg.ID, priority: cfg.Priority, boards: make([]plugins.BoardEntry, 0, len(cfg.Boards))}
		if cfg.When != nil {
			when, err := compileCondition(*cfg.When, sources.resolve)
			if err != nil {
				return nil, fmt.Errorf("playlist %q.when: %w", cfg.ID, err)
			}
			p.when = &when
			schedule.conditional = true
		}
		for i, ref := range cfg.Boards {
			board, exists := boardsByID[ref.Board]
			if !exists {
				return nil, fmt.Errorf("playlist %q references unknown board %q", cfg.ID, ref.Board)
			}
			if ref.DurationSeconds != nil {
				seconds := *ref.DurationSeconds
				if seconds < 0 || int64(seconds) > math.MaxInt64/int64(time.Second) {
					return nil, fmt.Errorf("playlist %q, board %q: durationSeconds must be between 0 and %d", cfg.ID, ref.Board, math.MaxInt64/int64(time.Second))
				}
			}
			var entryCondition *condition
			if ref.When != nil {
				when, err := compileCondition(*ref.When, sources.resolve)
				if err != nil {
					return nil, fmt.Errorf("playlist %q, boards[%d] %q.when: %w", cfg.ID, i, ref.Board, err)
				}
				entryCondition = &when
				schedule.conditional = true
			}
			if board == nil {
				if reloading {
					return nil, fmt.Errorf("playlist %q references board %q that could not be initialized", cfg.ID, ref.Board)
				}
				schedule.conditional = true
				continue
			}
			entry := *board
			if ref.DurationSeconds != nil {
				entry.Config.DurationSeconds = ref.DurationSeconds
			}
			p.boards = append(p.boards, entry)
			p.entryConditions = append(p.entryConditions, entryCondition)
		}

		if len(cfg.Windows) != 0 {
			p.window = new([(minutesPerWeek + 63) / 64]uint64)
			for i, window := range cfg.Windows {
				if err := eachWindowMinute(window, func(minute int) {
					p.window[minute/64] |= uint64(1) << (minute % 64)
				}); err != nil {
					return nil, fmt.Errorf("playlist %q, windows[%d]: %w", cfg.ID, i, err)
				}
			}
		}
		schedule.byID[p.id] = p
		schedule.ordered = append(schedule.ordered, p)
	}
	slices.SortStableFunc(schedule.ordered, func(a, b *playlist) int {
		return cmp.Compare(b.priority, a.priority)
	})

	// Keep rejecting equal-priority overlaps between playlists with only
	// weekly activation windows, even when a higher priority masks them.
	for _, p := range slices.Backward(schedule.ordered) {
		if p.when != nil || p.window == nil {
			continue
		}
		for minute := range schedule.byMinute {
			if !p.inWindow(minute) {
				continue
			}
			current := schedule.byMinute[minute]
			if current != nil && current.priority == p.priority {
				return nil, fmt.Errorf("playlists %q and %q overlap at priority %d", p.id, current.id, p.priority)
			}
			schedule.byMinute[minute] = p
		}
	}
	if id := scheduling.DefaultPlaylist; id != "" {
		fallback := schedule.byID[id]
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

func (p *playlist) inWindow(minute int) bool {
	return p.window[minute/64]&(uint64(1)<<(minute%64)) != 0
}

func (p *playlist) entryEligible(index int, now time.Time, facts []datasourceFacts) bool {
	if p.boards[index].Health().Disabled() {
		return false
	}
	if p.entryConditions == nil || p.entryConditions[index] == nil {
		return true
	}
	return p.entryConditions[index].mismatch(now, facts).reason == ""
}

func (p *playlist) nextEntry(start int, now time.Time, facts []datasourceFacts) int {
	for offset := range len(p.boards) {
		index := (start + offset) % len(p.boards)
		if p.entryEligible(index, now, facts) {
			return index
		}
	}
	return -1
}

func (p *playlist) eligible(now time.Time, facts []datasourceFacts) bool {
	return (p.when == nil || p.when.mismatch(now, facts).reason == "") && p.nextEntry(0, now, facts) >= 0
}

func (s *PlaylistSchedule) choose(now time.Time, facts []datasourceFacts) *playlist {
	if !s.conditional {
		active := s.at(now)
		if active != nil && active.eligible(now, facts) {
			return active
		}
		if s.fallback != nil && s.fallback.eligible(now, facts) {
			return s.fallback
		}
		return nil
	}
	minute := minuteOfWeek(now.In(s.location))
	for _, p := range s.ordered {
		if p.window == nil && p.when == nil {
			continue // A playlist without activation criteria can serve as the fallback.
		}
		if (p.window == nil || p.inWindow(minute)) && p.eligible(now, facts) {
			return p
		}
	}
	if s.fallback.eligible(now, facts) {
		return s.fallback
	}
	return nil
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
