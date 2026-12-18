package plugins

import (
	"log/slog"

	"github.com/benwiebe/udb-core/internal/config"
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// BoardInstance identifies an initialized regular board across configuration snapshots.
type BoardInstance struct{ datasourceType string }

// BoardEntry holds a resolved board with its config and wired datasource.
type BoardEntry struct {
	Instance   *BoardInstance
	Board      types.Board
	Name       string
	Config     config.BoardConfig
	Datasource types.Datasource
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
		if b == nil {
			slog.Error("factory returned no board", "plugin", plugin.GetName(), "board", boardConfig.BoardId)
			report.notify()
			done.report()
			continue
		}
		boards = append(boards, BoardEntry{Instance: &BoardInstance{datasourceType: b.GetDatasourceType()}, Board: b, Config: boardConfig})
	}
	return boards
}

// WireDatasources assigns datasources to boards, either by explicit reference or by type matching.
func WireDatasources(boards []BoardEntry, datasourceMap map[string]types.Datasource, report StartupErrorReporter) {
	for i, entry := range boards {
		if entry.Config.Datasource != "" {
			ds, found := datasourceMap[entry.Config.Datasource]
			if !found {
				slog.Error("datasource not found for board", "datasource", entry.Config.Datasource, "board", entry.Config.BoardId)
				report.notify()
				continue
			}
			boards[i].Datasource = ds
			continue
		}

		// No explicit datasource — auto-determine by matching GetDatasourceType() to GetType().
		requiredType := entry.Board.GetDatasourceType()
		if requiredType == "" {
			continue // board needs no datasource
		}

		var matches []types.Datasource
		for _, ds := range datasourceMap {
			if ds.GetType() == requiredType {
				matches = append(matches, ds)
			}
		}
		switch len(matches) {
		case 1:
			boards[i].Datasource = matches[0]
			slog.Info("auto-wired datasource", "type", requiredType, "board", entry.Config.BoardId)
		case 0:
			slog.Warn("no datasource found for board; board will have no data", "type", requiredType, "board", entry.Config.BoardId)
			report.notify()
		default:
			slog.Warn("multiple datasources match board type; specify datasource explicitly", "type", requiredType, "board", entry.Config.BoardId)
			report.notify()
		}
	}
}

// InitBoards initializes each board with the given display dimensions and returns only those that succeeded.
func InitBoards(boards []BoardEntry, dims types.BoardDimensions, report StartupErrorReporter, done StartupItemDone) []BoardEntry {
	initialized := make([]BoardEntry, 0, len(boards))
	for _, entry := range boards {
		if err := entry.Board.Init(entry.Config.Config, entry.Datasource, dims); err != nil {
			slog.Error("failed to initialize board", "board", entry.Config.BoardId, "err", err)
			report.notify()
			done.report()
			continue
		}
		entry.Name = entry.Board.GetName()
		initialized = append(initialized, entry)
		done.report()
	}
	slog.Info("boards initialized", "count", len(initialized))
	return initialized
}
