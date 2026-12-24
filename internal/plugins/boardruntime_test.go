package plugins

import udbctx "context"

import (
	"encoding/json"
	"errors"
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

func (*runtimeTestAlert) AlertType() string { return "test/tick" }
func (*runtimeTestAlert) Init(udbctx.Context, json.RawMessage, types.BoardDimensions) error {
	return nil
}
func (*runtimeTestAlert) PrepareAlert(udbctx.Context, types.AlertEvent) (types.AlertRenderer, error) {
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
	runtime := NewBoardRuntime(data, nil, types.BoardDimensions{Width: 64, Height: 32})
	legacy := config.BoardConfig{Plugin: "missing", BoardId: "unavailable"}
	old := &config.RootConfig{Boards: []config.BoardConfig{
		legacy, {Plugin: "plugin", BoardId: "clock", Config: json.RawMessage(`{"a":1,"b":2}`)},
	}}
	entries := InitBoards(LoadBoards(data, old.Boards, nil, nil), types.BoardDimensions{Width: 64, Height: 32}, nil, nil)
	previous := NewBoardSnapshot(old, entries, nil)

	next := &config.RootConfig{Boards: []config.BoardConfig{
		{ID: "clock", Plugin: "plugin", BoardId: "clock", DurationSeconds: intPtr(12), Config: json.RawMessage(`{"b":2,"a":1}`)},
		legacy,
	}}
	candidate, err := runtime.Prepare(previous, next)
	if err != nil {
		t.Fatal(err)
	}
	boards := candidate.Boards()
	if len(boards) != 1 || builds != 1 || boards[0].Instance != entries[0].Instance || boards[0].Config.ID != "clock" || boards[0].Config.EffectiveDurationSeconds() != 12 {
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
	dims := types.BoardDimensions{Width: 64, Height: 32}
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

func TestBoardRuntimeDoesNotRebindToOnlyRunningMatch(t *testing.T) {
	first, second := &fakeDatasource{dsType: "type-a"}, &fakeDatasource{dsType: "type-a"}
	runtime := NewBoardRuntime(PluginData{}, map[string]types.Datasource{"one": first, "two": second}, types.BoardDimensions{Width: 64, Height: 32})
	runtime.SetConfiguredSources(config.DatasourcesConfig{{Id: "one"}, {Id: "two"}})
	runtime.KeepStarted(map[string]types.Datasource{"one": first})
	if _, err := runtime.resolveBoardDatasource("", "type-a"); err == nil {
		t.Fatal("automatically rebound to the only running source")
	}
	if source, err := runtime.resolveBoardDatasource("one", "type-a"); err != nil || source != first {
		t.Fatalf("explicit binding: %v, %v", source, err)
	}
	if _, err := runtime.resolveBoardDatasource("two", "type-a"); err == nil {
		t.Fatal("unavailable explicit source was accepted")
	}
}

func TestBoardRuntimeRequiresExplicitBindingWhenSourceTypeUnknown(t *testing.T) {
	source := &fakeDatasource{dsType: "type-a"}
	runtime := NewBoardRuntime(PluginData{}, map[string]types.Datasource{"one": source}, types.BoardDimensions{Width: 64, Height: 32})
	runtime.SetConfiguredSources(config.DatasourcesConfig{{Id: "one"}, {Id: "failed"}})
	if _, err := runtime.resolveBoardDatasource("", "type-a"); err == nil {
		t.Fatal("automatic binding accepted unknown source type")
	}
	if got, err := runtime.resolveBoardDatasource("one", "type-a"); err != nil || got != source {
		t.Fatalf("explicit binding: %v, %v", got, err)
	}
}

func TestBoardRuntimeRecoveryKeepsOtherBoardsWhenOneInitFails(t *testing.T) {
	source := &runtimeTestSource{fakeDatasource: fakeDatasource{dsType: "test/type"}}
	good := &fakeBoard{dsType: "test/type"}
	plugin := &runtimeTestPlugin{
		boards: map[string]types.BoardFactory{
			"bad":  func() types.Board { return &fakeBoard{dsType: "test/type", initErr: errors.New("bad board")} },
			"good": func() types.Board { return good },
		},
		alerts: map[string]types.AlertBoardFactory{"tick": func() types.AlertBoard { return &runtimeTestAlert{} }},
	}
	cfg := &config.RootConfig{
		Datasources: config.DatasourcesConfig{{Id: "feed"}},
		Boards:      config.BoardsConfig{{Plugin: "plugin", BoardId: "bad", Datasource: "feed"}, {Plugin: "plugin", BoardId: "good", Datasource: "feed"}},
		AlertBoards: []config.AlertBoardConfig{{Plugin: "plugin", BoardID: "tick", Datasource: "feed"}},
	}
	catalog := map[string]DatasourceDescriptor{"feed": DescribeDatasource(source)}
	runtime := NewBoardRuntimeWithCatalog(PluginData{ById: PluginMap{"plugin": plugin}}, catalog, nil, types.BoardDimensions{Width: 64, Height: 32})
	runtime.SetConfiguredSources(cfg.Datasources)
	snapshot := NewBoardSnapshot(cfg, nil, nil)
	runtime.AddReadySource("feed", source)
	recovered := runtime.Recover(snapshot, "feed")
	if len(recovered.Boards()) != 1 || recovered.Boards()[0].Board != good || len(recovered.AlertBoards()) != 1 || !good.initCalled {
		t.Fatal("one failed board blocked another recovered board or alert")
	}
	if len(snapshot.Boards()) != 0 || len(snapshot.AlertBoards()) != 0 {
		t.Fatal("recovery mutated the prior snapshot")
	}
}

type sizingTestBoard struct {
	fakeBoard
	sizing types.BoardSizing
}

func (b *sizingTestBoard) Sizing() types.BoardSizing { return b.sizing }

type sizingTestAlert struct {
	runtimeTestAlert
	sizing types.BoardSizing
	dims   types.BoardDimensions
}

func (b *sizingTestAlert) Sizing() types.BoardSizing { return b.sizing }
func (b *sizingTestAlert) Init(_ udbctx.Context, _ json.RawMessage, dims types.BoardDimensions) error {
	b.dims = dims
	return nil
}

func TestBoardAndAlertSizingUsesNativeDimensions(t *testing.T) {
	native := types.BoardDimensions{Width: 32, Height: 16}
	display := types.BoardDimensions{Width: 64, Height: 32}
	sizing := types.BoardSizing{NativeSizes: []types.BoardDimensions{native}, Scaling: types.ScalingUp}
	board := &sizingTestBoard{sizing: sizing}
	entries := InitBoardsWithScaling([]BoardEntry{{Board: board}}, display, types.ScalingBoth, nil, nil)
	if len(entries) != 1 || board.initDims != native || entries[0].Transform.Output != display {
		t.Fatalf("board dimensions or plan: %+v", entries)
	}
	alert := &sizingTestAlert{sizing: sizing}
	plugin := &runtimeTestPlugin{alerts: map[string]types.AlertBoardFactory{"tick": func() types.AlertBoard { return alert }}}
	source := &runtimeTestSource{}
	alerts, err := LoadAlertBoardsWithScaling(PluginData{ById: PluginMap{"plugin": plugin}}, []config.AlertBoardConfig{{Plugin: "plugin", BoardID: "tick", Datasource: "feed"}}, map[string]types.Datasource{"feed": source}, display, types.ScalingBoth, nil)
	if err != nil || len(alerts) != 1 || alert.dims != native || alerts[0].Transform.Output != display {
		t.Fatalf("alert dimensions or plan: %+v, %v", alerts, err)
	}
}

func TestBoardSizingRejectsIncompatibleNativeSize(t *testing.T) {
	board := &sizingTestBoard{sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{{Width: 128, Height: 64}}, Scaling: types.ScalingUp}}
	warnings, completed := 0, 0
	entries := InitBoardsWithScaling([]BoardEntry{{Board: board}}, types.BoardDimensions{Width: 64, Height: 32}, types.ScalingBoth, func() { warnings++ }, func() { completed++ })
	if len(entries) != 0 || board.initCalled || warnings != 1 || completed != 1 {
		t.Fatal("incompatible board was initialized or not reported")
	}
}

type nonRenderingBoard struct{ types.Board }

func TestLoadBoardsRejectsMissingRendererAndTypedNil(t *testing.T) {
	var missing *fakeBoard
	plugin := &runtimeTestPlugin{boards: map[string]types.BoardFactory{
		"no-renderer": func() types.Board { return &nonRenderingBoard{} },
		"typed-nil":   func() types.Board { return missing },
		"valid":       func() types.Board { return &fakeBoard{} },
	}}
	warnings, completed := 0, 0
	entries := LoadBoards(PluginData{ById: PluginMap{"plugin": plugin}}, config.BoardsConfig{
		{Plugin: "plugin", BoardId: "no-renderer"}, {Plugin: "plugin", BoardId: "typed-nil"}, {Plugin: "plugin", BoardId: "valid"},
	}, func() { warnings++ }, func() { completed++ })
	if len(entries) != 1 || warnings != 2 || completed != 2 {
		t.Fatalf("entries %d, warnings %d, completed %d", len(entries), warnings, completed)
	}
}

func intPtr(n int) *int { return &n }

type closingRuntimeBoard struct {
	fakeBoard
	closed chan struct{}
}

func (b *closingRuntimeBoard) Close() error { close(b.closed); return nil }

func TestRejectedCandidateClosesOnlyNewBoards(t *testing.T) {
	old := &closingRuntimeBoard{closed: make(chan struct{})}
	created := &closingRuntimeBoard{closed: make(chan struct{})}
	plugin := &runtimeTestPlugin{boards: map[string]types.BoardFactory{"old": func() types.Board { return old }, "new": func() types.Board { return created }}}
	data := PluginData{ById: map[string]library.UdbPlugin{"plugin": plugin}}
	dims := types.BoardDimensions{Width: 64, Height: 32}
	original := &config.RootConfig{Boards: []config.BoardConfig{{ID: "old", Plugin: "plugin", BoardId: "old"}}}
	entries := InitBoards(LoadBoards(data, original.Boards, nil, nil), dims, nil, nil)
	runtime := NewBoardRuntime(data, nil, dims)
	previous := NewBoardSnapshot(original, entries, nil)
	candidate := &config.RootConfig{Boards: []config.BoardConfig{original.Boards[0], {ID: "new", Plugin: "plugin", BoardId: "new"}, {ID: "bad", Plugin: "plugin", BoardId: "missing"}}}
	if _, err := runtime.Prepare(previous, candidate); err == nil {
		t.Fatal("accepted invalid candidate")
	}
	runtime.initializations.Wait(udbctx.Background())
	select {
	case <-created.closed:
	default:
		t.Fatal("new board was not closed")
	}
	select {
	case <-old.closed:
		t.Fatal("reused board was closed")
	default:
	}
}

type cancellableRuntimeBoard struct {
	fakeBoard
	entered   chan struct{}
	cancelled chan struct{}
}

func (b *cancellableRuntimeBoard) Init(ctx udbctx.Context, _ json.RawMessage, _ types.Datasource, _ types.BoardDimensions) error {
	close(b.entered)
	<-ctx.Done()
	close(b.cancelled)
	return ctx.Err()
}
func TestCandidatePreparationReceivesCancellation(t *testing.T) {
	b := &cancellableRuntimeBoard{entered: make(chan struct{}), cancelled: make(chan struct{})}
	plugin := &runtimeTestPlugin{boards: map[string]types.BoardFactory{"board": func() types.Board { return b }}}
	runtime := NewBoardRuntime(PluginData{ById: map[string]library.UdbPlugin{"plugin": plugin}}, nil, types.BoardDimensions{Width: 64, Height: 32})
	ctx, cancel := udbctx.WithCancel(udbctx.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runtime.PrepareContext(ctx, BoardSnapshot{}, &config.RootConfig{Boards: []config.BoardConfig{{ID: "board", Plugin: "plugin", BoardId: "board"}}})
		done <- err
	}()
	<-b.entered
	cancel()
	if err := <-done; err == nil {
		t.Fatal("accepted canceled preparation")
	}
	runtime.initializations.Wait(udbctx.Background())
	select {
	case <-b.cancelled:
	default:
		t.Fatal("board did not receive cancellation")
	}
}

type closingBadAlert struct {
	runtimeTestAlert
	closed chan struct{}
}

func (b *closingBadAlert) AlertType() string { return "test/not-published" }
func (b *closingBadAlert) Close() error      { close(b.closed); return nil }
func TestRejectedAlertContractClosesInitializedInstance(t *testing.T) {
	board := &closingBadAlert{closed: make(chan struct{})}
	plugin := &runtimeTestPlugin{alerts: map[string]types.AlertBoardFactory{"alert": func() types.AlertBoard { return board }}}
	group := &BoardInitializations{}
	_, err := LoadAlertBoardsWithContext(udbctx.Background(), group, PluginData{ById: map[string]library.UdbPlugin{"plugin": plugin}}, []config.AlertBoardConfig{{Plugin: "plugin", BoardID: "alert", Datasource: "source"}}, map[string]types.Datasource{"source": &runtimeTestSource{}}, types.BoardDimensions{Width: 64, Height: 32}, "", nil)
	if err == nil {
		t.Fatal("accepted unsupported event type")
	}
	group.Wait(udbctx.Background())
	select {
	case <-board.closed:
	default:
		t.Fatal("initialized but rejected alert board was not closed")
	}
}
