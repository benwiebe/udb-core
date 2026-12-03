package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

// ── fake board ────────────────────────────────────────────────────────────────

type fakeBoard struct {
	id         string
	dsType     string
	initErr    error
	initCalled bool
	initDims   types.BoardDimensions
}

func (b *fakeBoard) GetId() string                                   { return b.id }
func (b *fakeBoard) GetName() string                                 { return b.id }
func (b *fakeBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (b *fakeBoard) GetType() types.BoardType                        { return types.BoardTypeStatic }
func (b *fakeBoard) GetDatasourceType() string                       { return b.dsType }
func (b *fakeBoard) Init(_ json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
	b.initCalled = true
	b.initDims = dims
	return b.initErr
}

// ── fake datasource ───────────────────────────────────────────────────────────

type fakeDatasource struct {
	id         string
	dsType     string
	initErr    error
	initCalled bool
	initConfig json.RawMessage
	startErr   error
	started    bool
}

func (d *fakeDatasource) GetId() string   { return d.id }
func (d *fakeDatasource) GetName() string { return d.id }
func (d *fakeDatasource) GetType() string { return d.dsType }
func (d *fakeDatasource) Init(cfg json.RawMessage) error {
	d.initCalled = true
	d.initConfig = cfg
	return d.initErr
}
func (d *fakeDatasource) GetData() any                  { return nil }
func (d *fakeDatasource) Start(_ context.Context) error { d.started = true; return d.startErr }
func (d *fakeDatasource) DataChanged() <-chan struct{}  { return nil }

type fakeDatasourcePlugin struct {
	id   string
	name string
	ds   map[string]types.DatasourceFactory
}

func (p *fakeDatasourcePlugin) GetId() string                                        { return p.id }
func (p *fakeDatasourcePlugin) GetName() string                                      { return p.name }
func (p *fakeDatasourcePlugin) Configure(_ json.RawMessage) error                    { return nil }
func (p *fakeDatasourcePlugin) GetDatasourceMap() map[string]types.DatasourceFactory { return p.ds }

// ── WireDatasources ───────────────────────────────────────────────────────────

func TestLoadDatasources_InitCalledWithConfig(t *testing.T) {
	var created *fakeDatasource
	pluginData := PluginData{
		ById: PluginMap{
			"test-plugin": &fakeDatasourcePlugin{
				id:   "test-plugin",
				name: "Test Plugin",
				ds: map[string]types.DatasourceFactory{
					"calendar": func() types.Datasource {
						created = &fakeDatasource{id: "calendar", dsType: "type-a"}
						return created
					},
				},
			},
		},
	}
	cfg := json.RawMessage(`{"url":"https://example.com/calendar.ics"}`)

	result := LoadDatasources(pluginData, config.DatasourcesConfig{
		{Id: "cal", Plugin: "test-plugin", DatasourceId: "calendar", Config: cfg},
	}, nil, nil)

	if len(result) != 1 {
		t.Fatalf("expected 1 datasource, got %d", len(result))
	}
	if created == nil || !created.initCalled {
		t.Fatal("expected datasource Init to be called")
	}
	if string(created.initConfig) != string(cfg) {
		t.Fatalf("expected datasource config %s, got %s", string(cfg), string(created.initConfig))
	}
}

func TestLoadDatasources_FailedInitDropped(t *testing.T) {
	pluginData := PluginData{
		ById: PluginMap{
			"test-plugin": &fakeDatasourcePlugin{
				id:   "test-plugin",
				name: "Test Plugin",
				ds: map[string]types.DatasourceFactory{
					"calendar": func() types.Datasource {
						return &fakeDatasource{id: "calendar", dsType: "type-a", initErr: errors.New("bad config")}
					},
				},
			},
		},
	}

	reports := 0
	result := LoadDatasources(pluginData, config.DatasourcesConfig{
		{Id: "cal", Plugin: "test-plugin", DatasourceId: "calendar"},
	}, func() { reports++ }, nil)
	if reports != 1 {
		t.Fatalf("expected one startup warning, got %d", reports)
	}

	if len(result) != 0 {
		t.Fatalf("expected failed-init datasource to be dropped, got %d entries", len(result))
	}
}

func TestWireDatasources_Explicit(t *testing.T) {
	ds := &fakeDatasource{id: "ds1", dsType: "type-a"}
	board := &fakeBoard{id: "b1"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{Datasource: "ds1"}}}

	WireDatasources(boards, map[string]types.Datasource{"ds1": ds}, nil)

	if boards[0].Datasource != ds {
		t.Fatal("expected explicit datasource to be wired")
	}
}

func TestWireDatasources_ExplicitNotFound(t *testing.T) {
	board := &fakeBoard{id: "b1"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{Datasource: "missing"}}}

	WireDatasources(boards, map[string]types.Datasource{}, nil)

	if boards[0].Datasource != nil {
		t.Fatal("expected nil datasource when explicit ref is missing")
	}
}

func TestWireDatasources_AutoMatch_OneMatch(t *testing.T) {
	ds := &fakeDatasource{id: "ds1", dsType: "type-a"}
	board := &fakeBoard{id: "b1", dsType: "type-a"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{}}}

	WireDatasources(boards, map[string]types.Datasource{"ds1": ds}, nil)

	if boards[0].Datasource != ds {
		t.Fatal("expected auto-matched datasource to be wired")
	}
}

func TestWireDatasources_AutoMatch_NoMatch(t *testing.T) {
	board := &fakeBoard{id: "b1", dsType: "type-a"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{}}}

	WireDatasources(boards, map[string]types.Datasource{}, nil)

	if boards[0].Datasource != nil {
		t.Fatal("expected nil datasource when no auto-match found")
	}
}

func TestWireDatasources_AutoMatch_MultipleMatches(t *testing.T) {
	ds1 := &fakeDatasource{id: "ds1", dsType: "type-a"}
	ds2 := &fakeDatasource{id: "ds2", dsType: "type-a"}
	board := &fakeBoard{id: "b1", dsType: "type-a"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{}}}

	WireDatasources(boards, map[string]types.Datasource{"ds1": ds1, "ds2": ds2}, nil)

	if boards[0].Datasource != nil {
		t.Fatal("expected nil datasource when multiple auto-matches are ambiguous")
	}
}

func TestWireDatasources_NoDatasourceNeeded(t *testing.T) {
	board := &fakeBoard{id: "b1", dsType: ""}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{}}}

	WireDatasources(boards, map[string]types.Datasource{}, nil)

	if boards[0].Datasource != nil {
		t.Fatal("expected nil datasource for board that declares no datasource type")
	}
}

// ── InitBoards ────────────────────────────────────────────────────────────────

func TestInitBoards_AllSucceed(t *testing.T) {
	b1 := &fakeBoard{id: "b1"}
	b2 := &fakeBoard{id: "b2"}
	boards := []BoardEntry{{Board: b1}, {Board: b2}}
	dims := types.BoardDimensions{Width: 64, Height: 32}

	result := InitBoards(boards, dims, nil, nil)

	if len(result) != 2 {
		t.Fatalf("expected 2 boards, got %d", len(result))
	}
	if !b1.initCalled || !b2.initCalled {
		t.Fatal("expected Init to be called on all boards")
	}
	if b1.initDims != dims || b2.initDims != dims {
		t.Fatal("expected display dimensions passed to Init")
	}
}

func TestInitBoards_FailedInitDropped(t *testing.T) {
	good := &fakeBoard{id: "good"}
	bad := &fakeBoard{id: "bad", initErr: errors.New("init failed")}
	boards := []BoardEntry{{Board: good}, {Board: bad}}

	result := InitBoards(boards, types.BoardDimensions{Width: 64, Height: 32}, nil, nil)

	if len(result) != 1 {
		t.Fatalf("expected 1 board after bad init dropped, got %d", len(result))
	}
	if result[0].Board != good {
		t.Fatal("expected the successfully-initialized board in result")
	}
}

// ── StartDatasources ──────────────────────────────────────────────────────────

func TestStartDatasources_AllStart(t *testing.T) {
	ds1 := &fakeDatasource{id: "ds1"}
	ds2 := &fakeDatasource{id: "ds2"}
	dsMap := map[string]types.Datasource{"ds1": ds1, "ds2": ds2}

	result := StartDatasources(context.Background(), dsMap, nil, nil)

	if len(result) != 2 {
		t.Fatalf("expected 2 started datasources, got %d", len(result))
	}
	if !ds1.started || !ds2.started {
		t.Fatal("expected Start to be called on all datasources")
	}
}

func TestStartDatasources_FailedStartDropped(t *testing.T) {
	good := &fakeDatasource{id: "good"}
	bad := &fakeDatasource{id: "bad", startErr: errors.New("start failed")}
	dsMap := map[string]types.Datasource{"good": good, "bad": bad}

	result := StartDatasources(context.Background(), dsMap, nil, nil)

	if len(result) != 1 {
		t.Fatalf("expected 1 datasource after failed start dropped, got %d", len(result))
	}
	if _, ok := result["good"]; !ok {
		t.Fatal("expected the successfully-started datasource in result")
	}
}

func TestStartupProgressCountsDatasourceOutcomesOnce(t *testing.T) {
	plugin := &fakeDatasourcePlugin{
		id: "source",
		ds: map[string]types.DatasourceFactory{
			"good":       func() types.Datasource { return &fakeDatasource{} },
			"init-fail":  func() types.Datasource { return &fakeDatasource{initErr: errors.New("init failed")} },
			"start-fail": func() types.Datasource { return &fakeDatasource{startErr: errors.New("start failed")} },
		},
	}
	items := config.DatasourcesConfig{
		{Id: "duplicate", Plugin: "source", DatasourceId: "good"},
		{Id: "duplicate", Plugin: "source", DatasourceId: "good"},
		{Id: "init-fail", Plugin: "source", DatasourceId: "init-fail"},
		{Id: "start-fail", Plugin: "source", DatasourceId: "start-fail"},
		{Id: "skip", Plugin: "missing", DatasourceId: "good"},
	}
	completed := 0
	done := func() { completed++ }

	loaded := LoadDatasources(PluginData{ById: PluginMap{"source": plugin}}, items, nil, done)
	if completed != 3 {
		t.Fatalf("after initialization, counted %d failed, skipped, or replaced entries, want 3", completed)
	}
	started := StartDatasources(context.Background(), loaded, nil, done)
	if completed != len(items) || len(started) != 1 {
		t.Fatalf("counted %d of %d configured datasources, with %d started (want 1)", completed, len(items), len(started))
	}
}
