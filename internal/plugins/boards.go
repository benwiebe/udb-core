package plugins

import udbctx "context"

import (
	"fmt"
	"log/slog"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display/frames"
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// BoardInstance identifies an initialized regular board across configuration snapshots.
type BoardInstance struct {
	datasourceType string
	health         BoardHealth
}

// BoardEntry holds a resolved board with its config and wired datasource.
type BoardEntry struct {
	Instance    *BoardInstance
	Board       types.Board
	Name        string
	Config      config.BoardConfig
	Datasource  types.Datasource
	Unavailable bool
	Transform   frames.Plan
}

// DatasourceType returns the type discovered when the instance was created.
func (e BoardEntry) DatasourceType() string {
	if e.Instance != nil {
		return e.Instance.datasourceType
	}
	if e.Board == nil {
		return ""
	}
	return e.Board.GetDatasourceType()
}

// LoadBoards resolves board instances from plugin data and config.
func LoadBoards(pluginData PluginData, boardConfigs config.BoardsConfig, report StartupErrorReporter, done StartupItemDone) []BoardEntry {
	boards := make([]BoardEntry, 0, len(boardConfigs))
	for _, boardConfig := range boardConfigs {
		plugin := pluginData.ById[boardConfig.Plugin]
		if plugin == nil {
			slog.Error("plugin not found or failed to load", "plugin", boardConfig.Plugin)
			report.notify()
			done.report()
			continue
		}

		typedPlugin, ok := plugin.(udb_plugin_library.UdbBoardPlugin)
		if !ok {
			slog.Error("plugin cannot provide boards", "plugin", plugin.GetName())
			report.notify()
			done.report()
			continue
		}

		factory := typedPlugin.GetBoardMap()[boardConfig.BoardId]
		if factory == nil {
			slog.Error("plugin does not contain board", "plugin", plugin.GetName(), "board", boardConfig.BoardId)
			report.notify()
			done.report()
			continue
		}
		b := factory()
		if nilInstance(b) {
			slog.Error("factory returned no board", "plugin", plugin.GetName(), "board", boardConfig.BoardId)
			report.notify()
			done.report()
			continue
		}
		if !hasBoardRenderer(b) {
			slog.Error("board does not implement a rendering interface", "plugin", plugin.GetName(), "board", boardConfig.BoardId)
			report.notify()
			done.report()
			continue
		}
		boards = append(boards, BoardEntry{Instance: &BoardInstance{datasourceType: b.GetDatasourceType()}, Board: b, Config: boardConfig})
	}
	return boards
}

// WireDatasources assigns sources when every entry is initialized and started.
func WireDatasources(boards []BoardEntry, datasourceMap map[string]types.Datasource, report StartupErrorReporter) {
	WireDatasourcesWithCatalog(boards, nil, datasourceMap, datasourceMap, report)
}

// WireDatasourcesWithCatalog resolves automatic bindings against all configured
// instances, then checks whether the selected instance is usable. A source whose
// type is unknown makes automatic resolution unsafe.
func WireDatasourcesWithCatalog(boards []BoardEntry, configured config.DatasourcesConfig, initialized, usable map[string]types.Datasource, report StartupErrorReporter) {
	catalog := make(map[string]DatasourceDescriptor, len(initialized))
	for id, source := range initialized {
		catalog[id] = DescribeDatasource(source)
	}
	WireDatasourcesWithDescriptors(boards, configured, catalog, usable, report)
}

func WireDatasourcesWithDescriptors(boards []BoardEntry, configured config.DatasourcesConfig, catalog map[string]DatasourceDescriptor, usable map[string]types.Datasource, report StartupErrorReporter) {
	unknown := false
	for _, row := range configured {
		if _, exists := catalog[row.Id]; !exists {
			unknown = true
		}
	}
	for i, entry := range boards {
		boards[i].Datasource = nil
		boards[i].Unavailable = false
		required := entry.DatasourceType()
		fail := func(message string) {
			slog.Error(message, "board", entry.Config.BoardId, "datasource", entry.Config.Datasource)
			boards[i].Unavailable = true
			report.notify()
		}
		if required == "" {
			if entry.Config.Datasource != "" {
				fail("board does not accept a datasource")
			}
			continue
		}
		id := entry.Config.Datasource
		if id != "" {
			descriptor, exists := catalog[id]
			if !exists {
				fail("datasource is missing or failed initialization")
				continue
			}
			if descriptor.Type != required {
				fail("datasource type does not match board")
				continue
			}
		} else {
			if unknown {
				fail("automatic datasource binding is unsafe because a configured source has an unknown type")
				continue
			}
			matches := 0
			for candidateID, descriptor := range catalog {
				if descriptor.Type == required {
					id = candidateID
					matches++
				}
			}
			if matches != 1 {
				fail("automatic datasource binding requires exactly one compatible instance")
				continue
			}
		}
		source := usable[id]
		if source == nil {
			fail("selected datasource is unavailable")
			continue
		}
		boards[i].Datasource = source
	}
}

// InitBoards initializes each board with the given display dimensions and returns only those that succeeded.
func InitBoards(boards []BoardEntry, dims types.BoardDimensions, report StartupErrorReporter, done StartupItemDone) []BoardEntry {
	return InitBoardsWithScaling(boards, dims, "", report, done)
}

// BoardSizing returns the board's shared sizing contract.
func BoardSizing(board types.Board) types.BoardSizing { return board.Sizing() }

func InitBoardsWithScaling(boards []BoardEntry, dims types.BoardDimensions, scaling types.ScalingPolicy, report StartupErrorReporter, done StartupItemDone) []BoardEntry {
	return InitBoardsWithContext(udbctx.Background(), &BoardInitializations{}, boards, dims, scaling, report, done)
}

func InitBoardsWithContext(ctx udbctx.Context, initializations *BoardInitializations, boards []BoardEntry, dims types.BoardDimensions, scaling types.ScalingPolicy, report StartupErrorReporter, done StartupItemDone) []BoardEntry {
	type result struct {
		index       int
		entry       BoardEntry
		err         error
		unavailable bool
	}
	results := make(chan result, len(boards))
	for i, entry := range boards {
		go func(i int, entry BoardEntry) {
			if entry.Unavailable {
				results <- result{index: i, unavailable: true}
				return
			}
			var plan frames.Plan
			var name string
			var dependencyUnavailable bool
			err := initializations.Run(ctx, entry.Board, func() error {
				required := entry.DatasourceType()
				if required != "" && entry.Datasource == nil {
					dependencyUnavailable = true
					return fmt.Errorf("datasource unavailable")
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				var err error
				plan, err = frames.Choose(BoardSizing(entry.Board), dims, scaling)
				if err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err = entry.Board.Init(ctx, entry.Config.Config, entry.Datasource, plan.Native); err != nil {
					return err
				}
				name = entry.Board.GetName()
				return nil
			})
			if err == nil {
				entry.Transform = plan
				entry.Name = name
			}
			unavailable := false
			if err != nil && ctx.Err() == nil {
				unavailable = dependencyUnavailable
			}
			results <- result{index: i, entry: entry, err: err, unavailable: unavailable}
		}(i, entry)
	}
	ordered := make([]result, len(boards))
	for range boards {
		item := <-results
		ordered[item.index] = item
		if item.unavailable {
			slog.Error("board datasource is unavailable", "board", boards[item.index].Config.BoardId)
		} else if item.err != nil {
			slog.Error("board preparation failed", "board", boards[item.index].Config.BoardId, "err", item.err)
			report.notify()
		}
		done.report()
	}
	initialized := make([]BoardEntry, 0, len(boards))
	for _, item := range ordered {
		if item.err == nil && !item.unavailable {
			initialized = append(initialized, item.entry)
		}
	}
	slog.Info("boards initialized", "count", len(initialized))
	return initialized
}
