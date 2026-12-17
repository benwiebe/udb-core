package main

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-core/internal/scheduler"
	"github.com/benwiebe/udb-plugin-library/render"
	"github.com/benwiebe/udb-plugin-library/types"
)

const fixtureAlertType = "example/fixture/flyover"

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
	eventType     string
	publish       types.AlertPublisher
	config        string
	startErr      error
	startupQueued bool
}

func (*alertFixtureSource) GetId() string                { return "source" }
func (*alertFixtureSource) GetName() string              { return "Alert source" }
func (*alertFixtureSource) GetType() string              { return "example/fixture/aircraft" }
func (*alertFixtureSource) GetData() any                 { return nil }
func (*alertFixtureSource) DataChanged() <-chan struct{} { return nil }
func (d *alertFixtureSource) Init(raw json.RawMessage) error {
	d.config = string(raw)
	return nil
}
func (d *alertFixtureSource) AlertTypes() []string                     { return []string{d.eventType} }
func (d *alertFixtureSource) SetAlertPublisher(p types.AlertPublisher) { d.publish = p }
func (d *alertFixtureSource) Start(context.Context) error {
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
func (b *alertFixtureBoard) Init(raw json.RawMessage, dims types.BoardDimensions) error {
	b.config, b.dims = string(raw), dims
	return nil
}
func (b *alertFixtureBoard) PrepareAlert(event types.AlertEvent) (types.AlertRenderer, error) {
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
		registered := plugins.PluginList{&alertFixturePlugin{source, board}}
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		d := &alertFixtureDisplay{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- scheduler.RunWithSplash(ctx, d, nil, func(bool, bool) image.Image { return splash }, nil, nil,
				func(report plugins.StartupErrorReporter) (scheduler.StartupRotation, error) {
					rotation, _, err := initializeRotation(ctx, &cfg, registered, nil, report, nil)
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
		if len(d.frames) != 4 || d.frames[0].image != splash || d.frames[2].image != board.frame ||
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
		name, want string
		change     func(*config.RootConfig, *alertFixtureSource)
	}{
		{"incompatible source", "does not publish alert type", func(_ *config.RootConfig, ds *alertFixtureSource) {
			ds.eventType = "example/fixture/weather"
		}},
		{"unknown source", "unknown or failed to initialize", func(cfg *config.RootConfig, _ *alertFixtureSource) {
			cfg.AlertBoards[0].Datasource = "other"
		}},
		{"invalid bounds", "minDurationSeconds exceeds maxDurationSeconds", func(cfg *config.RootConfig, _ *alertFixtureSource) {
			maximum := 1
			cfg.AlertBoards[0].MaxDurationSeconds = &maximum
		}},
		{"playlist reference", "references unknown board", func(cfg *config.RootConfig, _ *alertFixtureSource) {
			cfg.Scheduling.Playlists = []config.PlaylistConfig{{ID: "normal", Boards: []config.PlaylistBoardConfig{{Board: "board"}}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := alertFixtureConfig(t)
			ds := &alertFixtureSource{eventType: fixtureAlertType}
			tc.change(&cfg, ds)
			registered := plugins.PluginList{&alertFixturePlugin{ds, &alertFixtureBoard{}}}
			_, _, err := initializeRotation(context.Background(), &cfg, registered, nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestAlertSourceStartFailureDisablesItsBoards(t *testing.T) {
	cfg := alertFixtureConfig(t)
	ds := &alertFixtureSource{eventType: fixtureAlertType, startErr: errors.New("unavailable")}
	registered := plugins.PluginList{&alertFixturePlugin{ds, &alertFixtureBoard{}}}
	result, _, err := initializeRotation(context.Background(), &cfg, registered, nil, nil, nil)
	if err != nil || result.Alerts != nil || ds.publish == nil || ds.publish(fixtureEvent()) {
		t.Fatalf("failed datasource left an active alert route: %v, %v", result.Alerts, err)
	}
}
