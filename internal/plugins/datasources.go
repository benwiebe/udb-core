package plugins

import (
	"context"
	"log/slog"

	"github.com/benwiebe/udb-core/internal/config"
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// LoadDatasources resolves datasource instances from plugin data and config.
func LoadDatasources(pluginData PluginData, dsConfigs config.DatasourcesConfig, report StartupErrorReporter, done StartupItemDone) map[string]types.Datasource {
	datasourceMap := make(map[string]types.Datasource, len(dsConfigs))
	for _, dsConfig := range dsConfigs {
		plugin := pluginData.ById[dsConfig.Plugin]
		if plugin == nil {
			slog.Error("plugin not found or failed to load", "plugin", dsConfig.Plugin)
			report.notify()
			done.report()
			continue
		}

		typedPlugin, ok := plugin.(udb_plugin_library.UdbDatasourcePlugin)
		if !ok {
			slog.Error("plugin cannot provide datasources", "plugin", plugin.GetName())
			report.notify()
			done.report()
			continue
		}

		factory := typedPlugin.GetDatasourceMap()[dsConfig.DatasourceId]
		if factory == nil {
			slog.Error("plugin does not contain datasource", "plugin", plugin.GetName(), "datasource", dsConfig.DatasourceId)
			report.notify()
			done.report()
			continue
		}
		ds := factory()
		if err := ds.Init(dsConfig.Config); err != nil {
			slog.Error("failed to initialize datasource; it will not be available", "datasource", dsConfig.Id, "err", err)
			report.notify()
			done.report()
			continue
		}

		if _, replaced := datasourceMap[dsConfig.Id]; replaced {
			// Only the last successfully initialized instance for an ID is started.
			done.report()
		}
		datasourceMap[dsConfig.Id] = ds
	}
	return datasourceMap
}

// StartDatasources calls Start on each datasource. Datasources that fail to start are removed
// from the returned map so they are not wired to boards.
func StartDatasources(ctx context.Context, datasourceMap map[string]types.Datasource, report StartupErrorReporter, done StartupItemDone) map[string]types.Datasource {
	started := make(map[string]types.Datasource, len(datasourceMap))
	for id, ds := range datasourceMap {
		if err := ds.Start(ctx); err != nil {
			slog.Error("failed to start datasource; it will not be wired to any boards", "datasource", id, "err", err)
			report.notify()
			done.report()
			continue
		}
		started[id] = ds
		done.report()
	}
	return started
}
