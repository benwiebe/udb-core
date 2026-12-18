package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// BoardRuntime builds candidates using only plugin and datasource instances
// established at startup. A successful candidate can be installed by the caller.
type BoardRuntime struct {
	plugins PluginData
	sources map[string]types.Datasource
	dims    types.BoardDimensions
	alerts  map[string][]string
}

func NewBoardRuntime(plugins PluginData, sources map[string]types.Datasource, dims types.BoardDimensions) *BoardRuntime {
	alerts := make(map[string][]string)
	for id, source := range sources {
		if provider, ok := source.(types.AlertDatasource); ok {
			alerts[id] = slices.Clone(provider.AlertTypes())
		}
	}
	return &BoardRuntime{plugins: plugins, sources: sources, dims: dims, alerts: alerts}
}

// KeepStarted updates the catalog before the runtime is handed to the editor.
func (r *BoardRuntime) KeepStarted(sources map[string]types.Datasource) {
	r.sources = sources
	maps.DeleteFunc(r.alerts, func(id string, _ []string) bool { return sources[id] == nil })
}

// BoardSnapshot keeps configured rows even if startup could not initialize them.
type BoardSnapshot struct {
	regular []BoardEntry
	alerts  []AlertBoardEntry
}

func NewBoardSnapshot(cfg *config.RootConfig, regular []BoardEntry, alerts []AlertBoardEntry) BoardSnapshot {
	snapshot := BoardSnapshot{
		regular: make([]BoardEntry, len(cfg.Boards)),
		alerts:  make([]AlertBoardEntry, len(cfg.AlertBoards)),
	}
	for i, row := range cfg.Boards {
		snapshot.regular[i].Config = row
		if len(regular) > 0 && sameBoardConfig(row, regular[0].Config) {
			snapshot.regular[i] = regular[0]
			regular = regular[1:]
		}
	}
	for i, row := range cfg.AlertBoards {
		snapshot.alerts[i].Config = row
		if len(alerts) > 0 && sameAlertConfig(row, alerts[0].Config) {
			snapshot.alerts[i] = alerts[0]
			alerts = alerts[1:]
		}
	}
	return snapshot
}

// Matches compares the configured rows in display order, including inactive ones.
func (s BoardSnapshot) Matches(cfg *config.RootConfig) bool {
	return slices.EqualFunc(s.regular, cfg.Boards, func(entry BoardEntry, row config.BoardConfig) bool {
		return sameBoardConfig(entry.Config, row)
	}) && slices.EqualFunc(s.alerts, cfg.AlertBoards, func(entry AlertBoardEntry, row config.AlertBoardConfig) bool {
		return sameAlertConfig(entry.Config, row)
	})
}

func (s BoardSnapshot) Boards() []BoardEntry {
	entries := make([]BoardEntry, 0, len(s.regular))
	for _, entry := range s.regular {
		if entry.Board != nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func (s BoardSnapshot) AlertBoards() []AlertBoardEntry {
	entries := make([]AlertBoardEntry, 0, len(s.alerts))
	for _, entry := range s.alerts {
		if entry.Board != nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func (r *BoardRuntime) Prepare(previous BoardSnapshot, cfg *config.RootConfig) (BoardSnapshot, error) {
	next := NewBoardSnapshot(cfg, nil, nil)
	regular := matchRows(cfg.Boards, previous.regular, func(row config.BoardConfig, entry BoardEntry) bool {
		return sameBoardConfig(row, entry.Config)
	})
	alerts := matchRows(cfg.AlertBoards, previous.alerts, func(row config.AlertBoardConfig, entry AlertBoardEntry) bool {
		return sameAlertConfig(row, entry.Config)
	})

	// Reserve existing IDs before matching renamed or newly named rows.
	timing := make([]int, len(cfg.Boards))
	for i, row := range cfg.Boards {
		timing[i] = -1
		if regular.matches[i] >= 0 || row.ID == "" {
			continue
		}
		for j, entry := range previous.regular {
			if !regular.used[j] && entry.Board != nil && row.ID == entry.Config.ID && sameBoardInstance(row, entry.Config) {
				timing[i], regular.used[j] = j, true
				break
			}
		}
	}
	ids := make(map[string]int)
	for _, row := range cfg.Boards {
		ids[row.ID]++
	}
	for i, row := range cfg.Boards {
		if regular.matches[i] >= 0 {
			next.regular[i] = previous.regular[regular.matches[i]]
			next.regular[i].Config = row
			continue
		}
		if row.ID != strings.TrimSpace(row.ID) || (row.ID != "" && ids[row.ID] > 1) {
			return BoardSnapshot{}, fmt.Errorf("boards[%d]: id %q must be unique and have no surrounding whitespace", i, row.ID)
		}
		entry, err := r.prepareBoard(row, previous.regular, regular.used, timing[i])
		if err != nil {
			return BoardSnapshot{}, fmt.Errorf("boards[%d] (%s/%s): %w", i, row.Plugin, row.BoardId, err)
		}
		next.regular[i] = entry
	}

	catalogs := maps.Clone(r.alerts)
	for i, row := range cfg.AlertBoards {
		if alerts.matches[i] >= 0 {
			next.alerts[i] = previous.alerts[alerts.matches[i]]
			next.alerts[i].Config = row
			continue
		}
		var reused types.AlertBoard
		var eventType string
		var binding *AlertBinding
		for j, entry := range previous.alerts {
			if !alerts.used[j] && entry.Board != nil && sameAlertInstance(row, entry.Config) {
				alerts.used[j] = true
				reused, eventType, binding = entry.Board, entry.EventType, entry.Binding
				break
			}
		}
		entry, err := resolveAlertBoard(r.plugins, row, r.sources, catalogs, r.dims, reused, eventType)
		if err != nil {
			return BoardSnapshot{}, fmt.Errorf("alert_boards[%d] (%s/%s): %w", i, row.Plugin, row.BoardID, err)
		}
		if reused != nil {
			entry.Binding = binding
		}
		next.alerts[i] = entry
	}
	return next, nil
}

type rowMatches struct {
	matches []int
	used    []bool
}

// Match exact rows first so a change never consumes an unchanged duplicate.
func matchRows[C, E any](rows []C, entries []E, equal func(C, E) bool) rowMatches {
	result := rowMatches{matches: make([]int, len(rows)), used: make([]bool, len(entries))}
	for i, row := range rows {
		result.matches[i] = -1
		for j, entry := range entries {
			if !result.used[j] && equal(row, entry) {
				result.matches[i] = j
				result.used[j] = true
				break
			}
		}
	}
	return result
}

func (r *BoardRuntime) prepareBoard(row config.BoardConfig, previous []BoardEntry, used []bool, reuse int) (BoardEntry, error) {
	entry := BoardEntry{Config: row}
	if row.DurationSeconds < 0 || int64(row.DurationSeconds) > math.MaxInt64/int64(time.Second) {
		return entry, fmt.Errorf("durationSeconds is outside the supported range")
	}
	plugin, ok := r.plugins.ById[row.Plugin].(library.UdbBoardPlugin)
	if !ok {
		return entry, fmt.Errorf("plugin %q is unavailable or does not provide boards", row.Plugin)
	}
	factory := plugin.GetBoardMap()[row.BoardId]
	if factory == nil {
		return entry, fmt.Errorf("unknown board %q", row.BoardId)
	}
	if reuse < 0 {
		for i, old := range previous {
			if !used[i] && old.Board != nil && sameBoardInstance(row, old.Config) {
				reuse = i
				used[i] = true
				break
			}
		}
	}
	if reuse >= 0 {
		old := previous[reuse]
		if old.Instance != nil {
			if _, err := resolveBoardDatasource(row.Datasource, old.Instance.datasourceType, r.sources); err != nil {
				return entry, err
			}
		}
		entry.Instance, entry.Board, entry.Name, entry.Datasource = old.Instance, old.Board, old.Name, old.Datasource
		return entry, nil
	}
	entry.Board = factory()
	if entry.Board == nil {
		return entry, fmt.Errorf("factory returned no board")
	}
	entry.Instance = &BoardInstance{datasourceType: entry.Board.GetDatasourceType()}
	source, err := resolveBoardDatasource(row.Datasource, entry.Instance.datasourceType, r.sources)
	if err != nil {
		return entry, err
	}
	entry.Datasource = source
	if err := entry.Board.Init(row.Config, source, r.dims); err != nil {
		return entry, fmt.Errorf("initialize board: %w", err)
	}
	entry.Name = entry.Board.GetName()
	return entry, nil
}

func resolveBoardDatasource(id, required string, sources map[string]types.Datasource) (types.Datasource, error) {
	if id != "" {
		source := sources[id]
		if source == nil {
			return nil, fmt.Errorf("datasource %q is unavailable", id)
		}
		if required == "" || source.GetType() != required {
			return nil, fmt.Errorf("datasource %q is incompatible with this board", id)
		}
		return source, nil
	}
	if required == "" {
		return nil, nil
	}

	var matched types.Datasource
	for _, source := range sources {
		if source.GetType() != required {
			continue
		}
		if matched != nil {
			return nil, fmt.Errorf("select a datasource explicitly because multiple sources have type %q", required)
		}
		matched = source
	}
	if matched == nil {
		return nil, fmt.Errorf("no running datasource has type %q", required)
	}
	return matched, nil
}

func sameBoardInstance(a, b config.BoardConfig) bool {
	return a.Plugin == b.Plugin && a.BoardId == b.BoardId && a.Datasource == b.Datasource && sameJSON(a.Config, b.Config)
}

func sameBoardConfig(a, b config.BoardConfig) bool {
	return a.ID == b.ID && a.DurationSeconds == b.DurationSeconds && sameBoardInstance(a, b)
}

func sameAlertInstance(a, b config.AlertBoardConfig) bool {
	return a.Plugin == b.Plugin && a.BoardID == b.BoardID && a.Datasource == b.Datasource && sameJSON(a.Config, b.Config)
}

func sameAlertConfig(a, b config.AlertBoardConfig) bool {
	return equalIntPointer(a.MinDurationSeconds, b.MinDurationSeconds) &&
		equalIntPointer(a.MaxDurationSeconds, b.MaxDurationSeconds) && sameAlertInstance(a, b)
}

func equalIntPointer(a, b *int) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if !json.Valid(a) || !json.Valid(b) {
		return false
	}
	var left, right any
	for _, item := range []struct {
		data json.RawMessage
		dest *any
	}{{a, &left}, {b, &right}} {
		decoder := json.NewDecoder(bytes.NewReader(item.data))
		decoder.UseNumber()
		if decoder.Decode(item.dest) != nil {
			return false
		}
	}
	return reflect.DeepEqual(left, right)
}

// RunningAlertBoards limits runtime alert routing to datasources that started.
func RunningAlertBoards(entries []AlertBoardEntry, sources map[string]types.Datasource) []AlertBoardEntry {
	entries = slices.Clone(entries)
	return slices.DeleteFunc(entries, func(entry AlertBoardEntry) bool {
		return sources[entry.Config.Datasource] == nil
	})
}
