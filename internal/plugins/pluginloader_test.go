package plugins

import (
	"errors"
	"slices"
	"testing"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

type recordingPlugin struct {
	id      string
	configs []types.PluginConfig
	err     error
}

func (p *recordingPlugin) GetId() string   { return p.id }
func (p *recordingPlugin) GetName() string { return p.id }

func (p *recordingPlugin) Configure(cfg types.PluginConfig) error {
	p.configs = append(p.configs, cfg)
	return p.err
}

func TestStartupConfiguresAndCountsOnlyReferencedPlugins(t *testing.T) {
	datasource := &recordingPlugin{id: "source"}
	board := &recordingPlugin{id: "board"}
	alert := &recordingPlugin{id: "alert"}
	shared := &recordingPlugin{id: "shared", err: errors.New("invalid settings")}
	settingsOnly := &recordingPlugin{id: "settings-only", err: errors.New("unused settings")}
	unused := &recordingPlugin{id: "unused", err: errors.New("unexpected configuration")}
	registered := PluginList{settingsOnly, alert, unused, board, datasource, shared}
	settings := types.PluginConfig(`{"key":"value"}`)
	cfg := &config.RootConfig{
		Plugins: config.PluginsConfig{
			{ID: datasource.id, Config: settings},
			{ID: settingsOnly.id, Config: settings},
		},
		Datasources: config.DatasourcesConfig{{Plugin: datasource.id}, {Plugin: shared.id}},
		Boards:      config.BoardsConfig{{Plugin: board.id}, {Plugin: shared.id}, {Plugin: "missing"}},
		AlertBoards: []config.AlertBoardConfig{{Plugin: alert.id}, {Plugin: shared.id}},
	}

	selected, total := StartupItems(registered, cfg)
	want := PluginList{alert, board, datasource, shared}
	if !slices.Equal(selected, want) {
		t.Fatalf("selected plugins = %v, want %v in registration order", selected, want)
	}
	if total != 11 {
		t.Fatalf("startup total = %d, want 4 plugins and 7 component entries", total)
	}

	completed, warnings := 0, 0
	loaded := LoadPlugins(selected, cfg.Plugins, func() { warnings++ }, func() { completed++ })
	if completed != 4 || warnings != 1 {
		t.Fatalf("completed %d plugins with %d warnings, want 4 with 1 warning", completed, warnings)
	}
	if len(unused.configs) != 0 || len(settingsOnly.configs) != 0 {
		t.Fatal("Configure called for an unreferenced plugin")
	}
	if len(datasource.configs) != 1 || string(datasource.configs[0]) != string(settings) {
		t.Fatalf("source Configure inputs = %q, want one call with %s", datasource.configs, settings)
	}
	for _, plugin := range []*recordingPlugin{alert, board, shared} {
		if len(plugin.configs) != 1 || plugin.configs[0] != nil {
			t.Errorf("%s Configure inputs = %q, want one call with nil", plugin.id, plugin.configs)
		}
	}
	if len(loaded.ById) != 3 || loaded.ById[alert.id] != alert || loaded.ById[board.id] != board || loaded.ById[datasource.id] != datasource {
		t.Fatalf("loaded plugins = %v, want the three successfully configured plugins", loaded.ById)
	}
}

func TestLoadPluginsRejectsConflictingAndEmptyIDs(t *testing.T) {
	first := &recordingPlugin{id: "shared"}
	second := &recordingPlugin{id: "shared"}
	empty := &recordingPlugin{}
	distinct := &recordingPlugin{id: "Shared"}
	var warnings, completed int
	loaded := LoadPlugins(PluginList{first, second, empty, distinct}, nil, func() { warnings++ }, func() { completed++ })
	if warnings != 3 || completed != 4 {
		t.Fatalf("got %d warnings and %d completed", warnings, completed)
	}
	if len(first.configs) != 0 || len(second.configs) != 0 || len(empty.configs) != 0 {
		t.Fatal("invalid plugin was configured")
	}
	if len(distinct.configs) != 1 || len(loaded.ById) != 1 || loaded.ById["Shared"] != distinct {
		t.Fatal("unaffected plugin was not configured")
	}
}
