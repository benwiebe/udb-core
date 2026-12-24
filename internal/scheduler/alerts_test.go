package scheduler

import udbctx "context"

import (
	"context"
	"encoding/json"
	"image"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/render"
	"github.com/benwiebe/udb-plugin-library/types"
)

const testAlertType = "example/test/message"

type testAlertSource struct {
	fakeDatasource
	publish types.AlertPublisher
}

func (*testAlertSource) AlertTypes() []string                       { return []string{testAlertType} }
func (s *testAlertSource) SetAlertPublisher(p types.AlertPublisher) { s.publish = p }

type testAlertBoard struct {
	render types.AlertRenderer
	events []string
}

func (*testAlertBoard) Init(udbctx.Context, json.RawMessage, types.BoardDimensions) error { return nil }
func (*testAlertBoard) AlertType() string                                                 { return testAlertType }
func (b *testAlertBoard) PrepareAlert(_ udbctx.Context, event types.AlertEvent) (types.AlertRenderer, error) {
	b.events = append(b.events, string(event.Payload))
	return b.render, nil
}

func testEvent(duration, age time.Duration, payload string) types.AlertEvent {
	now := time.Now()
	return types.AlertEvent{Type: testAlertType, OccurredAt: now, ExpiresAt: now.Add(age), Duration: duration, Payload: json.RawMessage(payload)}
}

func testAlertQueue(board *testAlertBoard) (*AlertQueue, *testAlertSource) {
	source := &testAlertSource{}
	ds := map[string]types.Datasource{"source": source}
	entry := plugins.AlertBoardEntry{
		Config: config.AlertBoardConfig{Datasource: "source", BoardID: "alert"},
		Board:  board, EventType: board.AlertType(), MinDuration: 2 * time.Second, MaxDuration: 3 * time.Second,
	}
	return NewAlertQueue([]plugins.AlertBoardEntry{entry}, ds).KeepStarted(ds), source
}

type alertTestDisplay struct {
	brightnessTestDisplay
	labels map[image.Image]string
}

func (d *alertTestDisplay) Render(frame image.Image) error {
	d.record(d.labels[frame])
	return nil
}

func TestAlertsInterruptUnlimitedVisitAndResumeAtNextEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		intro := image.NewGray(image.Rect(0, 0, 1, 1))
		details := image.NewGray(image.Rect(0, 0, 1, 1))
		next := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "rotation", intro: "intro", details: "details", next: "next"}}
		board := &testAlertBoard{render: render.IntroThenDetails(
			types.Animation{{Img: intro, Duration: time.Second}}, render.StillAlert(details), time.Second,
		)}
		queue, source := testAlertQueue(board)
		firstNormal := &fakeDynamicBoard{frameDuration: time.Hour}
		secondNormal := &fakeSequenceBoard{frames: types.Animation{{Img: next, Duration: time.Hour}}}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			r := boardRotation{display: d, alerts: queue}
			r.run(ctx, []plugins.BoardEntry{makeEntry(firstNormal, 0), makeEntry(secondNormal, 60)}, nil, nil)
		}()
		synctest.Wait()
		time.Sleep(time.Second)
		first := testEvent(time.Second, time.Second, `{"id":1}`)
		if !source.publish(first) {
			t.Fatal("first event rejected")
		}
		first.Payload[6] = '9'
		if !source.publish(testEvent(time.Second, time.Second, `{"id":2}`)) ||
			!source.publish(testEvent(time.Hour, time.Minute, `{"id":3}`)) {
			t.Fatal("concurrent arrivals were not queued")
		}
		time.Sleep(5*time.Second + time.Millisecond)
		cancel()
		synctest.Wait()
		want := []displayEvent{
			{"rotation", start}, {"intro", start.Add(time.Second)}, {"details", start.Add(2 * time.Second)},
			{"intro", start.Add(3 * time.Second)}, {"details", start.Add(4 * time.Second)}, {"next", start.Add(6 * time.Second)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got frames %v, want %v", d.events, want)
		}
		if want := []string{`{"id":1}`, `{"id":3}`}; !slices.Equal(board.events, want) {
			t.Fatalf("got payloads %v, want %v", board.events, want)
		}
	})
}

func TestOffHoursCancelAlertAndClearQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		power := NewPowerController(testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:01", End: "00:02"}))
		blank, details := image.NewGray(image.Rect(0, 0, 1, 1)), image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blank: "blank", details: "alert"}}
		board := &testAlertBoard{render: render.StillAlert(details)}
		queue, source := testAlertQueue(board)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go runDisplaySchedule(ctx, d, power, nil, nil, func(active context.Context) {
			r := boardRotation{display: d, alerts: queue, blank: blank, power: power}
			r.run(active, nil, nil, nil)
		})
		time.Sleep(59 * time.Second)
		if !source.publish(testEvent(3*time.Second, time.Hour, `1`)) ||
			!source.publish(testEvent(3*time.Second, time.Hour, `2`)) {
			t.Fatal("awake alert rejected")
		}
		time.Sleep(2 * time.Second)
		if source.publish(testEvent(time.Second, time.Hour, `3`)) {
			t.Fatal("sleeping display accepted an alert")
		}
		time.Sleep(time.Minute)
		if !source.publish(testEvent(time.Second, time.Hour, `4`)) {
			t.Fatal("alert after waking rejected")
		}
		synctest.Wait()
		cancel()
		synctest.Wait()
		want := []displayEvent{
			{"blank", start}, {"alert", start.Add(59 * time.Second)}, {"sleep", start.Add(time.Minute)},
			{"wake", start.Add(2 * time.Minute)}, {"blank", start.Add(2 * time.Minute)}, {"alert", start.Add(121 * time.Second)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got frames %v, want %v", d.events, want)
		}
		if want := []string{"1", "4"}; !slices.Equal(board.events, want) {
			t.Fatalf("got payloads %v, want %v", board.events, want)
		}
	})
}

func TestAlertInterruptsOverrideAndRefreshesFactsBeforeResuming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		alertFrame := image.NewGray(image.Rect(0, 0, 1, 1))
		overrideFrame := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{blankImg: "normal", alertFrame: "alert", overrideFrame: "override"}}
		normal := makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0)
		override := makeEntry(&fakeSequenceBoard{frames: types.Animation{{Img: overrideFrame, Duration: time.Hour}}}, 60)
		normal.Config.ID, override.Config.ID = "normal", "override"
		factSource := &factDatasource{}
		factSource.setFact("away", types.SchedulingFact{Value: true, ValidUntil: start.Add(2 * time.Second)})
		sources := map[string]types.Datasource{"facts": factSource}
		overrides, err := NewBoardOverrideSchedule([]config.BoardOverrideConfig{{
			Board: "override",
			When:  config.ConditionConfig{Datasource: "facts", Field: "away", Equals: json.RawMessage("true")},
		}}, config.BoardsConfig{normal.Config, override.Config}, []plugins.BoardEntry{normal, override},
			config.DatasourcesConfig{{Id: "facts"}}, sources, sources)
		if err != nil {
			t.Fatal(err)
		}
		queue, source := testAlertQueue(&testAlertBoard{render: render.StillAlert(alertFrame)})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			r := boardRotation{display: d, alerts: queue}
			r.run(ctx, []plugins.BoardEntry{normal, override}, nil, overrides)
		}()
		time.Sleep(time.Second)
		if !source.publish(testEvent(3*time.Second, time.Minute, "")) {
			t.Fatal("alert rejected while override was active")
		}
		time.Sleep(4 * time.Second)
		cancel()
		synctest.Wait()
		want := []displayEvent{{"override", start}, {"alert", start.Add(time.Second)}, {"normal", start.Add(4 * time.Second)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got frames %v, want %v", d.events, want)
		}
	})
}

func TestAlertQueueRejectsInvalidEventsAndReclaimsExpiredCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue, source := testAlertQueue(&testAlertBoard{})
		if source.publish(testEvent(time.Second, time.Hour, `null`)) {
			t.Fatal("accepted event before the scheduler was ready")
		}
		queue.open(context.Background(), nil)
		defer queue.close()
		wrongType := testEvent(time.Second, time.Hour, "")
		wrongType.Type = "example/test/other"
		for _, event := range []types.AlertEvent{
			wrongType, testEvent(0, time.Hour, ""), testEvent(time.Second, 0, ""), testEvent(time.Second, time.Hour, "{"),
		} {
			if source.publish(event) {
				t.Fatalf("accepted invalid event %+v", event)
			}
		}
		for i := range alertQueueCapacity {
			if !source.publish(testEvent(time.Second, time.Second, "")) {
				t.Fatalf("rejected queued event %d", i)
			}
		}
		if source.publish(testEvent(time.Second, time.Hour, "")) {
			t.Fatal("overfilled the queue")
		}
		time.Sleep(time.Second)
		if !source.publish(testEvent(time.Second, time.Hour, `"fresh"`)) {
			t.Fatal("expired events prevented admission")
		}
		if event, ok := queue.next(); !ok || string(event.event.Payload) != `"fresh"` {
			t.Fatalf("expected fresh event, got %+v", event.event)
		}
	})
}

func TestAlertRouteReloadKeepsOnlyPreviouslyQueuedUnchangedTargets(t *testing.T) {
	source := &testAlertSource{}
	sources := map[string]types.Datasource{"source": source}
	queue := NewAlertQueue(nil, sources).KeepStarted(sources)
	queue.open(context.Background(), nil)
	defer queue.close()
	event := testEvent(time.Second, time.Minute, `1`)
	if source.publish == nil || source.publish(event) {
		t.Fatal("expected a registered publisher to reject events with no routes")
	}
	entry := func(id string) plugins.AlertBoardEntry {
		return plugins.AlertBoardEntry{
			Board:     &testAlertBoard{},
			Config:    config.AlertBoardConfig{BoardID: id, Datasource: "source"},
			EventType: event.Type,
		}
	}
	retained, removed, added := entry("retained"), entry("removed"), entry("added")
	queue.replaceRoutes([]plugins.AlertBoardEntry{removed, retained})
	if !source.publish(event) || !source.publish(testEvent(time.Second, time.Minute, `2`)) {
		t.Fatal("expected both events to be queued")
	}
	queue.replaceRoutes([]plugins.AlertBoardEntry{added, retained})
	for _, want := range []string{"1", "2"} {
		next, ok := queue.next()
		if !ok || string(next.event.Payload) != want || len(next.targets) != 1 || next.targets[0].Config.BoardID != "retained" {
			t.Fatalf("expected event %s to retain only the unchanged target, got %+v", want, next)
		}
	}
	if !source.publish(event) {
		t.Fatal("expected new event to be accepted")
	}
	next, ok := queue.next()
	if !ok || len(next.targets) != 2 || next.targets[0].Config.BoardID != "added" {
		t.Fatalf("expected newly added binding to receive new event, got %+v", next)
	}
}
