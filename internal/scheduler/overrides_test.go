package scheduler

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

type factDatasource struct {
	fakeDatasource
	mu    sync.Mutex
	facts map[string]types.SchedulingFact
	reads atomic.Int32
}

func (d *factDatasource) SchedulingFields() map[string]types.SchedulingField {
	return map[string]types.SchedulingField{
		"phase":    {EnumValues: []string{"live", "intermission"}},
		"away":     {},
		"distance": {Numeric: true, Unit: "km"},
	}
}

func (d *factDatasource) SchedulingFacts() map[string]types.SchedulingFact {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads.Add(1)
	return maps.Clone(d.facts)
}

func (d *factDatasource) setFact(field string, fact types.SchedulingFact) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.facts == nil {
		d.facts = make(map[string]types.SchedulingFact)
	}
	d.facts[field] = fact
}

func TestBoardOverrideValidation(t *testing.T) {
	const live = `{"datasource":"feed","field":"phase","equals":"live"}`
	testCases := []struct {
		name, board, duration, condition, want string
	}{
		{"unknown board", "unknown", "5", live, "unknown board"},
		{"zero duration", "game", "0", live, "effective durationSeconds"},
		{"unknown source", "game", "5", `{"datasource":"other","field":"phase","equals":"live"}`, "unknown datasource"},
		{"unknown field", "game", "5", `{"datasource":"feed","field":"status","equals":"live"}`, "no scheduling field"},
		{"unknown enum", "game", "5", `{"datasource":"feed","field":"phase","equals":"final"}`, "requires one of"},
		{"wrong type", "game", "5", `{"datasource":"feed","field":"away","equals":"false"}`, "requires a boolean"},
		{"number required", "game", "5", `{"datasource":"feed","field":"distance","lte":"10"}`, "must be a finite number"},
		{"null threshold", "game", "5", `{"datasource":"feed","field":"distance","gte":null}`, "must be a finite number"},
		{"overflowing threshold", "game", "5", `{"datasource":"feed","field":"distance","lte":1e400}`, "invalid lte"},
		{"numeric operator on enum", "game", "5", `{"datasource":"feed","field":"phase","lte":10}`, "requires a numeric field"},
		{"equals on numeric field", "game", "5", `{"datasource":"feed","field":"distance","equals":"10"}`, "requires lte or gte"},
		{"multiple operators", "game", "5", `{"datasource":"feed","field":"distance","gte":1,"lte":10}`, "exactly one"},
		{"group with an operator", "game", "5", `{"all":[` + live + `],"lte":10}`, "exactly one"},
		{"empty group", "game", "5", `{"any":[]}`, "at least one condition"},
		{"both groups", "game", "5", `{"all":[` + live + `],"any":[` + live + `]}`, "exactly one"},
	}
	boards := []plugins.BoardEntry{{Config: config.BoardConfig{ID: "game"}}}
	feeds := map[string]types.Datasource{"feed": &factDatasource{}}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var rule config.BoardOverrideConfig
			body := `{"board":"` + tc.board + `","durationSeconds":` + tc.duration + `,"when":` + tc.condition + `}`
			if err := json.Unmarshal([]byte(body), &rule); err != nil {
				t.Fatal(err)
			}
			_, err := NewBoardOverrideSchedule([]config.BoardOverrideConfig{rule}, playlistBoardConfigs(boards), boards, config.DatasourcesConfig{{Id: "feed"}}, feeds, feeds)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestOverrideConditionsReadOnceAndRequirePresentFreshFacts(t *testing.T) {
	now := time.Now()
	feed := &factDatasource{}
	unavailable := &factDatasource{}
	cfg := config.SchedulingConfig{}
	if err := json.Unmarshal([]byte(`{"board_overrides":[{
		"board":"game",
		"when":{"all":[
			{"datasource":"feed","field":"phase","equals":"live"},
			{"any":[{"datasource":"unavailable","field":"phase","equals":"live"},
			        {"datasource":"feed","field":"away","equals":false}]}
		]}
	}]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	boards := []plugins.BoardEntry{{Config: config.BoardConfig{ID: "game", DurationSeconds: intPtr(5)}}}
	loaded := map[string]types.Datasource{"feed": feed, "unavailable": unavailable}
	started := map[string]types.Datasource{"feed": feed}
	schedule, err := NewBoardOverrideSchedule(cfg.BoardOverrides, playlistBoardConfigs(boards), boards,
		config.DatasourcesConfig{{Id: "feed"}, {Id: "unavailable"}}, loaded, started)
	if err != nil {
		t.Fatal(err)
	}
	selection := newOverrideSelection(schedule)
	facts := make([]datasourceFacts, len(schedule.sources))
	feed.facts = map[string]types.SchedulingFact{"phase": {Value: "live", ValidUntil: now.Add(time.Minute)}}
	readSchedulingFacts(schedule.sources, facts)
	selection.refresh(now, facts)
	if selection.active || feed.reads.Load() != 1 || unavailable.reads.Load() != 0 {
		t.Fatalf("missing boolean matched or datasource was read incorrectly")
	}
	feed.facts["away"] = types.SchedulingFact{Value: false, ValidUntil: now.Add(time.Second)}
	readSchedulingFacts(schedule.sources, facts)
	selection.refresh(now, facts)
	if !selection.active {
		t.Fatal("explicit false did not match")
	}
	readSchedulingFacts(schedule.sources, facts)
	selection.refresh(now.Add(time.Second), facts)
	if selection.active {
		t.Fatal("fact matched at its expiry deadline")
	}
}

func TestGameOverridesAlternateAndReturnToCurrentPlaylist(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		normal := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		timed := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		sens := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		charge := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		sensFeed := &factDatasource{fakeDatasource: *newFakeDatasource()}
		chargeFeed := &factDatasource{}
		boards := []plugins.BoardEntry{
			makeEntry(normal, 0), makeEntry(timed, 0), makeEntryWithDS(sens, 30, sensFeed), makeEntry(charge, 30),
		}
		for i, id := range []string{"normal", "timed", "sens", "charge"} {
			boards[i].Config.ID = id
		}
		var cfg config.RootConfig
		if err := json.Unmarshal([]byte(`{
			"datasources":[{"id":"sens"},{"id":"charge"}],
			"scheduling":{
				"timezone":"UTC", "default_playlist":"normal",
				"playlists":[{"id":"normal","boards":[{"board":"normal"}]},
				             {"id":"timed","boards":[{"board":"timed"}],"windows":[{"start":"00:01","end":"00:03"}]}],
				"board_overrides":[
					{"board":"sens","priority":10,"when":{"datasource":"sens","field":"phase","equals":"live"}},
					{"board":"charge","priority":10,"when":{"datasource":"charge","field":"phase","equals":"live"}},
					{"board":"sens","priority":20,"when":{"all":[
						{"datasource":"sens","field":"phase","equals":"live"},
						{"datasource":"sens","field":"away","equals":true}
					]}}
				]
			}
		}`), &cfg); err != nil {
			t.Fatal(err)
		}
		feeds := map[string]types.Datasource{"sens": sensFeed, "charge": chargeFeed}
		playlists, err := NewPlaylistSchedule(cfg.Scheduling, playlistBoardConfigs(boards), boards)
		if err != nil {
			t.Fatal(err)
		}
		overrides, err := NewBoardOverrideSchedule(cfg.Scheduling.BoardOverrides, playlistBoardConfigs(boards), boards, cfg.Datasources, feeds, feeds)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go newBoardRotation(ctx, &fakeDisplay{}, nil).runWithConditions(ctx, boards, playlists, overrides)
		synctest.Wait()
		time.Sleep(100 * time.Millisecond)
		sensFeed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: start.Add(3 * time.Minute)})
		chargeFeed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: start.Add(75 * time.Second)})
		time.Sleep(1900 * time.Millisecond)
		sensFeed.changed <- struct{}{}
		synctest.Wait()
		// Charge takes the second slot. A higher-priority Sens rule interrupts it.
		time.Sleep(30500 * time.Millisecond)
		sensFeed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: start.Add(60 * time.Second)})
		time.Sleep(12700 * time.Millisecond)
		sensFeed.setFact("phase", types.SchedulingFact{Value: "intermission", ValidUntil: start.Add(3 * time.Minute)})
		time.Sleep(31 * time.Second)
		synctest.Wait()
		cancel()
		synctest.Wait()

		for _, tc := range []struct {
			board *fakeDynamicBoard
			want  []time.Duration
		}{
			{normal, []time.Duration{0}},
			{sens, []time.Duration{time.Second, 2 * time.Second, 33 * time.Second}},
			{charge, []time.Duration{31 * time.Second, 46 * time.Second}},
			{timed, []time.Duration{75 * time.Second}},
		} {
			var visited []time.Duration
			for _, slot := range tc.board.contexts {
				visited = append(visited, slot.Now.Sub(start))
			}
			if !slices.Equal(visited, tc.want) {
				t.Errorf("board visits %v, want %v", visited, tc.want)
			}
		}
		if len(sens.contexts) < 2 || sens.contexts[1].Elapsed != time.Second {
			t.Fatal("ordinary board redraw reset the current visit")
		}
	})
}

func TestBoardOverrideYieldsToOffHoursAndRechecksOnWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		hours := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:01", End: "00:02"})
		normal := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		hockey := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		boards := []plugins.BoardEntry{makeEntry(normal, 0), makeEntry(hockey, 180)}
		boards[1].Config.ID = "game"
		feed := &factDatasource{}
		feed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: start.Add(3 * time.Minute)})
		feeds := map[string]types.Datasource{"feed": feed}
		var rule config.BoardOverrideConfig
		if err := json.Unmarshal([]byte(`{"board":"game","when":{"datasource":"feed","field":"phase","equals":"live"}}`), &rule); err != nil {
			t.Fatal(err)
		}
		overrides, err := NewBoardOverrideSchedule([]config.BoardOverrideConfig{rule}, playlistBoardConfigs(boards), boards,
			config.DatasourcesConfig{{Id: "feed"}}, feeds, feeds)
		if err != nil {
			t.Fatal(err)
		}
		d := &scheduledTestDisplay{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			power := NewPowerController(hours)
			runDisplaySchedule(ctx, d, power, nil, nil, func(active context.Context) {
				newBoardRotation(active, d, power).runWithConditions(active, boards, nil, overrides)
			})
		}()
		time.Sleep(90 * time.Second)
		synctest.Wait()
		readsWhileAsleep := feed.reads.Load()
		feed.setFact("phase", types.SchedulingFact{Value: "intermission", ValidUntil: start.Add(3 * time.Minute)})
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if feed.reads.Load() != readsWhileAsleep {
			t.Error("scheduler continued reading facts during off-hours")
		}
		time.Sleep(11 * time.Second)
		cancel()
		<-done

		want := []displayEvent{
			{"render", start},
			{"sleep", start.Add(time.Minute)},
			{"wake", start.Add(2 * time.Minute)},
			{"render", start.Add(2 * time.Minute)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
		if len(normal.contexts) != 1 || !normal.contexts[0].Now.Equal(start.Add(2*time.Minute)) || len(hockey.contexts) != 1 {
			t.Fatalf("expected override before sleep and normal board on wake, got %v and %v", hockey.contexts, normal.contexts)
		}
	})
}

func TestNumericBoardOverridesUseInclusiveThresholds(t *testing.T) {
	now := time.Now()
	var cfg config.SchedulingConfig
	if err := json.Unmarshal([]byte(`{"board_overrides":[
		{"board":"flight-details","priority":5,"when":{"datasource":"feed","field":"distance","lte":20}},
		{"board":"close-flight","priority":10,"when":{"all":[
			{"datasource":"feed","field":"distance","gte":0},
			{"datasource":"feed","field":"distance","lte":5}
		]}}
	]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	boards := []plugins.BoardEntry{
		{Config: config.BoardConfig{ID: "flight-details", DurationSeconds: intPtr(5)}},
		{Config: config.BoardConfig{ID: "close-flight", DurationSeconds: intPtr(5)}},
	}
	feed := &factDatasource{}
	feeds := map[string]types.Datasource{"feed": feed}
	overrides, err := NewBoardOverrideSchedule(cfg.BoardOverrides, playlistBoardConfigs(boards), boards,
		config.DatasourcesConfig{{Id: "feed"}}, feeds, feeds)
	if err != nil {
		t.Fatal(err)
	}
	selection := newOverrideSelection(overrides)
	facts := make([]datasourceFacts, len(overrides.sources))
	for _, tc := range []struct {
		name       string
		value      any
		validUntil time.Time
		want       string
	}{
		{"below lower threshold", -0.1, now.Add(time.Second), "flight-details"},
		{"zero", float64(0), now.Add(time.Second), "close-flight"},
		{"at close threshold", float64(5), now.Add(time.Second), "close-flight"},
		{"between thresholds", 5.1, now.Add(time.Second), "flight-details"},
		{"at wide threshold", float64(20), now.Add(time.Second), "flight-details"},
		{"outside both", float64(21), now.Add(time.Second), ""},
		{"missing", nil, time.Time{}, ""},
		{"expired", float64(0), now, ""},
		{"wrong type", "4", now.Add(time.Second), ""},
		{"nan", math.NaN(), now.Add(time.Second), ""},
		{"infinite", math.Inf(-1), now.Add(time.Second), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feed.facts = nil
			if tc.value != nil {
				feed.setFact("distance", types.SchedulingFact{Value: tc.value, ValidUntil: tc.validUntil})
			}
			readSchedulingFacts(overrides.sources, facts)
			selection.refresh(now, facts)
			got := ""
			if selection.active {
				_, entry := selection.next(-1)
				got = entry.Config.ID
			}
			if got != tc.want {
				t.Errorf("selected %q, want %q", got, tc.want)
			}
		})
	}
}

func intPtr(n int) *int { return &n }
