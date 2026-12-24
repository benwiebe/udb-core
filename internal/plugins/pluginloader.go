package plugins

import (
	"log/slog"

	"github.com/benwiebe/udb-core/internal/config"
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

// StartupErrorReporter notifies the startup display about a recoverable error.
type StartupErrorReporter func()

func (report StartupErrorReporter) notify() {
	if report != nil {
		report()
	}
}

// StartupItemDone reports a component whose startup succeeded, failed, or was skipped.
type StartupItemDone func()

func (done StartupItemDone) report() {
	if done != nil {
		done()
	}
}

type PluginList = []udb_plugin_library.UdbPlugin
type PluginMap = map[string]udb_plugin_library.UdbPlugin
type PluginData struct {
	List PluginList
	ById PluginMap
}

// StartupItems returns the registered plugins referenced by configured components
// and the total number of plugin and component entries to process at startup.
func StartupItems(registered PluginList, cfg *config.RootConfig) (PluginList, int) {
	ids := make(map[string]struct{})
	for _, ds := range cfg.Datasources {
		ids[ds.Plugin] = struct{}{}
	}
	for _, board := range cfg.Boards {
		ids[board.Plugin] = struct{}{}
	}
	for _, board := range cfg.AlertBoards {
		ids[board.Plugin] = struct{}{}
	}

	var selected PluginList
	for _, plugin := range registered {
		if _, referenced := ids[plugin.GetId()]; referenced {
			selected = append(selected, plugin)
		}
	}
	total := len(selected) + len(cfg.Datasources) + len(cfg.Boards) + len(cfg.AlertBoards)
	return selected, total
}

// LoadPlugins configures selected plugins. Plugins without a matching settings
// entry receive a nil PluginConfig.
func LoadPlugins(selected PluginList, pluginsConfig config.PluginsConfig, report StartupErrorReporter, done StartupItemDone) PluginData {
	configByID := make(map[string]config.PluginConfig, len(pluginsConfig))
	for _, pc := range pluginsConfig {
		configByID[pc.ID] = pc
	}

	pluginList := make(PluginList, 0, len(selected))
	pluginMap := make(PluginMap, len(selected))
	idCounts := make(map[string]int, len(selected))
	for _, plg := range selected {
		idCounts[plg.GetId()]++
	}

	for _, plg := range selected {
		id := plg.GetId()
		if id == "" || idCounts[id] != 1 {
			slog.Error("plugin ID is empty or conflicts with another selected plugin", "plugin", id)
			report.notify()
			done.report()
			continue
		}

		var cfg types.PluginConfig // nil RawMessage — safe for plugins needing no config
		if pc, ok := configByID[id]; ok {
			cfg = pc.Config
		}

		if err := plg.Configure(cfg); err != nil {
			slog.Error("failed to configure plugin", "plugin", id, "err", err)
			report.notify()
			done.report()
			continue
		}

		pluginList = append(pluginList, plg)
		pluginMap[id] = plg
		slog.Info("plugin registered", "plugin", id)
		done.report()
	}

	return PluginData{List: pluginList, ById: pluginMap}
}
