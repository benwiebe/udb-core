package plugins

import udbctx "context"

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display/frames"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// BoardRuntime builds candidates using only plugin and datasource instances
// established at startup. A successful candidate can be installed by the caller.
type BoardRuntime struct {
	ctx             udbctx.Context
	initializations *BoardInitializations
	plugins         PluginData
	sources         map[string]types.Datasource
	catalog         map[string]DatasourceDescriptor
	unknownSources  bool
	dims            types.BoardDimensions
	scaling         types.ScalingPolicy
	alerts          map[string][]string
}

func (r *BoardRuntime) SetContext(ctx udbctx.Context) { r.ctx = ctx }

func (r *BoardRuntime) SetInitializations(g *BoardInitializations) { r.initializations = g }

func (r *BoardRuntime) SetScalingPolicy(policy types.ScalingPolicy) {
	r.scaling = policy
}

func NewBoardRuntime(plugins PluginData, sources map[string]types.Datasource, dims types.BoardDimensions) *BoardRuntime {
	catalog := make(map[string]DatasourceDescriptor, len(sources))
	for id, source := range sources {
		catalog[id] = DescribeDatasource(source)
	}
	return NewBoardRuntimeWithCatalog(plugins, catalog, sources, dims)
}

func NewBoardRuntimeWithCatalog(plugins PluginData, catalog map[string]DatasourceDescriptor, sources map[string]types.Datasource, dims types.BoardDimensions) *BoardRuntime {
	alerts := make(map[string][]string)
	for id, source := range sources {
		if provider, ok := source.(types.AlertDatasource); ok {
			alerts[id] = slices.Clone(provider.AlertTypes())
		}
	}
	return &BoardRuntime{ctx: udbctx.Background(), initializations: &BoardInitializations{}, plugins: plugins, sources: sources, catalog: maps.Clone(catalog), dims: dims, alerts: alerts}
}

// SetConfiguredSources records whether an instance's type could not be learned.
func (r *BoardRuntime) SetConfiguredSources(configured config.DatasourcesConfig) {
	r.unknownSources = false
	for _, row := range configured {
		if _, exists := r.catalog[row.Id]; !exists {
			r.unknownSources = true
		}
	}
}

// KeepStarted updates the catalog before the runtime is handed to the editor.
func (r *BoardRuntime) KeepStarted(sources map[string]types.Datasource) {
	r.sources = sources
	maps.DeleteFunc(r.alerts, func(id string, _ []string) bool { return sources[id] == nil })
}

// AddReadySource makes a recovered source available to future candidates.
// The caller serializes this with candidate preparation.
func (r *BoardRuntime) AddReadySource(id string, source types.Datasource) {
	if r.sources == nil {
		r.sources = make(map[string]types.Datasource)
	}
	if r.catalog == nil {
		r.catalog = make(map[string]DatasourceDescriptor)
	}
	r.sources[id] = source
	r.catalog[id] = DescribeDatasource(source)
	if provider, ok := source.(types.AlertDatasource); ok {
		r.alerts[id] = slices.Clone(provider.AlertTypes())
	}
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

// Recover prepares independently recoverable rows for one newly ready source.
// A failure of one board does not prevent other boards from being restored.
func (r *BoardRuntime) Recover(previous BoardSnapshot, sourceID string) BoardSnapshot {
	next := BoardSnapshot{regular: slices.Clone(previous.regular), alerts: slices.Clone(previous.alerts)}
	descriptor, known := r.catalog[sourceID]
	if !known || descriptor.Type == "" || r.sources[sourceID] == nil {
		return next
	}
	for i, entry := range next.regular {
		if entry.Board != nil || (entry.Config.Datasource != "" && entry.Config.Datasource != sourceID) {
			continue
		}
		plugin, ok := r.plugins.ById[entry.Config.Plugin].(library.UdbBoardPlugin)
		if !ok {
			continue
		}
		factory := plugin.GetBoardMap()[entry.Config.BoardId]
		if factory == nil {
			continue
		}
		board := factory()
		if nilInstance(board) || !hasBoardRenderer(board) || board.GetDatasourceType() != descriptor.Type {
			continue
		}
		source, err := r.resolveBoardDatasource(entry.Config.Datasource, descriptor.Type)
		var plan frames.Plan
		if err == nil {
			plan, err = frames.Choose(BoardSizing(board), r.dims, r.scaling)
		}
		if err == nil {
			err = r.initializations.Run(r.ctx, board, func() error { return board.Init(r.ctx, entry.Config.Config, source, plan.Native) })
		}
		if err != nil {
			slog.Error("recovered board unavailable", "board", entry.Config.BoardId, "err", err)
			continue
		}
		next.regular[i] = BoardEntry{Instance: &BoardInstance{datasourceType: descriptor.Type}, Board: board, Name: board.GetName(), Config: entry.Config, Datasource: source, Transform: plan}
	}
	catalogs := maps.Clone(r.alerts)
	for i, entry := range next.alerts {
		if entry.Board != nil || entry.Config.Datasource != sourceID {
			continue
		}
		recovered, err := resolveAlertBoard(r.ctx, r.initializations, r.plugins, entry.Config, r.sources, catalogs, r.dims, r.scaling, nil, "", frames.Plan{})
		if err != nil {
			slog.Error("recovered alert board unavailable", "board", entry.Config.BoardID, "err", err)
			continue
		}
		next.alerts[i] = recovered
	}
	return next
}

func (r *BoardRuntime) Prepare(previous BoardSnapshot, cfg *config.RootConfig) (BoardSnapshot, error) {
	return r.PrepareContext(r.ctx, previous, cfg)
}

func (r *BoardRuntime) PrepareContext(ctx udbctx.Context, previous BoardSnapshot, cfg *config.RootConfig) (result BoardSnapshot, resultErr error) {
	next := NewBoardSnapshot(cfg, nil, nil)
	defer func() {
		if resultErr != nil {
			r.Discard(previous, next)
		}
	}()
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
		entry, err := r.prepareBoard(ctx, row, previous.regular, regular.used, timing[i])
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
		var transform frames.Plan
		for j, entry := range previous.alerts {
			if !alerts.used[j] && entry.Board != nil && sameAlertInstance(row, entry.Config) {
				alerts.used[j] = true
				reused, eventType, binding, transform = entry.Board, entry.EventType, entry.Binding, entry.Transform
				break
			}
		}
		entry, err := resolveAlertBoard(ctx, r.initializations, r.plugins, row, r.sources, catalogs, r.dims, r.scaling, reused, eventType, transform)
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

func (r *BoardRuntime) prepareBoard(ctx udbctx.Context, row config.BoardConfig, previous []BoardEntry, used []bool, reuse int) (BoardEntry, error) {
	entry := BoardEntry{Config: row}
	if duration := row.EffectiveDurationSeconds(); duration < 0 || int64(duration) > math.MaxInt64/int64(time.Second) {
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
			if _, err := r.resolveBoardDatasource(row.Datasource, old.Instance.datasourceType); err != nil {
				return entry, err
			}
		}
		entry.Instance, entry.Board, entry.Name, entry.Datasource, entry.Transform = old.Instance, old.Board, old.Name, old.Datasource, old.Transform
		return entry, nil
	}
	entry.Board = factory()
	if nilInstance(entry.Board) {
		return entry, fmt.Errorf("factory returned no board")
	}
	if !hasBoardRenderer(entry.Board) {
		return entry, fmt.Errorf("board does not implement a rendering interface")
	}
	entry.Instance = &BoardInstance{datasourceType: entry.Board.GetDatasourceType()}
	source, err := r.resolveBoardDatasource(row.Datasource, entry.Instance.datasourceType)
	if err != nil {
		return entry, err
	}
	entry.Datasource = source
	plan, err := frames.Choose(BoardSizing(entry.Board), r.dims, r.scaling)
	if err != nil {
		return entry, fmt.Errorf("board sizing: %w", err)
	}
	entry.Transform = plan
	if err := r.initializations.Run(ctx, entry.Board, func() error { return entry.Board.Init(ctx, row.Config, source, plan.Native) }); err != nil {
		return entry, fmt.Errorf("board initialization failed; check the plugin configuration")
	}
	entry.Name = entry.Board.GetName()
	return entry, nil
}

func (r *BoardRuntime) resolveBoardDatasource(id, required string) (types.Datasource, error) {
	if id != "" {
		descriptor, exists := r.catalog[id]
		if !exists {
			return nil, fmt.Errorf("datasource %q is unavailable", id)
		}
		if required == "" || descriptor.Type != required {
			return nil, fmt.Errorf("datasource %q is incompatible with this board", id)
		}
		if r.sources[id] == nil {
			return nil, fmt.Errorf("datasource %q is unavailable", id)
		}
		return r.sources[id], nil
	}
	if required == "" {
		return nil, nil
	}

	if r.unknownSources {
		return nil, fmt.Errorf("select a datasource explicitly because a configured source has an unknown type")
	}
	var matchedID string
	for id, descriptor := range r.catalog {
		if descriptor.Type != required {
			continue
		}
		if matchedID != "" {
			return nil, fmt.Errorf("select a datasource explicitly because multiple sources have type %q", required)
		}
		matchedID = id
	}
	if matchedID == "" {
		return nil, fmt.Errorf("no configured datasource has type %q", required)
	}
	if r.sources[matchedID] == nil {
		return nil, fmt.Errorf("datasource %q is unavailable", matchedID)
	}
	return r.sources[matchedID], nil
}

func sameBoardInstance(a, b config.BoardConfig) bool {
	return a.Plugin == b.Plugin && a.BoardId == b.BoardId && a.Datasource == b.Datasource && sameJSON(a.Config, b.Config)
}

func sameBoardConfig(a, b config.BoardConfig) bool {
	return a.ID == b.ID && equalIntPointer(a.DurationSeconds, b.DurationSeconds) && sameBoardInstance(a, b)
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

// Discard closes successfully initialized instances unique to an unsubmitted candidate.
func (r *BoardRuntime) Discard(previous, candidate BoardSnapshot) {
	regular := make(map[*BoardInstance]bool)
	alerts := make(map[*AlertBinding]bool)
	for _, entry := range previous.regular {
		if entry.Instance != nil {
			regular[entry.Instance] = true
		}
	}
	for _, entry := range previous.alerts {
		if entry.Binding != nil {
			alerts[entry.Binding] = true
		}
	}
	var closers []types.BoardCloser
	for _, entry := range candidate.regular {
		if entry.Instance != nil && !regular[entry.Instance] {
			regular[entry.Instance] = true
			if c, ok := entry.Board.(types.BoardCloser); ok {
				closers = append(closers, c)
			}
		}
	}
	for _, entry := range candidate.alerts {
		if entry.Binding != nil && !alerts[entry.Binding] {
			alerts[entry.Binding] = true
			if c, ok := entry.Board.(types.BoardCloser); ok {
				closers = append(closers, c)
			}
		}
	}
	r.initializations.Close(closers)
}
