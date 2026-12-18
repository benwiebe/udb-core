package plugins

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// AlertBinding identifies a runtime alert binding across configuration snapshots.
type AlertBinding struct{ marker byte }

type AlertBoardEntry struct {
	Binding     *AlertBinding
	Board       types.AlertBoard
	Config      config.AlertBoardConfig
	EventType   string
	MinDuration time.Duration
	MaxDuration time.Duration
}

// LoadAlertBoards resolves factories and verifies their event contracts before
// datasources start publishing.
func LoadAlertBoards(pluginData PluginData, configs []config.AlertBoardConfig, sources map[string]types.Datasource, dims types.BoardDimensions, done StartupItemDone) ([]AlertBoardEntry, error) {
	entries := make([]AlertBoardEntry, 0, len(configs))
	catalogs := make(map[string][]string)
	for i, cfg := range configs {
		entry, err := resolveAlertBoard(pluginData, cfg, sources, catalogs, dims, nil, "")
		done.report()
		if err != nil {
			return nil, fmt.Errorf("alert_boards[%d] (%s/%s): %w", i, cfg.Plugin, cfg.BoardID, err)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func resolveAlertBoard(pluginData PluginData, cfg config.AlertBoardConfig, sources map[string]types.Datasource, catalogs map[string][]string, dims types.BoardDimensions, board types.AlertBoard, eventType string) (AlertBoardEntry, error) {
	entry := AlertBoardEntry{Config: cfg, Board: board, EventType: eventType}
	for _, bound := range []struct {
		name string
		raw  *int
		dest *time.Duration
	}{
		{"minDurationSeconds", cfg.MinDurationSeconds, &entry.MinDuration},
		{"maxDurationSeconds", cfg.MaxDurationSeconds, &entry.MaxDuration},
	} {
		if bound.raw == nil {
			continue
		}
		const maxSeconds = math.MaxInt64 / int64(time.Second)
		if *bound.raw <= 0 || int64(*bound.raw) > maxSeconds {
			return entry, fmt.Errorf("%s must be between 1 and %d", bound.name, maxSeconds)
		}
		*bound.dest = time.Duration(*bound.raw) * time.Second
	}
	if entry.MaxDuration > 0 && entry.MinDuration > entry.MaxDuration {
		return entry, fmt.Errorf("minDurationSeconds exceeds maxDurationSeconds")
	}
	if strings.TrimSpace(cfg.Datasource) == "" {
		return entry, fmt.Errorf("datasource is required")
	}
	catalog, known := catalogs[cfg.Datasource]
	if !known {
		ds, exists := sources[cfg.Datasource]
		if !exists {
			return entry, fmt.Errorf("datasource %q is unknown or failed to initialize", cfg.Datasource)
		}
		source, ok := ds.(types.AlertDatasource)
		if !ok {
			return entry, fmt.Errorf("datasource %q does not publish alerts", cfg.Datasource)
		}
		catalog = source.AlertTypes()
		catalogs[cfg.Datasource] = catalog
	}
	if entry.Board == nil {
		plugin, ok := pluginData.ById[cfg.Plugin].(library.UdbAlertBoardPlugin)
		if !ok {
			return entry, fmt.Errorf("plugin %q is unavailable or does not provide alert boards", cfg.Plugin)
		}
		factory := plugin.GetAlertBoardMap()[cfg.BoardID]
		if factory == nil {
			return entry, fmt.Errorf("unknown alert board %q", cfg.BoardID)
		}
		entry.Board = factory()
		entry.Binding = &AlertBinding{}
		if entry.Board == nil {
			return entry, fmt.Errorf("factory returned no alert board")
		}
		if err := entry.Board.Init(cfg.Config, dims); err != nil {
			return entry, fmt.Errorf("initialize board: %w", err)
		}
		entry.EventType = entry.Board.AlertType()
	}
	if strings.TrimSpace(entry.EventType) == "" {
		return entry, fmt.Errorf("board did not declare an alert type")
	}
	if !slices.Contains(catalog, entry.EventType) {
		return entry, fmt.Errorf("datasource %q does not publish alert type %q", cfg.Datasource, entry.EventType)
	}
	return entry, nil
}
