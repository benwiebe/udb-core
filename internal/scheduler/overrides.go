package scheduler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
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
	condition   overrideCondition
}

type overrideCondition struct {
	source     int
	datasource string
	field      string
	expected   any
	operator   comparisonOperator
	children   []overrideCondition
	any        bool
}

type schedulingSource struct {
	index  int
	fields map[string]types.SchedulingField
	loaded bool
}

type comparisonOperator string

const (
	compareEqual   comparisonOperator = "equals"
	compareAtMost  comparisonOperator = "lte"
	compareAtLeast comparisonOperator = "gte"
)

// NewBoardOverrideSchedule resolves rule references and validates them against
// the scheduling catalogs of initialized datasources.
func NewBoardOverrideSchedule(
	configured []config.BoardOverrideConfig,
	boards config.BoardsConfig,
	initialized []plugins.BoardEntry,
	datasources config.DatasourcesConfig,
	loaded, started map[string]types.Datasource,
) (*BoardOverrideSchedule, error) {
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
	sourceIDs := make(map[string]int)
	for _, source := range datasources {
		sourceIDs[source.Id]++
	}

	schedule := &BoardOverrideSchedule{}
	sources := make(map[string]schedulingSource)
	resolveSource := func(id string) (schedulingSource, error) {
		if source, exists := sources[id]; exists {
			return source, nil
		}
		switch sourceIDs[id] {
		case 0:
			return schedulingSource{}, fmt.Errorf("unknown datasource %q", id)
		case 1:
		default:
			return schedulingSource{}, fmt.Errorf("duplicate datasource id %q", id)
		}
		source := schedulingSource{index: -1}
		if ds := loaded[id]; ds != nil {
			provider, ok := ds.(types.SchedulingDatasource)
			if !ok {
				return source, fmt.Errorf("datasource %q does not expose scheduling facts", id)
			}
			source.fields = provider.SchedulingFields()
			source.loaded = true
		}
		if ds, ok := started[id].(types.SchedulingDatasource); ok {
			source.index = len(schedule.sources)
			schedule.sources = append(schedule.sources, ds)
		}
		sources[id] = source
		return source, nil
	}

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
		seconds := boardConfig.DurationSeconds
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
		condition, err := compileCondition(rule.When, resolveSource)
		if err != nil {
			return nil, fmt.Errorf("board_overrides[%d].when: %w", i, err)
		}
		board, ok := available[rule.Board]
		if !ok {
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

func compileCondition(cfg config.ConditionConfig, resolve func(string) (schedulingSource, error)) (overrideCondition, error) {
	if cfg.All != nil || cfg.Any != nil {
		if (cfg.All != nil && cfg.Any != nil) || cfg.Datasource != "" || cfg.Field != "" ||
			cfg.Equals != nil || cfg.LTE != nil || cfg.GTE != nil {
			return overrideCondition{}, fmt.Errorf("use exactly one comparison, all group, or any group")
		}
		group, name := cfg.All, "all"
		if cfg.Any != nil {
			group, name = cfg.Any, "any"
		}
		if len(*group) == 0 {
			return overrideCondition{}, fmt.Errorf("%s must contain at least one condition", name)
		}
		condition := overrideCondition{children: make([]overrideCondition, 0, len(*group)), any: cfg.Any != nil}
		for i, child := range *group {
			compiled, err := compileCondition(child, resolve)
			if err != nil {
				return overrideCondition{}, fmt.Errorf("%s[%d]: %w", name, i, err)
			}
			condition.children = append(condition.children, compiled)
		}
		return condition, nil
	}
	if cfg.Datasource == "" || cfg.Field == "" {
		return overrideCondition{}, fmt.Errorf("a comparison requires datasource and field")
	}
	var operator comparisonOperator
	var operand json.RawMessage
	for _, comparison := range [...]struct {
		operator comparisonOperator
		operand  json.RawMessage
	}{
		{compareEqual, cfg.Equals},
		{compareAtMost, cfg.LTE},
		{compareAtLeast, cfg.GTE},
	} {
		if comparison.operand == nil {
			continue
		}
		if operator != "" {
			return overrideCondition{}, fmt.Errorf("a comparison requires exactly one of equals, lte, or gte")
		}
		operator, operand = comparison.operator, comparison.operand
	}
	if operator == "" {
		return overrideCondition{}, fmt.Errorf("a comparison requires exactly one of equals, lte, or gte")
	}

	var expected any
	if err := json.Unmarshal(operand, &expected); err != nil {
		return overrideCondition{}, fmt.Errorf("invalid %s value: %w", operator, err)
	}
	if operator != compareEqual {
		if _, ok := expected.(float64); !ok {
			return overrideCondition{}, fmt.Errorf("%s must be a finite number", operator)
		}
	} else if _, boolean := expected.(bool); !boolean {
		if _, enum := expected.(string); !enum {
			return overrideCondition{}, fmt.Errorf("equals must be a string or boolean")
		}
	}
	source, err := resolve(cfg.Datasource)
	if err != nil {
		return overrideCondition{}, err
	}
	if source.loaded {
		field, exists := source.fields[cfg.Field]
		if !exists {
			return overrideCondition{}, fmt.Errorf("datasource %q has no scheduling field %q", cfg.Datasource, cfg.Field)
		}
		switch {
		case field.Numeric:
			if operator == compareEqual {
				return overrideCondition{}, fmt.Errorf("numeric field %q on datasource %q requires lte or gte", cfg.Field, cfg.Datasource)
			}
		case operator != compareEqual:
			return overrideCondition{}, fmt.Errorf("%s requires a numeric field, but %q on datasource %q is not numeric", operator, cfg.Field, cfg.Datasource)
		case len(field.EnumValues) == 0:
			if _, ok := expected.(bool); !ok {
				return overrideCondition{}, fmt.Errorf("datasource %q field %q requires a boolean", cfg.Datasource, cfg.Field)
			}
		default:
			if value, ok := expected.(string); !ok || !slices.Contains(field.EnumValues, value) {
				return overrideCondition{}, fmt.Errorf("datasource %q field %q requires one of %v", cfg.Datasource, cfg.Field, field.EnumValues)
			}
		}
	}
	return overrideCondition{source: source.index, datasource: cfg.Datasource, field: cfg.Field, expected: expected, operator: operator}, nil
}

type conditionMismatch struct {
	datasource string
	field      string
	reason     string
}

type datasourceFacts struct {
	current  map[string]types.SchedulingFact
	previous map[string]types.SchedulingFact
}

func (c overrideCondition) mismatch(now time.Time, facts []datasourceFacts) conditionMismatch {
	if c.children != nil {
		var failure conditionMismatch
		for _, child := range c.children {
			mismatch := child.mismatch(now, facts)
			if c.any && mismatch.reason == "" {
				return conditionMismatch{}
			}
			if !c.any && mismatch.reason != "" {
				return mismatch
			}
			if failure.reason == "" || mismatch.reason == "fact expired" {
				failure = mismatch
			}
		}
		return failure
	}
	failure := conditionMismatch{datasource: c.datasource, field: c.field}
	if c.source < 0 {
		failure.reason = "datasource unavailable"
		return failure
	}
	snapshot := facts[c.source]
	if fact, ok := snapshot.current[c.field]; ok {
		switch {
		case !fact.ValidUntil.After(now):
			failure.reason = "fact expired"
		case !c.matchesValue(fact.Value):
			failure.reason = "fact changed"
		}
	} else if previous, ok := snapshot.previous[c.field]; ok && !previous.ValidUntil.After(now) {
		failure.reason = "fact expired"
	} else {
		failure.reason = "fact unavailable"
	}
	return failure
}

func (c overrideCondition) matchesValue(value any) bool {
	if c.operator == compareEqual {
		return value == c.expected
	}
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return false
	}
	threshold := c.expected.(float64)
	if c.operator == compareAtMost {
		return number <= threshold
	}
	return number >= threshold
}

type overrideSelection struct {
	schedule *BoardOverrideSchedule
	facts    []datasourceFacts
	matched  []bool
	winners  []*overrideRule
	priority int
	active   bool
}

func newOverrideSelection(schedule *BoardOverrideSchedule) *overrideSelection {
	return &overrideSelection{
		schedule: schedule,
		facts:    make([]datasourceFacts, len(schedule.sources)),
		matched:  make([]bool, len(schedule.rules)),
		winners:  make([]*overrideRule, len(schedule.boards)),
	}
}

func (s *overrideSelection) refresh(now time.Time) {
	for i, source := range s.schedule.sources {
		s.facts[i] = datasourceFacts{current: source.SchedulingFacts(), previous: s.facts[i].current}
	}
	clear(s.winners)
	s.active = false
	for i := range s.schedule.rules {
		rule := &s.schedule.rules[i]
		mismatch := rule.condition.mismatch(now, s.facts)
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
		if !matches {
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
			entry.Config.DurationSeconds = s.winners[index].duration
			return index, entry
		}
	}
	panic("no eligible board in active override rotation")
}
