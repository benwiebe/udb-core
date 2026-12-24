package plugins

import udbctx "context"

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display/frames"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// AlertBinding identifies a runtime alert binding across configuration snapshots.
type AlertBinding struct{ health BoardHealth }

type AlertBoardEntry struct {
	Binding     *AlertBinding
	Board       types.AlertBoard
	Config      config.AlertBoardConfig
	EventType   string
	MinDuration time.Duration
	MaxDuration time.Duration
	Transform   frames.Plan
}

// LoadAlertBoards resolves factories and verifies their event contracts before
// datasources start publishing.
func LoadAlertBoards(pluginData PluginData, configs []config.AlertBoardConfig, sources map[string]types.Datasource, dims types.BoardDimensions, done StartupItemDone) ([]AlertBoardEntry, error) {
	return LoadAlertBoardsWithScaling(pluginData, configs, sources, dims, "", done)
}

func LoadAlertBoardsWithScaling(pluginData PluginData, configs []config.AlertBoardConfig, sources map[string]types.Datasource, dims types.BoardDimensions, scaling types.ScalingPolicy, done StartupItemDone) ([]AlertBoardEntry, error) {
	return LoadAlertBoardsWithContext(udbctx.Background(), &BoardInitializations{}, pluginData, configs, sources, dims, scaling, done)
}

func LoadAlertBoardsWithContext(ctx udbctx.Context, initializations *BoardInitializations, pluginData PluginData, configs []config.AlertBoardConfig, sources map[string]types.Datasource, dims types.BoardDimensions, scaling types.ScalingPolicy, done StartupItemDone) ([]AlertBoardEntry, error) {
	entries := make([]AlertBoardEntry, 0, len(configs))
	catalogs := make(map[string][]string)
	for i, cfg := range configs {
		entry, err := resolveAlertBoard(ctx, initializations, pluginData, cfg, sources, catalogs, dims, scaling, nil, "", frames.Plan{})
		done.report()
		if err != nil {
			var closers []types.BoardCloser
			for _, previous := range entries {
				if c, ok := previous.Board.(types.BoardCloser); ok {
					closers = append(closers, c)
				}
			}
			initializations.Close(closers)
			return nil, fmt.Errorf("alert_boards[%d] (%s/%s): %w", i, cfg.Plugin, cfg.BoardID, err)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func resolveAlertBoard(ctx udbctx.Context, initializations *BoardInitializations, pluginData PluginData, cfg config.AlertBoardConfig, sources map[string]types.Datasource, catalogs map[string][]string, dims types.BoardDimensions, scaling types.ScalingPolicy, board types.AlertBoard, eventType string, transform frames.Plan) (AlertBoardEntry, error) {
	entry := AlertBoardEntry{Config: cfg, Board: board, EventType: eventType, Transform: transform}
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
	initializedHere := false
	if entry.Board == nil {
		plugin, ok := pluginData.ById[cfg.Plugin].(library.UdbAlertBoardPlugin)
		if !ok {
			return entry, fmt.Errorf("plugin %q is unavailable or does not provide alert boards", cfg.Plugin)
		}
		holder := &initializingAlert{}
		var plan frames.Plan
		var alertType string
		err := initializations.Run(ctx, holder, func() error {
			factory := plugin.GetAlertBoardMap()[cfg.BoardID]
			if factory == nil {
				return fmt.Errorf("unknown alert board %q", cfg.BoardID)
			}
			candidate := factory()
			if nilInstance(candidate) {
				return fmt.Errorf("factory returned no alert board")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			var err error
			plan, err = frames.Choose(candidate.Sizing(), dims, scaling)
			if err != nil {
				return fmt.Errorf("board sizing: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := candidate.Init(ctx, cfg.Config, plan.Native); err != nil {
				return fmt.Errorf("board initialization failed")
			}
			holder.board = candidate
			alertType = candidate.AlertType()
			return nil
		})
		if err != nil {
			return entry, err
		}
		entry.Board, entry.Binding, entry.Transform, entry.EventType = holder.board, &AlertBinding{}, plan, alertType
		initializedHere = true
	}
	retire := func() {
		if initializedHere {
			if closer, ok := entry.Board.(types.BoardCloser); ok {
				initializations.Close([]types.BoardCloser{closer})
			}
		}
	}
	if strings.TrimSpace(entry.EventType) == "" {
		retire()
		return entry, fmt.Errorf("board did not declare an alert type")
	}
	if !slices.Contains(catalog, entry.EventType) {
		retire()
		return entry, fmt.Errorf("datasource %q does not publish alert type %q", cfg.Datasource, entry.EventType)
	}
	return entry, nil
}

// initializingAlert allows a successful late Init to be closed after it returns.
type initializingAlert struct{ board types.AlertBoard }

func (a *initializingAlert) Close() error {
	if closer, ok := a.board.(types.BoardCloser); ok {
		return closer.Close()
	}
	return nil
}
