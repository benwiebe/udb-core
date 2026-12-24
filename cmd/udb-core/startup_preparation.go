package main

import (
	"context"
	"log/slog"
	"sync"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

type preparationResult struct {
	index   int
	alert   bool
	regular []plugins.BoardEntry
	alerts  []plugins.AlertBoardEntry
}
type startupPreparation struct {
	mu                           sync.Mutex
	ctx                          context.Context
	group                        *plugins.BoardInitializations
	data                         plugins.PluginData
	config                       *config.RootConfig
	dims                         types.BoardDimensions
	catalog                      func() map[string]plugins.DatasourceDescriptor
	ready                        map[string]types.Datasource
	regular                      []plugins.BoardEntry
	regularStarted, alertStarted []bool
	pending                      int
	results                      chan preparationResult
	report                       plugins.StartupErrorReporter
	done                         plugins.StartupItemDone
	frozen                       bool
}

func newStartupPreparation(ctx context.Context, group *plugins.BoardInitializations, data plugins.PluginData, cfg *config.RootConfig, dims types.BoardDimensions, regular []plugins.BoardEntry, catalog func() map[string]plugins.DatasourceDescriptor, report plugins.StartupErrorReporter, done plugins.StartupItemDone) *startupPreparation {
	p := &startupPreparation{ctx: ctx, group: group, data: data, config: cfg, dims: dims, catalog: catalog, ready: make(map[string]types.Datasource), regular: regular, regularStarted: make([]bool, len(regular)), alertStarted: make([]bool, len(cfg.AlertBoards)), results: make(chan preparationResult, len(regular)+len(cfg.AlertBoards)), report: report, done: done}
	p.progress("", nil)
	return p
}

// progress is called after datasource initialization and readiness events.
func (p *startupPreparation) progress(id string, source types.Datasource) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen {
		return
	}
	if source != nil {
		p.ready[id] = source
	}
	catalog := p.catalog()
	for i, entry := range p.regular {
		if p.regularStarted[i] {
			continue
		}
		required := entry.DatasourceType()
		selected := entry.Config.Datasource
		if required == "" {
			if selected != "" {
				continue
			}
		} else if selected != "" {
			if descriptor, ok := catalog[selected]; !ok || descriptor.Type != required || p.ready[selected] == nil {
				continue
			}
		} else {
			unknown := false
			for _, cfg := range p.config.Datasources {
				if _, ok := catalog[cfg.Id]; !ok {
					unknown = true
					break
				}
			}
			if unknown {
				continue
			}
			count := 0
			for id, descriptor := range catalog {
				if descriptor.Type == required {
					selected = id
					count++
				}
			}
			if count != 1 || p.ready[selected] == nil {
				continue
			}
		}
		entry.Datasource = p.ready[selected]
		p.regularStarted[i] = true
		p.pending++
		go func(i int, entry plugins.BoardEntry) {
			entries := plugins.InitBoardsWithContext(p.ctx, p.group, []plugins.BoardEntry{entry}, p.dims, p.config.ScalingPolicy(), p.report, p.done)
			p.results <- preparationResult{index: i, regular: entries}
		}(i, entry)
	}
	for i, cfg := range p.config.AlertBoards {
		if p.alertStarted[i] || p.ready[cfg.Datasource] == nil {
			continue
		}
		p.alertStarted[i] = true
		p.pending++
		source := p.ready[cfg.Datasource]
		go func(i int, cfg config.AlertBoardConfig, source types.Datasource) {
			entries, err := plugins.LoadAlertBoardsWithContext(p.ctx, p.group, p.data, []config.AlertBoardConfig{cfg}, map[string]types.Datasource{cfg.Datasource: source}, p.dims, p.config.ScalingPolicy(), p.done)
			if err != nil {
				slog.Error("alert board unavailable", "plugin", cfg.Plugin, "board", cfg.BoardID, "err", err)
				if p.report != nil {
					p.report()
				}
			}
			p.results <- preparationResult{index: i, alert: true, alerts: entries}
		}(i, cfg, source)
	}
}

func (p *startupPreparation) finish() ([]plugins.BoardEntry, []plugins.AlertBoardEntry) {
	p.progress("", nil)
	p.mu.Lock()
	p.frozen = true
	pending := p.pending
	regularStarted := append([]bool(nil), p.regularStarted...)
	alertStarted := append([]bool(nil), p.alertStarted...)
	p.mu.Unlock()
	for i, started := range regularStarted {
		if !started {
			slog.Error("board datasource is unavailable", "board", p.regular[i].Config.BoardId)
			if p.report != nil {
				p.report()
			}
			if p.done != nil {
				p.done()
			}
		}
	}
	for i, started := range alertStarted {
		if !started {
			cfg := p.config.AlertBoards[i]
			slog.Error("alert datasource is unavailable", "plugin", cfg.Plugin, "board", cfg.BoardID)
			if p.report != nil {
				p.report()
			}
			if p.done != nil {
				p.done()
			}
		}
	}
	regular := make([][]plugins.BoardEntry, len(regularStarted))
	alerts := make([][]plugins.AlertBoardEntry, len(alertStarted))
	for range pending {
		result := <-p.results
		if result.alert {
			alerts[result.index] = result.alerts
		} else {
			regular[result.index] = result.regular
		}
	}
	var orderedRegular []plugins.BoardEntry
	var orderedAlerts []plugins.AlertBoardEntry
	for _, entries := range regular {
		orderedRegular = append(orderedRegular, entries...)
	}
	for _, entries := range alerts {
		orderedAlerts = append(orderedAlerts, entries...)
	}
	return orderedRegular, orderedAlerts
}

func (p *startupPreparation) discard(regular []plugins.BoardEntry, alerts []plugins.AlertBoardEntry) {
	var closers []types.BoardCloser
	for _, entry := range regular {
		if closer, ok := entry.Board.(types.BoardCloser); ok {
			closers = append(closers, closer)
		}
	}
	for _, entry := range alerts {
		if closer, ok := entry.Board.(types.BoardCloser); ok {
			closers = append(closers, closer)
		}
	}
	p.group.Close(closers)
}
