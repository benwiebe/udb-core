package scheduler

import (
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

type BoardOverrideSchedule struct {
	boards  []plugins.BoardEntry
	sources []types.SchedulingDatasource
	rules   []overrideRule
}

type overrideRule struct {
	configIndex int
	board       int
	priority    int
	duration    int
	condition   condition
}

// NewBoardOverrideSchedule resolves rule references and validates them against
// the scheduling catalogs of initialized datasources.
func NewBoardOverrideSchedule(
	configured []config.BoardOverrideConfig,
	boards config.BoardsConfig,
	initialized []plugins.BoardEntry,
	datasources config.DatasourcesConfig,
	loaded, started map[string]types.Datasource,
) (*BoardOverrideSchedule, error) {
	sources := &schedulingSources{catalog: schedulingCatalog(datasources, loaded, started), resolved: make(map[string]schedulingSource)}
	schedule, err := newBoardOverrideSchedule(configured, boards, initialized, sources, false)
	if schedule != nil {
		schedule.sources = sources.providers
	}
	return schedule, err
}

func newBoardOverrideSchedule(configured []config.BoardOverrideConfig, boards config.BoardsConfig, initialized []plugins.BoardEntry, sources *schedulingSources, reloading bool) (*BoardOverrideSchedule, error) {
	if len(configured) == 0 {
		return nil, nil
	}

	boardConfigs := make(map[string]config.BoardConfig)
	for _, board := range boards {
		if board.ID == "" {
			continue
		}
		if _, exists := boardConfigs[board.ID]; exists {
			return nil, fmt.Errorf("duplicate board id %q", board.ID)
		}
		boardConfigs[board.ID] = board
	}
	available := make(map[string]plugins.BoardEntry)
	for _, board := range initialized {
		available[board.Config.ID] = board
	}
	schedule := &BoardOverrideSchedule{}

	boardIndices := make(map[string]int)
	type boardPriority struct {
		board    string
		priority int
	}
	durations := make(map[boardPriority]int)
	for i, rule := range configured {
		boardConfig, exists := boardConfigs[rule.Board]
		if !exists {
			return nil, fmt.Errorf("board_overrides[%d]: unknown board %q", i, rule.Board)
		}
		seconds := boardConfig.EffectiveDurationSeconds()
		if rule.DurationSeconds != nil {
			seconds = *rule.DurationSeconds
		}
		if seconds <= 0 || int64(seconds) > math.MaxInt64/int64(time.Second) {
			return nil, fmt.Errorf("board_overrides[%d]: effective durationSeconds must be between 1 and %d", i, math.MaxInt64/int64(time.Second))
		}
		key := boardPriority{rule.Board, rule.Priority}
		if other, exists := durations[key]; exists && other != seconds {
			return nil, fmt.Errorf("board_overrides[%d]: rules for board %q at priority %d must agree on durationSeconds", i, rule.Board, rule.Priority)
		}
		durations[key] = seconds
		condition, err := compileCondition(rule.When, sources.resolve)
		if err != nil {
			return nil, fmt.Errorf("board_overrides[%d].when: %w", i, err)
		}
		board, ok := available[rule.Board]
		if !ok {
			if reloading {
				return nil, fmt.Errorf("board_overrides[%d]: board %q could not be initialized", i, rule.Board)
			}
			continue
		}
		index, exists := boardIndices[rule.Board]
		if !exists {
			index = len(schedule.boards)
			boardIndices[rule.Board] = index
			schedule.boards = append(schedule.boards, board)
		}
		schedule.rules = append(schedule.rules, overrideRule{i, index, rule.Priority, seconds, condition})
	}
	if len(schedule.rules) == 0 {
		return nil, nil
	}
	return schedule, nil
}

type overrideSelection struct {
	schedule *BoardOverrideSchedule
	matched  []bool
	winners  []*overrideRule
	priority int
	active   bool
}

func newOverrideSelection(schedule *BoardOverrideSchedule) *overrideSelection {
	if schedule == nil {
		return &overrideSelection{}
	}
	return &overrideSelection{
		schedule: schedule,
		matched:  make([]bool, len(schedule.rules)),
		winners:  make([]*overrideRule, len(schedule.boards)),
	}
}

func (s *overrideSelection) refresh(now time.Time, facts []datasourceFacts) {
	if s.schedule == nil {
		return
	}
	clear(s.winners)
	s.active = false
	for i := range s.schedule.rules {
		rule := &s.schedule.rules[i]
		mismatch := rule.condition.mismatch(now, facts)
		matches := mismatch.reason == ""
		if matches != s.matched[i] {
			logger := slog.With("board", s.schedule.boards[rule.board].Config.ID, "rule", rule.configIndex, "priority", rule.priority)
			if matches {
				logger.Info("board override condition matched")
			} else {
				logger.Info("board override condition stopped matching", "datasource", mismatch.datasource,
					"field", mismatch.field, "reason", mismatch.reason)
			}
			s.matched[i] = matches
		}
		if !matches || s.schedule.boards[rule.board].Health().Disabled() {
			continue
		}
		if winner := s.winners[rule.board]; winner == nil || rule.priority > winner.priority {
			s.winners[rule.board] = rule
		}
		if !s.active || rule.priority > s.priority {
			s.active = true
			s.priority = rule.priority
		}
	}
}

func (s *overrideSelection) eligible(board int) bool {
	winner := s.winners[board]
	return winner != nil && winner.priority == s.priority
}

func (s *overrideSelection) next(after int) (int, plugins.BoardEntry) {
	for offset := 1; offset <= len(s.winners); offset++ {
		index := (after + offset) % len(s.winners)
		if s.eligible(index) {
			entry := s.schedule.boards[index]
			seconds := s.winners[index].duration
			entry.Config.DurationSeconds = &seconds
			return index, entry
		}
	}
	panic("no eligible board in active override rotation")
}
