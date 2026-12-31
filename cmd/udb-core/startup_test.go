package main

import udbctx "context"

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-core/internal/scheduler"
	"github.com/benwiebe/udb-plugin-library/render"
	"github.com/benwiebe/udb-plugin-library/types"
)

var fixtureReady = func() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }()

const fixtureAlertType = "example/fixture/flyover"

func sameTestPixel(actual, expected image.Image) bool {
	return actual != nil && expected != nil && color.RGBAModel.Convert(actual.At(0, 0)) == color.RGBAModel.Convert(expected.At(0, 0))
}

type alertFixturePlugin struct {
	source *alertFixtureSource
	board  *alertFixtureBoard
}

func (*alertFixturePlugin) GetId() string                      { return "fixture" }
func (*alertFixturePlugin) GetName() string                    { return "Alert fixture" }
func (*alertFixturePlugin) Configure(types.PluginConfig) error { return nil }
func (p *alertFixturePlugin) GetDatasourceMap() map[string]types.DatasourceFactory {
	return map[string]types.DatasourceFactory{"source": func() types.Datasource { return p.source }}
}
func (p *alertFixturePlugin) GetAlertBoardMap() map[string]types.AlertBoardFactory {
	return map[string]types.AlertBoardFactory{"board": func() types.AlertBoard { return p.board }}
}

type alertFixtureSource struct {
	eventType        string
	publish          types.AlertPublisher
	config           string
	startErr         error
	startupQueued    bool
	stopped          atomic.Int32
	startContext     context.Context
	cancelBeforeStop atomic.Bool
}

func (*alertFixtureSource) GetId() string                { return "source" }
func (*alertFixtureSource) GetName() string              { return "Alert source" }
func (*alertFixtureSource) GetType() string              { return "example/fixture/aircraft" }
func (*alertFixtureSource) GetData() any                 { return nil }
func (*alertFixtureSource) DataChanged() <-chan struct{} { return nil }
func (d *alertFixtureSource) Init(_ context.Context, raw json.RawMessage) error {
	d.config = string(raw)
	return nil
}

func (d *alertFixtureSource) Ready() <-chan struct{} { return fixtureReady }
func (d *alertFixtureSource) Stop() error {
	if d.startContext != nil && d.startContext.Err() != nil {
		d.cancelBeforeStop.Store(true)
	}
	d.stopped.Add(1)
	return nil
}
func (d *alertFixtureSource) AlertTypes() []string                     { return []string{d.eventType} }
func (d *alertFixtureSource) SetAlertPublisher(p types.AlertPublisher) { d.publish = p }
func (d *alertFixtureSource) Start(ctx context.Context) error {
	d.startContext = ctx
	if d.publish == nil {
		return errors.New("missing publisher at datasource Start")
	}
	d.startupQueued = d.publish(fixtureEvent())
	return d.startErr
}

func fixtureEvent() types.AlertEvent {
	now := time.Now()
	return types.AlertEvent{
		Type: fixtureAlertType, OccurredAt: now, ExpiresAt: now.Add(time.Minute),
		Duration: time.Second, Payload: json.RawMessage(`{"aircraft":"ABC123"}`),
	}
}

type alertFixtureBoard struct {
	frame   image.Image
	payload string
	config  string
	dims    types.BoardDimensions
}

func (*alertFixtureBoard) AlertType() string { return fixtureAlertType }
func (b *alertFixtureBoard) Init(_ udbctx.Context, raw json.RawMessage, dims types.BoardDimensions) error {
	b.config, b.dims = string(raw), dims
	return nil
}
func (b *alertFixtureBoard) PrepareAlert(_ udbctx.Context, event types.AlertEvent) (types.AlertRenderer, error) {
	b.payload = string(event.Payload)
	return render.StillAlert(b.frame), nil
}

type alertFixtureFrame struct {
	image image.Image
	at    time.Time
}

type alertFixtureDisplay struct{ frames []alertFixtureFrame }

func (*alertFixtureDisplay) CloseDisplay() {}
func (*alertFixtureDisplay) Sleep() error  { return nil }
func (*alertFixtureDisplay) Wake() error   { return nil }
func (d *alertFixtureDisplay) Render(frame image.Image) error {
	d.frames = append(d.frames, alertFixtureFrame{image: frame, at: time.Now()})
	return nil
}

func alertFixtureConfig(t *testing.T) config.RootConfig {
	t.Helper()
	var cfg config.RootConfig
	if err := json.Unmarshal([]byte(`{
	  "display":{"width":64,"height":32},
	  "datasources":[{"id":"local","plugin":"fixture","datasourceId":"source","config":{"radiusKm":3}}],
	  "alert_boards":[{"plugin":"fixture","boardId":"board","datasource":"local","minDurationSeconds":2,"config":{"showAltitude":true}}]
	}`), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestAlertOnlyConfigFromStartupThroughDisplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := alertFixtureConfig(t)
		source := &alertFixtureSource{eventType: fixtureAlertType}
		board := &alertFixtureBoard{frame: image.NewGray(image.Rect(0, 0, 64, 32))}
		board.frame.(*image.Gray).SetGray(0, 0, color.Gray{Y: 200})
		registered := plugins.PluginList{&alertFixturePlugin{source, board}}
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		d := &alertFixtureDisplay{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		runtimeReady := make(chan *rotationConfig, 1)
		go func() {
			done <- scheduler.RunWithSplash(ctx, d, nil, func(bool, bool) image.Image { return splash }, nil, nil,
				func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
					rotation, runtime, err := initializeRotation(ctx, &cfg, registered, nil, report, nil)
					runtimeReady <- runtime
					return rotation, err
				})
		}()
		synctest.Wait()
		start := time.Now()
		if source.startupQueued || source.publish == nil || !source.publish(fixtureEvent()) {
			t.Fatal("publisher was not available exclusively after scheduler handoff")
		}
		time.Sleep(2500 * time.Millisecond)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		(<-runtimeReady).cleanup(context.Background())
		if len(d.frames) != 4 || d.frames[0].image != splash || !sameTestPixel(d.frames[2].image, board.frame) ||
			d.frames[3].image != d.frames[1].image || !d.frames[3].at.Equal(start.Add(2*time.Second)) {
			t.Fatalf("expected splash, blank, alert for two seconds, and blank again, got %+v", d.frames)
		}
		if source.config != `{"radiusKm":3}` || board.config != `{"showAltitude":true}` ||
			board.payload != `{"aircraft":"ABC123"}` || board.dims != (types.BoardDimensions{Width: 64, Height: 32}) {
			t.Fatalf("unexpected source or board inputs: source=%s board=%+v", source.config, board)
		}
		if source.publish(fixtureEvent()) {
			t.Fatal("publisher accepted an event after shutdown")
		}
	})
}

func TestInvalidAlertConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*config.RootConfig, *alertFixtureSource)
	}{
		{"incompatible source", func(_ *config.RootConfig, ds *alertFixtureSource) { ds.eventType = "example/fixture/weather" }},
		{"unknown source", func(cfg *config.RootConfig, _ *alertFixtureSource) { cfg.AlertBoards[0].Datasource = "other" }},
		{"invalid bounds", func(cfg *config.RootConfig, _ *alertFixtureSource) {
			maximum := 1
			cfg.AlertBoards[0].MaxDurationSeconds = &maximum
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := alertFixtureConfig(t)
			ds := &alertFixtureSource{eventType: fixtureAlertType}
			tc.change(&cfg, ds)
			registered := plugins.PluginList{&alertFixturePlugin{ds, &alertFixtureBoard{}}}
			warnings := 0
			rotation, runtime, err := initializeRotation(context.Background(), &cfg, registered, nil, func() { warnings++ }, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer runtime.cleanup(context.Background())
			if !rotation.Degraded || !rotation.AllowEmpty || rotation.Alerts.HasRoutes() || warnings == 0 {
				t.Fatal("failed alert board did not produce a usable degraded startup")
			}
		})
	}
}

func TestAlertSourceStartFailureDisablesItsBoards(t *testing.T) {
	cfg := alertFixtureConfig(t)
	ds := &alertFixtureSource{eventType: fixtureAlertType, startErr: errors.New("unavailable")}
	registered := plugins.PluginList{&alertFixturePlugin{ds, &alertFixtureBoard{}}}
	result, _, err := initializeRotation(context.Background(), &cfg, registered, nil, nil, nil)
	if err != nil || result.Alerts.HasRoutes() || ds.publish == nil || ds.publish(fixtureEvent()) {
		t.Fatalf("failed datasource left an active alert route: %v, %v", result.Alerts, err)
	}
}

type liveBoardFixturePlugin struct {
	*alertFixturePlugin
	frames map[string]image.Image
}

func (p *liveBoardFixturePlugin) GetBoardMap() map[string]types.BoardFactory {
	factories := make(map[string]types.BoardFactory)
	for id, frame := range p.frames {
		factories[id] = func() types.Board { return &liveBoardFixture{id, frame} }
	}
	return factories
}

type liveBoardFixture struct {
	id    string
	frame image.Image
}

func (b *liveBoardFixture) GetId() string                                 { return b.id }
func (b *liveBoardFixture) GetName() string                               { return b.id }
func (*liveBoardFixture) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (*liveBoardFixture) GetDatasourceType() string                       { return "" }
func (*liveBoardFixture) Init(udbctx.Context, json.RawMessage, types.Datasource, types.BoardDimensions) error {
	return nil
}
func (b *liveBoardFixture) Render(udbctx.Context) (image.Image, error) { return b.frame, nil }

func (*alertFixtureSource) SchedulingFields() map[string]types.SchedulingField {
	return map[string]types.SchedulingField{"active": {}}
}
func (*alertFixtureSource) SchedulingFacts() map[string]types.SchedulingFact {
	return map[string]types.SchedulingFact{"active": {Value: true, ValidUntil: time.Now().Add(time.Minute)}}
}

func TestBoardEditorAppliesBoardOverrideAndFirstAlertRoute(t *testing.T) {
	const initial = `{
		"display":{"width":64,"height":32},
		"datasources":[{"id":"local","plugin":"fixture","datasourceId":"source"}],
		"boards":[{"id":"normal","plugin":"fixture","boardId":"normal","durationSeconds":30}]
	}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		normal := image.NewRGBA(image.Rect(0, 0, 64, 32))
		alternate := image.NewRGBA(normal.Bounds())
		alert := image.NewRGBA(normal.Bounds())
		normal.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
		alternate.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})
		alert.SetRGBA(0, 0, color.RGBA{B: 255, A: 255})
		ds := &alertFixtureSource{eventType: fixtureAlertType}
		plugin := &liveBoardFixturePlugin{
			alertFixturePlugin: &alertFixturePlugin{ds, &alertFixtureBoard{frame: alert}},
			frames:             map[string]image.Image{"normal": normal, "alternate": alternate},
		}
		plans := scheduler.NewScheduleUpdates()
		display := &alertFixtureDisplay{}
		type editorState struct {
			editor  *config.ScheduleEditor
			runtime *rotationConfig
		}
		editorReady := make(chan editorState, 1)
		done := make(chan error, 1)
		go func() {
			splash := image.NewRGBA(normal.Bounds())
			done <- scheduler.RunWithSplash(ctx, display, nil, func(bool, bool) image.Image { return splash }, nil, plans,
				func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
					rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{plugin}, nil, report, nil)
					if err == nil {
						editorReady <- editorState{newScheduleEditor(loader, runtime, plans, rotation.Plan, 0), runtime}
					}
					return rotation, err
				})
		}()
		var state editorState
		select {
		case state = <-editorReady:
		case err := <-done:
			t.Fatalf("startup failed: %v", err)
		}
		editor := state.editor
		if id, ok := <-state.runtime.sources.Recoveries(); ok {
			if err := state.runtime.recover(id); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if ds.publish == nil || ds.publish(fixtureEvent()) || !sameTestPixel(display.frames[len(display.frames)-1].image, normal) {
			t.Fatal("expected normal board and a registered publisher with no routes")
		}
		boardView, revision, err := editor.Boards()
		if err != nil {
			t.Fatal(err)
		}
		boardView.Boards = append(boardView.Boards, config.BoardEdit{BoardConfig: config.BoardConfig{
			ID: "alternate", Plugin: "fixture", BoardId: "alternate", DurationSeconds: intPtr(5),
		}})
		boardView.AlertBoards = append(boardView.AlertBoards, config.AlertBoardEdit{AlertBoardConfig: config.AlertBoardConfig{
			Plugin: "fixture", BoardID: "board", Datasource: "local",
		}})
		boardView.Overrides = append(boardView.Overrides, config.BoardOverrideEdit{BoardOverrideConfig: config.BoardOverrideConfig{
			Board: "alternate", When: config.ConditionConfig{Datasource: "local", Field: "active", Equals: json.RawMessage("true")},
		}})
		if _, _, err := editor.SaveBoards(ctx, revision, boardView.BoardSettings); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second) // Finite visits hand off at their deadline.
		synctest.Wait()
		playlistView, _, err := editor.Playlists()
		if err != nil || !playlistView.Applied || len(playlistView.Boards) != 2 || playlistView.Boards[1].ID != "alternate" {
			t.Fatalf("unexpected applied board choices: %+v, %v", playlistView, err)
		}
		if !sameTestPixel(display.frames[len(display.frames)-1].image, alternate) || !ds.publish(fixtureEvent()) {
			t.Fatal("expected alternate board selected by saved rule and first live alert route")
		}
		synctest.Wait()
		if !sameTestPixel(display.frames[len(display.frames)-1].image, alert) {
			t.Fatal("alert did not render")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		state.runtime.cleanup(context.Background())
	})
}

func TestDatasourceCleanupAfterStartupFailureAndFailedStart(t *testing.T) {
	t.Run("initialization fails after datasource init", func(t *testing.T) {
		cfg := alertFixtureConfig(t)
		cfg.Scheduling.Playlists = []config.PlaylistConfig{{ID: "normal", Boards: []config.PlaylistBoardConfig{{Board: "missing"}}}}
		source := &alertFixtureSource{eventType: fixtureAlertType}
		_, _, err := initializeRotation(context.Background(), &cfg, plugins.PluginList{&alertFixturePlugin{source, &alertFixtureBoard{}}}, nil, nil, nil)
		if err == nil || source.stopped.Load() != 1 {
			t.Fatalf("error %v, Stop calls %d", err, source.stopped.Load())
		}
	})
	t.Run("start fails", func(t *testing.T) {
		cfg := alertFixtureConfig(t)
		source := &alertFixtureSource{eventType: fixtureAlertType, startErr: errors.New("offline")}
		_, runtime, err := initializeRotation(context.Background(), &cfg, plugins.PluginList{&alertFixturePlugin{source, &alertFixtureBoard{}}}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		runtime.cleanup(context.Background())
		runtime.cleanup(context.Background())
		if source.stopped.Load() != 1 {
			t.Fatalf("Stop calls %d, want 1", source.stopped.Load())
		}
		if !source.cancelBeforeStop.Load() {
			t.Fatal("source lifetime was not cancelled before Stop")
		}
	})
}

func TestUnavailableAlertDoesNotBlockOtherRoutes(t *testing.T) {
	cfg := alertFixtureConfig(t)
	bad := cfg.AlertBoards[0]
	bad.Datasource = "missing"
	cfg.AlertBoards = append([]config.AlertBoardConfig{bad}, cfg.AlertBoards...)
	source := &alertFixtureSource{eventType: fixtureAlertType}
	warnings := 0
	rotation, runtime, err := initializeRotation(context.Background(), &cfg, plugins.PluginList{&alertFixturePlugin{source, &alertFixtureBoard{}}}, nil, func() { warnings++ }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.cleanup(context.Background())
	if warnings != 1 || !rotation.Alerts.HasRoutes() {
		t.Fatal("unavailable route blocked the valid alert route")
	}
}

type recoveringSource struct {
	ready   chan struct{}
	stopped atomic.Int32
}

func (*recoveringSource) GetName() string                             { return "recovering" }
func (*recoveringSource) GetType() string                             { return "example/recovery/v1" }
func (*recoveringSource) Init(context.Context, json.RawMessage) error { return nil }
func (*recoveringSource) GetData() any                                { return nil }
func (*recoveringSource) Start(context.Context) error                 { return nil }
func (s *recoveringSource) Ready() <-chan struct{}                    { return s.ready }
func (*recoveringSource) DataChanged() <-chan struct{}                { return nil }
func (s *recoveringSource) Stop() error                               { s.stopped.Add(1); return nil }

type recoveringBoard struct {
	frame image.Image
	inits *atomic.Int32
}

func (*recoveringBoard) GetId() string                                   { return "board" }
func (*recoveringBoard) GetName() string                                 { return "Recovered board" }
func (*recoveringBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (*recoveringBoard) GetDatasourceType() string                       { return "example/recovery/v1" }
func (b *recoveringBoard) Init(_ udbctx.Context, _ json.RawMessage, ds types.Datasource, _ types.BoardDimensions) error {
	if ds == nil {
		return errors.New("missing source")
	}
	if b.inits != nil {
		b.inits.Add(1)
	}
	return nil
}
func (b *recoveringBoard) Render(udbctx.Context) (image.Image, error) { return b.frame, nil }

type recoveringPlugin struct {
	source *recoveringSource
	frame  image.Image
	inits  atomic.Int32
}

func (*recoveringPlugin) GetId() string                      { return "recovery" }
func (*recoveringPlugin) GetName() string                    { return "Recovery" }
func (*recoveringPlugin) Configure(types.PluginConfig) error { return nil }
func (p *recoveringPlugin) GetDatasourceMap() map[string]types.DatasourceFactory {
	return map[string]types.DatasourceFactory{"source": func() types.Datasource { return p.source }}
}
func (p *recoveringPlugin) GetBoardMap() map[string]types.BoardFactory {
	return map[string]types.BoardFactory{"board": func() types.Board { return &recoveringBoard{frame: p.frame, inits: &p.inits} }}
}

type recoveryDisplay struct{ frames chan image.Image }

func (*recoveryDisplay) CloseDisplay()                    {}
func (*recoveryDisplay) Sleep() error                     { return nil }
func (*recoveryDisplay) Wake() error                      { return nil }
func (d *recoveryDisplay) Render(frame image.Image) error { d.frames <- frame; return nil }

func TestDatasourceRecoveryAddsBoardAtSchedulerHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const raw = `{"display":{"width":64,"height":32},"datasources":[{"id":"feed","plugin":"recovery","datasourceId":"source"}],"boards":[{"id":"board","plugin":"recovery","boardId":"board","datasource":"feed","durationSeconds":5}],"scheduling":{"default_playlist":"main","playlists":[{"id":"main","boards":[{"board":"board"}]}]}}`
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := config.NewConfigLoaderWithPath(path)
		if err := loader.Load(); err != nil {
			t.Fatal(err)
		}
		source := &recoveringSource{ready: make(chan struct{})}
		frame := image.NewRGBA(image.Rect(0, 0, 64, 32))
		frame.SetRGBA(0, 0, color.RGBA{R: 255, G: 128, A: 255})
		plugin := &recoveringPlugin{source: source, frame: frame}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type initialized struct {
			rotation scheduler.StartupRotation
			runtime  *rotationConfig
			err      error
		}
		result := make(chan initialized, 1)
		go func() {
			rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{plugin}, nil, nil, nil)
			result <- initialized{rotation, runtime, err}
		}()
		synctest.Wait()
		time.Sleep(10 * time.Second)
		got := <-result
		if got.err != nil || !got.rotation.Degraded || got.runtime == nil {
			t.Fatalf("startup: %+v", got)
		}
		plans := scheduler.NewScheduleUpdates()
		editor := newScheduleEditor(loader, got.runtime, plans, got.rotation.Plan, 100)
		view, revision, err := editor.Playlists()
		if err != nil {
			t.Fatal(err)
		}
		seconds := 7
		view.Playlists[0].Boards[0].DurationSeconds = &seconds
		if _, _, err := editor.SavePlaylists(ctx, revision, view.PlaylistSettings); err != nil {
			t.Fatalf("save playlist while its only board is offline: %v", err)
		}
		d := &recoveryDisplay{frames: make(chan image.Image, 8)}
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		stopped := make(chan error, 1)
		go func() {
			stopped <- scheduler.RunWithSplash(ctx, d, nil, func(bool, bool) image.Image { return splash }, nil, plans, func(plugins.StartupErrorReporter) (scheduler.StartupRotation, error) { return got.rotation, nil })
		}()
		synctest.Wait()
		close(source.ready)
		id := <-got.runtime.sources.Recoveries()
		if err := got.runtime.recover(id); err != nil {
			t.Fatal(err)
		}
		boardView, _, err := editor.Boards()
		if err != nil || len(boardView.Datasources) != 1 || boardView.Datasources[0].ID != "feed" {
			t.Fatalf("datasource catalog after recovery: %+v, %v", boardView.Datasources, err)
		}
		synctest.Wait()
		found := false
		for len(d.frames) > 0 {
			if sameTestPixel(<-d.frames, frame) {
				found = true
			}
		}
		if !found {
			t.Fatal("recovered board was not displayed after handoff")
		}
		cancel()
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		got.runtime.cleanup(context.Background())
		if source.stopped.Load() != 1 {
			t.Fatalf("Stop called %d times", source.stopped.Load())
		}
	})
}

func TestEditorListsReadyDatasourceWithoutBoard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const raw = `{"display":{"width":64,"height":32},"datasources":[{"id":"feed","plugin":"recovery","datasourceId":"source"}]}`
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := config.NewConfigLoaderWithPath(path)
		if err := loader.Load(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		plugin := &recoveringPlugin{source: &recoveringSource{ready: make(chan struct{})}}
		close(plugin.source.ready)
		rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{plugin}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer runtime.cleanup(context.Background())
		editor := newScheduleEditor(loader, runtime, scheduler.NewScheduleUpdates(), rotation.Plan, 100)
		if id := <-runtime.sources.Recoveries(); id != "feed" {
			t.Fatalf("ready datasource notification = %q", id)
		} else if err := runtime.recover(id); err != nil {
			t.Fatal(err)
		}
		view, _, err := editor.Boards()
		if err != nil || len(view.Datasources) != 1 || view.Datasources[0].ID != "feed" || view.Datasources[0].Type != plugin.source.GetType() {
			t.Fatalf("datasource catalog: %+v, %v", view.Datasources, err)
		}
	})
}

func TestEditorSavesBoardDurationWithOfflinePlaylistAndOverrideTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const raw = `{
			"display":{"width":64,"height":32},
			"datasources":[
				{"id":"feed","plugin":"recovery","datasourceId":"source"},
				{"id":"facts","plugin":"fixture","datasourceId":"source"}
			],
			"boards":[
				{"id":"aircraft","plugin":"recovery","boardId":"board","datasource":"feed","durationSeconds":5},
				{"id":"clock","plugin":"fixture","boardId":"clock","durationSeconds":10}
			],
			"scheduling":{
				"default_playlist":"main",
				"playlists":[{"id":"main","boards":[{"board":"aircraft"},{"board":"clock"}]}],
				"board_overrides":[{"board":"aircraft","when":{"datasource":"facts","field":"active","equals":true}}]
			}
		}`
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := config.NewConfigLoaderWithPath(path)
		if err := loader.Load(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		clock := &liveBoardFixturePlugin{
			alertFixturePlugin: &alertFixturePlugin{source: &alertFixtureSource{eventType: fixtureAlertType}},
			frames:             map[string]image.Image{"clock": image.NewRGBA(image.Rect(0, 0, 64, 32))},
		}
		feed := &recoveringPlugin{source: &recoveringSource{ready: make(chan struct{})}}
		rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{clock, feed}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer runtime.cleanup(context.Background())
		if len(rotation.Boards) != 1 || rotation.Boards[0].Config.ID != "clock" {
			t.Fatalf("unexpected startup rotation: %+v", rotation.Boards)
		}
		editor := newScheduleEditor(loader, runtime, scheduler.NewScheduleUpdates(), rotation.Plan, 100)
		view, revision, err := editor.Boards()
		if err != nil {
			t.Fatal(err)
		}
		seconds := 12
		view.Boards[1].DurationSeconds = &seconds
		saved, _, err := editor.SaveBoards(ctx, revision, view.BoardSettings)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Boards[0].ID != "aircraft" || saved.Overrides[0].Board != "aircraft" || saved.Boards[1].EffectiveDurationSeconds() != 12 {
			t.Fatalf("unexpected saved boards or overrides: %+v", saved.BoardSettings)
		}
	})
}

func TestRecoveryDoesNotRestoreBoardRemovedByPendingSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const raw = `{"display":{"width":64,"height":32},"datasources":[{"id":"feed","plugin":"recovery","datasourceId":"source"}],"boards":[{"id":"board","plugin":"recovery","boardId":"board","datasource":"feed","durationSeconds":5}]}`
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := config.NewConfigLoaderWithPath(path)
		if err := loader.Load(); err != nil {
			t.Fatal(err)
		}
		source := &recoveringSource{ready: make(chan struct{})}
		plugin := &recoveringPlugin{source: source, frame: image.NewRGBA(image.Rect(0, 0, 64, 32))}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type initialized struct {
			rotation scheduler.StartupRotation
			runtime  *rotationConfig
			err      error
		}
		started := make(chan initialized, 1)
		go func() {
			rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{plugin}, nil, nil, nil)
			started <- initialized{rotation, runtime, err}
		}()
		synctest.Wait()
		time.Sleep(10 * time.Second)
		result := <-started
		if result.err != nil {
			t.Fatal(result.err)
		}
		defer result.runtime.cleanup(context.Background())
		plans := scheduler.NewScheduleUpdates()
		editor := newScheduleEditor(loader, result.runtime, plans, result.rotation.Plan, 100)
		view, revision, err := editor.Boards()
		if err != nil {
			t.Fatal(err)
		}
		view.Boards = nil
		saved, _, err := editor.SaveBoards(ctx, revision, view.BoardSettings)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Applied {
			t.Fatal("pending edit was marked applied")
		}
		close(source.ready)
		id := <-result.runtime.sources.Recoveries()
		if err := result.runtime.recover(id); err != nil {
			t.Fatal(err)
		}
		if plugin.inits.Load() != 0 {
			t.Fatal("recovery restored a board removed by the pending save")
		}
		after, _, err := editor.Boards()
		if err != nil {
			t.Fatal(err)
		}
		if len(after.Boards) != 0 || after.Applied {
			t.Fatal("recovery changed the pending saved revision")
		}
	})
}

func TestDatasourceRequirementsIncludesBoardsAlertsAndNestedConditions(t *testing.T) {
	nested := []config.ConditionConfig{{Datasource: "nested"}}
	when := config.ConditionConfig{All: &nested}
	cfg := &config.RootConfig{
		AlertBoards: []config.AlertBoardConfig{{Datasource: "alerts"}},
		Scheduling: config.SchedulingConfig{
			Playlists:      []config.PlaylistConfig{{When: &when, Boards: []config.PlaylistBoardConfig{{When: &config.ConditionConfig{Datasource: "entry"}}}}},
			BoardOverrides: []config.BoardOverrideConfig{{When: config.ConditionConfig{Datasource: "override"}}},
		},
	}
	boards := []plugins.BoardEntry{
		{Board: &recoveringBoard{}, Config: config.BoardConfig{Datasource: "explicit"}},
		{Board: &recoveringBoard{}},
		{Board: &liveBoardFixture{}},
	}
	ids, automatic := datasourceRequirements(cfg, boards)
	for _, id := range []string{"explicit", "alerts", "nested", "entry", "override"} {
		if !ids[id] {
			t.Errorf("missing requirement %q", id)
		}
	}
	if len(ids) != 5 || !automatic["example/recovery/v1"] || len(automatic) != 1 {
		t.Fatalf("requirements: %v, %v", ids, automatic)
	}
}

func TestRecoveryIgnoresRestartRequiredFileRevision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const raw = `{"display":{"width":64,"height":32},"datasources":[{"id":"feed","plugin":"recovery","datasourceId":"source"}],"boards":[{"id":"board","plugin":"recovery","boardId":"board","datasource":"feed","durationSeconds":5}]}`
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := config.NewConfigLoaderWithPath(path)
		if err := loader.Load(); err != nil {
			t.Fatal(err)
		}
		source := &recoveringSource{ready: make(chan struct{})}
		plugin := &recoveringPlugin{source: source, frame: image.NewRGBA(image.Rect(0, 0, 64, 32))}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type initialized struct {
			rotation scheduler.StartupRotation
			runtime  *rotationConfig
			err      error
		}
		started := make(chan initialized, 1)
		go func() {
			rotation, runtime, err := initializeRotation(ctx, loader.GetConfig(), plugins.PluginList{plugin}, nil, nil, nil)
			started <- initialized{rotation, runtime, err}
		}()
		synctest.Wait()
		time.Sleep(10 * time.Second)
		result := <-started
		if result.err != nil {
			t.Fatal(result.err)
		}
		defer result.runtime.cleanup(context.Background())
		editor := newScheduleEditor(loader, result.runtime, scheduler.NewScheduleUpdates(), result.rotation.Plan, 100)
		pending := strings.Replace(raw, `"datasourceId":"source"`, `"datasourceId":"source","config":{"changed":true}`, 1)
		if err := os.WriteFile(path, []byte(pending), 0o600); err != nil {
			t.Fatal(err)
		}
		close(source.ready)
		id := <-result.runtime.sources.Recoveries()
		if err := result.runtime.recover(id); err != nil {
			t.Fatal(err)
		}
		if plugin.inits.Load() != 1 {
			t.Fatal("accepted configuration did not recover")
		}
		view, _, err := editor.Boards()
		if err != nil {
			t.Fatal(err)
		}
		if view.Applied || len(view.RestartFields) != 1 || view.RestartFields[0] != "datasources" {
			t.Fatalf("pending revision status: %+v", view.ConfigEditStatus)
		}
	})
}

func intPtr(n int) *int { return &n }

type incrementalBoard struct {
	recoveringBoard
	entered chan struct{}
}

func (b *incrementalBoard) Init(ctx context.Context, raw json.RawMessage, ds types.Datasource, dims types.BoardDimensions) error {
	close(b.entered)
	return b.recoveringBoard.Init(ctx, raw, ds, dims)
}

type incrementalPlugin struct {
	fast, slow               *recoveringSource
	fastEntered, slowEntered chan struct{}
}

func (*incrementalPlugin) GetId() string                      { return "incremental" }
func (*incrementalPlugin) GetName() string                    { return "Incremental" }
func (*incrementalPlugin) Configure(types.PluginConfig) error { return nil }
func (p *incrementalPlugin) GetDatasourceMap() map[string]types.DatasourceFactory {
	return map[string]types.DatasourceFactory{"fast": func() types.Datasource { return p.fast }, "slow": func() types.Datasource { return p.slow }}
}
func (p *incrementalPlugin) GetBoardMap() map[string]types.BoardFactory {
	return map[string]types.BoardFactory{
		"fast": func() types.Board {
			return &incrementalBoard{recoveringBoard: recoveringBoard{frame: image.NewRGBA(image.Rect(0, 0, 64, 32))}, entered: p.fastEntered}
		},
		"slow": func() types.Board {
			return &incrementalBoard{recoveringBoard: recoveringBoard{frame: image.NewRGBA(image.Rect(0, 0, 64, 32))}, entered: p.slowEntered}
		},
	}
}
func TestStartupPreparesReadyBoardWhileAnotherRequiredSourceWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fastReady := make(chan struct{})
		close(fastReady)
		plugin := &incrementalPlugin{fast: &recoveringSource{ready: fastReady}, slow: &recoveringSource{ready: make(chan struct{})}, fastEntered: make(chan struct{}), slowEntered: make(chan struct{})}
		seconds := 1
		cfg := &config.RootConfig{Display: config.DisplayConfig{Width: 64, Height: 32}, Startup: &config.StartupConfig{TimeoutSeconds: &seconds, DatasourceTimeoutSeconds: &seconds}, Datasources: config.DatasourcesConfig{{Id: "fast", Plugin: "incremental", DatasourceId: "fast"}, {Id: "slow", Plugin: "incremental", DatasourceId: "slow"}}, Boards: config.BoardsConfig{{ID: "fast", Plugin: "incremental", BoardId: "fast", Datasource: "fast"}, {ID: "slow", Plugin: "incremental", BoardId: "slow", Datasource: "slow"}}}
		type outcome struct {
			rotation scheduler.StartupRotation
			runtime  *rotationConfig
			err      error
		}
		result := make(chan outcome, 1)
		go func() {
			rotation, runtime, err := initializeRotation(context.Background(), cfg, plugins.PluginList{plugin}, nil, nil, nil)
			result <- outcome{rotation, runtime, err}
		}()
		select {
		case <-plugin.fastEntered:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("ready board waited for unrelated slow source")
		}
		got := <-result
		if got.err != nil || len(got.rotation.Boards) != 1 || got.rotation.Boards[0].Config.ID != "fast" {
			t.Fatalf("ready board unavailable after global deadline: %+v, %v", got.rotation, got.err)
		}
		select {
		case <-plugin.slowEntered:
			t.Fatal("board initialized with an unready datasource")
		default:
		}
		got.runtime.cleanup(context.Background())
	})
}
