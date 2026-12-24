package plugins

import udbctx "context"

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"testing"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"
)

var fixtureReady = func() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }()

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
func (b *fakeBoard) GetDatasourceType() string                       { return b.dsType }
func (b *fakeBoard) Render(udbctx.Context) (image.Image, error) {
	return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
}
func (b *fakeBoard) Init(_ udbctx.Context, _ json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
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
func (d *fakeDatasource) Init(_ context.Context, cfg json.RawMessage) error {
	d.initCalled = true
	d.initConfig = cfg
	return d.initErr
}
func (d *fakeDatasource) GetData() any                  { return nil }
func (d *fakeDatasource) Start(_ context.Context) error { d.started = true; return d.startErr }
func (d *fakeDatasource) DataChanged() <-chan struct{}  { return nil }
func (d *fakeDatasource) Ready() <-chan struct{}        { return fixtureReady }
func (d *fakeDatasource) Stop() error                   { return nil }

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

type synchronizedInitDatasource struct {
	fakeDatasource
	entered chan<- struct{}
	release <-chan struct{}
}

func (d *synchronizedInitDatasource) Init(context.Context, json.RawMessage) error {
	d.entered <- struct{}{}
	<-d.release
	return nil
}

func TestWireDatasources_Explicit(t *testing.T) {
	ds := &fakeDatasource{id: "ds1", dsType: "type-a"}
	board := &fakeBoard{id: "b1", dsType: "type-a"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{Datasource: "ds1"}}}

	WireDatasources(boards, map[string]types.Datasource{"ds1": ds}, nil)

	if boards[0].Datasource != ds {
		t.Fatal("expected explicit datasource to be wired")
	}
}

func TestWireDatasources_ExplicitNotFound(t *testing.T) {
	board := &fakeBoard{id: "b1", dsType: "type-a"}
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

func TestWireDatasourcesRejectsIncompatibleExplicitBinding(t *testing.T) {
	board := &fakeBoard{dsType: "type-a"}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{Datasource: "wrong"}}}
	warnings := 0
	WireDatasources(boards, map[string]types.Datasource{"wrong": &fakeDatasource{dsType: "type-b"}}, func() { warnings++ })
	if boards[0].Datasource != nil || warnings != 1 {
		t.Fatal("incompatible explicit datasource was accepted")
	}
	completed := 0
	if initialized := InitBoards(boards, types.BoardDimensions{Width: 64, Height: 32}, nil, func() { completed++ }); len(initialized) != 0 || board.initCalled || completed != 1 {
		t.Fatal("board with unavailable datasource was initialized")
	}
}

func TestWireDatasourcesDoesNotSupplyUnneededDatasource(t *testing.T) {
	board := &fakeBoard{}
	boards := []BoardEntry{{Board: board, Config: config.BoardConfig{Datasource: "source"}}}
	warnings := 0
	WireDatasources(boards, map[string]types.Datasource{"source": &fakeDatasource{dsType: "type-a"}}, func() { warnings++ })
	if boards[0].Datasource != nil || !boards[0].Unavailable || warnings != 1 {
		t.Fatal("board without a datasource requirement accepted an explicit binding")
	}
}

func TestAutomaticBindingUsesAllConfiguredInstances(t *testing.T) {
	one, two := &fakeDatasource{dsType: "type-a"}, &fakeDatasource{dsType: "type-a"}
	board := &fakeBoard{dsType: "type-a"}
	boards := []BoardEntry{{Board: board}}
	warnings := 0
	WireDatasourcesWithCatalog(boards, config.DatasourcesConfig{{Id: "one"}, {Id: "two"}}, map[string]types.Datasource{"one": one, "two": two}, map[string]types.Datasource{"one": one}, func() { warnings++ })
	if boards[0].Datasource != nil || !boards[0].Unavailable || warnings != 1 {
		t.Fatal("automatically rebound to the only ready source")
	}
}

func TestUnknownSourceTypePreventsOnlyAutomaticBinding(t *testing.T) {
	source := &fakeDatasource{dsType: "type-a"}
	boards := []BoardEntry{{Board: &fakeBoard{dsType: "type-a"}}, {Board: &fakeBoard{dsType: "type-a"}, Config: config.BoardConfig{Datasource: "one"}}}
	warnings := 0
	WireDatasourcesWithCatalog(boards, config.DatasourcesConfig{{Id: "one"}, {Id: "failed"}}, map[string]types.Datasource{"one": source}, map[string]types.Datasource{"one": source}, func() { warnings++ })
	if !boards[0].Unavailable || boards[1].Datasource != source || warnings != 1 {
		t.Fatal("unknown source type was handled incorrectly")
	}
}
