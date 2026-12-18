package plugins

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"
)

type runtimeTestPlugin struct {
	recordingPlugin
	boards map[string]types.BoardFactory
	alerts map[string]types.AlertBoardFactory
}

func (p *runtimeTestPlugin) GetBoardMap() map[string]types.BoardFactory { return p.boards }
func (p *runtimeTestPlugin) GetAlertBoardMap() map[string]types.AlertBoardFactory {
	return p.alerts
}

type runtimeTestAlert struct{}

func (*runtimeTestAlert) AlertType() string                                 { return "test/tick" }
func (*runtimeTestAlert) Init(json.RawMessage, types.BoardDimensions) error { return nil }
func (*runtimeTestAlert) PrepareAlert(types.AlertEvent) (types.AlertRenderer, error) {
	return nil, nil
}

type runtimeTestSource struct{ fakeDatasource }

func (*runtimeTestSource) AlertTypes() []string                   { return []string{"test/tick"} }
func (*runtimeTestSource) SetAlertPublisher(types.AlertPublisher) {}

func TestBoardRuntimeRetainsLegacyRowsAndReusesInstances(t *testing.T) {
	builds := 0
	plugin := &runtimeTestPlugin{boards: map[string]types.BoardFactory{"clock": func() types.Board {
		builds++
		return &fakeBoard{id: "clock"}
	}}}
	data := PluginData{ById: map[string]library.UdbPlugin{"plugin": plugin}}
	runtime := NewBoardRuntime(data, nil, types.BoardDimensions{})
	legacy := config.BoardConfig{Plugin: "missing", BoardId: "unavailable"}
	old := &config.RootConfig{Boards: []config.BoardConfig{
		legacy, {Plugin: "plugin", BoardId: "clock", Config: json.RawMessage(`{"a":1,"b":2}`)},
	}}
	entries := InitBoards(LoadBoards(data, old.Boards, nil, nil), types.BoardDimensions{}, nil, nil)
	previous := NewBoardSnapshot(old, entries, nil)

	next := &config.RootConfig{Boards: []config.BoardConfig{
		{ID: "clock", Plugin: "plugin", BoardId: "clock", DurationSeconds: 12, Config: json.RawMessage(`{"b":2,"a":1}`)},
		legacy,
	}}
	candidate, err := runtime.Prepare(previous, next)
	if err != nil {
		t.Fatal(err)
	}
	boards := candidate.Boards()
	if len(boards) != 1 || builds != 1 || boards[0].Instance != entries[0].Instance || boards[0].Config.ID != "clock" || boards[0].Config.DurationSeconds != 12 {
		t.Fatalf("expected reused board with updated config (builds = %d), got %+v", builds, boards)
	}
	if len(candidate.regular) != 2 || candidate.regular[1].Board != nil {
		t.Fatalf("expected failed startup row to remain in snapshot: %+v", candidate.regular)
	}
	next.Boards[0].Datasource = "missing"
	if _, err := runtime.Prepare(candidate, next); err == nil {
		t.Fatal("accepted unavailable datasource")
	}
}

func TestBoardRuntimeMatchesDuplicateAlertsBeforeTimingEdits(t *testing.T) {
	builds := 0
	plugin := &runtimeTestPlugin{alerts: map[string]types.AlertBoardFactory{"tick": func() types.AlertBoard {
		builds++
		return &runtimeTestAlert{}
	}}}
	data := PluginData{ById: map[string]library.UdbPlugin{"plugin": plugin}}
	sources := map[string]types.Datasource{"live": &runtimeTestSource{}}
	dims := types.BoardDimensions{}
	row := config.AlertBoardConfig{Plugin: "plugin", BoardID: "tick", Datasource: "live"}
	old := &config.RootConfig{AlertBoards: []config.AlertBoardConfig{row, row}}
	entries, err := LoadAlertBoards(data, old.AlertBoards, sources, dims, nil)
	if err != nil {
		t.Fatal(err)
	}
	runtime := NewBoardRuntime(data, sources, dims)
	previous := NewBoardSnapshot(old, nil, entries)
	seconds := 12
	edited := row
	edited.MinDurationSeconds = &seconds
	candidate, err := runtime.Prepare(previous, &config.RootConfig{AlertBoards: []config.AlertBoardConfig{edited, row}})
	if err != nil {
		t.Fatal(err)
	}
	alerts := candidate.AlertBoards()
	if len(alerts) != 2 || builds != 2 || alerts[0].Binding != entries[1].Binding ||
		alerts[1].Binding != entries[0].Binding || alerts[0].MinDuration != 12*time.Second {
		t.Fatalf("expected both bindings reused with the changed duration (builds = %d), got %+v", builds, alerts)
	}
}
