package scheduler

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

func playlistBoardConfigs(boards []plugins.BoardEntry) config.BoardsConfig {
	configs := make(config.BoardsConfig, 0, len(boards))
	for _, board := range boards {
		configs = append(configs, board.Config)
	}
	return configs
}

func TestPlaylistScheduleSelectsPriorityAndFallback(t *testing.T) {
	var cfg config.RootConfig
	if err := json.Unmarshal([]byte(`{
		"boards": [{"id": "clock", "durationSeconds": 10}, {"durationSeconds": 5}],
		"scheduling": {
			"timezone": "America/Toronto",
			"playlists": [
				{"id": "late", "boards": [{"board": "clock", "durationSeconds": 0}, {"board": "clock"}],
				 "windows": [{"days": ["sat"], "start": "23:00", "end": "02:00"}]},
				{"id": "early", "boards": [{"board": "clock", "durationSeconds": 20}], "priority": 10,
				 "windows": [{"days": ["sun"], "start": "01:00", "end": "03:00"}]}
			]
		}
	}`), &cfg); err != nil {
		t.Fatal(err)
	}
	clock := &fakeDynamicBoard{}
	boards := []plugins.BoardEntry{
		{Board: clock, Config: cfg.Boards[0]},
		{Board: &fakeStaticBoard{}, Config: cfg.Boards[1]},
	}
	for _, fallback := range []string{"", "early"} {
		cfg.Scheduling.DefaultPlaylist = fallback
		schedule, err := NewPlaylistSchedule(cfg.Scheduling, cfg.Boards, boards)
		if err != nil {
			t.Fatal(err)
		}
		fallbackDurations := []int{10, 5}
		if fallback == "early" {
			fallbackDurations = []int{20}
		}
		for _, tc := range []struct {
			at        string
			id        string
			durations []int
		}{
			{"2026-11-28T22:59:59-05:00", fallback, fallbackDurations},
			{"2026-11-29T04:00:00Z", "late", []int{0, 10}},
			{"2026-11-29T00:59:59-05:00", "late", []int{0, 10}},
			{"2026-11-29T01:00:00-05:00", "early", []int{20}},
			{"2026-11-29T02:00:00-05:00", "early", []int{20}},
			{"2026-11-29T03:00:00-05:00", fallback, fallbackDurations},
		} {
			at, err := time.Parse(time.RFC3339, tc.at)
			if err != nil {
				t.Fatal(err)
			}
			active := schedule.at(at)
			var durations []int
			for _, entry := range active.boards {
				durations = append(durations, entry.Config.EffectiveDurationSeconds())
			}
			if active.id != tc.id || !slices.Equal(durations, tc.durations) {
				t.Errorf("at %s got playlist %q with durations %v, want %q with %v", at, active.id, durations, tc.id, tc.durations)
			}
			if active.boards[0].Board != clock || (active.id == "late" && active.boards[1].Board != clock) {
				t.Errorf("playlist %q did not reuse the configured clock board", active.id)
			}
		}
	}
}

func TestPlaylistScheduleRejectsInvalidConfig(t *testing.T) {
	boards := []plugins.BoardEntry{{Config: config.BoardConfig{ID: "clock"}}}
	configured := append(playlistBoardConfigs(boards), config.BoardConfig{ID: "unavailable"})
	refs := []config.PlaylistBoardConfig{{Board: "clock"}}
	windows := []config.WeeklyWindowConfig{{Start: "07:00", End: "08:00"}}
	badDuration := -1
	for _, tc := range []struct {
		name      string
		fallback  string
		playlists []config.PlaylistConfig
		want      string
	}{
		{
			name: "equal priorities even with higher priority covering the same time",
			playlists: []config.PlaylistConfig{
				{ID: "higher", Boards: refs, Windows: windows, Priority: 10},
				{ID: "first", Boards: refs, Windows: windows},
				{ID: "second", Boards: refs, Windows: windows},
			},
			want: `"first" and "second" overlap at priority 0`,
		},
		{
			name: "unknown fallback", fallback: "missing",
			want: `default_playlist references unknown playlist "missing"`,
		},
		{
			name:      "unknown board",
			playlists: []config.PlaylistConfig{{ID: "morning", Boards: []config.PlaylistBoardConfig{{Board: "missing"}}}},
			want:      `references unknown board "missing"`,
		},
		{
			name:      "unavailable board",
			playlists: []config.PlaylistConfig{{ID: "morning", Boards: []config.PlaylistBoardConfig{{Board: "unavailable"}}}},
			want:      `"unavailable" that could not be initialized`,
		},
		{
			name: "empty playlist", playlists: []config.PlaylistConfig{{ID: "morning"}},
			want: "must reference at least one board",
		},
		{
			name:      "negative duration",
			playlists: []config.PlaylistConfig{{ID: "morning", Boards: []config.PlaylistBoardConfig{{Board: "clock", DurationSeconds: &badDuration}}}},
			want:      "durationSeconds must be between",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.SchedulingConfig{DefaultPlaylist: tc.fallback, Playlists: tc.playlists}
			if _, err := NewPlaylistSchedule(cfg, configured, boards); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestRunSwitchesPlaylistsAndAppliesEntryDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		fallback := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		timed := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		boards := []plugins.BoardEntry{makeEntry(fallback, 0), makeEntry(timed, 30)}
		boards[1].Config.ID = "timed"
		duration := 180
		cfg := config.SchedulingConfig{Timezone: "UTC", Playlists: []config.PlaylistConfig{{
			ID:     "timed",
			Boards: []config.PlaylistBoardConfig{{Board: "timed", DurationSeconds: &duration}},
			Windows: []config.WeeklyWindowConfig{
				{Start: "00:01", End: "00:02"},
				{Start: "00:01", End: "00:03"},
			},
		}}}
		playlists, err := NewPlaylistSchedule(cfg, playlistBoardConfigs(boards), boards)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute+time.Second)
		defer cancel()
		Run(ctx, &fakeDisplay{}, boards, playlists)

		if len(fallback.contexts) != 2 || !fallback.contexts[1].Now.Equal(start.Add(3*time.Minute)) || fallback.contexts[1].Elapsed != 0 {
			t.Errorf("expected a fresh fallback visit when the playlist ended, got %v", fallback.contexts)
		}
		if len(timed.contexts) != 1 || !timed.contexts[0].Now.Equal(start.Add(time.Minute)) || timed.contexts[0].SlotDuration != 3*time.Minute {
			t.Errorf("expected one timed visit with a three-minute slot, got %v", timed.contexts)
		}
	})
}

func TestRunScheduledWakesIntoCurrentPlaylist(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		fallback := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		timed := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		boards := []plugins.BoardEntry{makeEntry(fallback, 0), makeEntry(timed, 0)}
		boards[1].Config.ID = "timed"
		cfg := config.SchedulingConfig{Timezone: "UTC", Playlists: []config.PlaylistConfig{{
			ID:      "timed",
			Boards:  []config.PlaylistBoardConfig{{Board: "timed"}},
			Windows: []config.WeeklyWindowConfig{{Start: "00:01", End: "00:04"}},
		}}}
		playlists, err := NewPlaylistSchedule(cfg, playlistBoardConfigs(boards), boards)
		if err != nil {
			t.Fatal(err)
		}
		hours := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:01", End: "00:03"})
		display := &scheduledTestDisplay{}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute+time.Second)
		defer cancel()
		RunScheduled(ctx, display, boards, playlists, hours)

		want := []displayEvent{
			{"render", start},
			{"sleep", start.Add(time.Minute)},
			{"wake", start.Add(3 * time.Minute)},
			{"render", start.Add(3 * time.Minute)},
			{"render", start.Add(4 * time.Minute)},
		}
		if !slices.Equal(display.events, want) {
			t.Errorf("got %v, want %v", display.events, want)
		}
		if len(timed.contexts) != 1 || !timed.contexts[0].Now.Equal(start.Add(3*time.Minute)) {
			t.Errorf("expected timed playlist to start on wake, got %v", timed.contexts)
		}
	})
}

func TestConditionalPlaylistsMatchWindowsAndFacts(t *testing.T) {
	boards := []plugins.BoardEntry{{Config: config.BoardConfig{ID: "board"}}}
	feed := &factDatasource{}
	feeds := map[string]types.Datasource{"feed": feed}
	var cfg config.RootConfig
	if err := json.Unmarshal([]byte(`{
		"datasources":[{"id":"feed"}],
		"scheduling":{
			"timezone":"UTC","default_playlist":"fallback",
			"playlists":[
				{"id":"timed-live","priority":20,"windows":[{"start":"09:00","end":"11:00"}],
				 "when":{"datasource":"feed","field":"phase","equals":"live"},
				 "boards":[{"board":"board","when":{"datasource":"feed","field":"away","equals":true}}]},
				{"id":"live","priority":20,
				 "when":{"datasource":"feed","field":"phase","equals":"live"},"boards":[{"board":"board"}]},
				{"id":"morning","priority":10,"windows":[{"start":"08:00","end":"12:00"}],"boards":[{"board":"board"}]},
				{"id":"fallback","boards":[{"board":"board"}]}
			]
		}
	}`), &cfg); err != nil {
		t.Fatal(err)
	}
	schedule, _, err := NewSchedules(cfg.Scheduling, playlistBoardConfigs(boards), boards, cfg.Datasources, feeds, feeds)
	if err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		hour       int
		live, away bool
		want       string
	}{
		{10, true, true, "timed-live"},
		{10, true, false, "live"},
		{11, true, true, "live"},
		{10, false, true, "morning"},
		{12, false, true, "fallback"},
	} {
		now := date.Add(time.Duration(tc.hour) * time.Hour)
		liveUntil := now
		if tc.live {
			liveUntil = now.Add(time.Minute)
		}
		feed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: liveUntil})
		feed.setFact("away", types.SchedulingFact{Value: tc.away, ValidUntil: now.Add(time.Minute)})
		facts := make([]datasourceFacts, len(schedule.sources))
		readSchedulingFacts(schedule.sources, facts)
		if got := schedule.choose(now, facts).id; got != tc.want {
			t.Errorf("at %s with live %t and away %t selected %q, want %q", now, tc.live, tc.away, got, tc.want)
		}
	}
}

func TestPlaylistEntryChangesDoNotRestartOtherVisits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		clock := &fakeDynamicBoard{frameDuration: time.Minute}
		gated := &fakeDynamicBoard{frameDuration: time.Minute}
		next := &fakeDynamicBoard{frameDuration: time.Minute}
		boards := []plugins.BoardEntry{makeEntry(clock, 4), makeEntry(gated, 0), makeEntry(next, 0)}
		for i, id := range []string{"clock", "gated", "next"} {
			boards[i].Config.ID = id
		}
		var cfg config.RootConfig
		if err := json.Unmarshal([]byte(`{
			"datasources":[{"id":"feed"}],
			"scheduling":{
				"default_playlist":"normal",
				"playlists":[{"id":"normal","boards":[
					{"board":"clock"},
					{"board":"gated","when":{"datasource":"feed","field":"phase","equals":"live"}},
					{"board":"next"}
				]}]
			}
		}`), &cfg); err != nil {
			t.Fatal(err)
		}
		feed := &factDatasource{}
		feeds := map[string]types.Datasource{"feed": feed}
		playlists, _, err := NewSchedules(cfg.Scheduling, playlistBoardConfigs(boards), boards, cfg.Datasources, feeds, feeds)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, &fakeDisplay{}, boards, playlists)
		}()
		time.Sleep(500 * time.Millisecond)
		feed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: start.Add(5 * time.Second)})
		time.Sleep(5 * time.Second)
		cancel()
		<-done
		for _, tc := range []struct {
			board *fakeDynamicBoard
			at    time.Duration
		}{{clock, 0}, {gated, 4 * time.Second}, {next, 5 * time.Second}} {
			want := start.Add(tc.at)
			if len(tc.board.contexts) != 1 || !tc.board.contexts[0].Now.Equal(want) {
				t.Errorf("got visits %+v, want one at %v", tc.board.contexts, want)
			}
		}
	})
}

type playlistTestDisplay struct {
	scheduledTestDisplay
	frames []image.Image
}

func (d *playlistTestDisplay) Render(frame image.Image) error {
	d.frames = append(d.frames, frame)
	return nil
}

func TestConditionalFallbackBlanksAndSharesFactsWithOverrides(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		normal := &fakeDynamicBoard{frameDuration: time.Minute}
		priority := &fakeDynamicBoard{frameDuration: time.Minute}
		boards := []plugins.BoardEntry{makeEntry(normal, 0), makeEntry(priority, 5)}
		boards[0].Config.ID, boards[1].Config.ID = "normal", "priority"
		var cfg config.RootConfig
		if err := json.Unmarshal([]byte(`{
			"datasources":[{"id":"feed"}],
			"scheduling":{
				"default_playlist":"filtered",
				"playlists":[{"id":"filtered","boards":[
					{"board":"normal","when":{"datasource":"feed","field":"phase","equals":"live"}}
				]}],
				"board_overrides":[{"board":"priority","when":{"datasource":"feed","field":"away","equals":true}}]
			}
		}`), &cfg); err != nil {
			t.Fatal(err)
		}
		feed := &factDatasource{}
		feeds := map[string]types.Datasource{"feed": feed}
		display := &playlistTestDisplay{}
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- RunWithSplash(ctx, display, nil, func(bool, bool) image.Image { return splash }, nil, nil,
				func(plugins.StartupErrorReporter) (StartupRotation, error) {
					playlists, overrides, err := NewSchedules(cfg.Scheduling, playlistBoardConfigs(boards), boards, cfg.Datasources, feeds, feeds)
					return StartupRotation{Boards: boards, Plan: RotationPlan{playlists: playlists, overrides: overrides}}, err
				})
		}()
		synctest.Wait()
		time.Sleep(500 * time.Millisecond)
		feed.setFact("phase", types.SchedulingFact{Value: "live", ValidUntil: start.Add(4 * time.Second)})
		time.Sleep(time.Second)
		feed.setFact("away", types.SchedulingFact{Value: true, ValidUntil: start.Add(3 * time.Second)})
		time.Sleep(3 * time.Second)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if reads := feed.reads.Load(); reads != 5 {
			t.Errorf("shared datasource was read %d times, want once at startup and once per second", reads)
		}
		if len(display.frames) != 6 {
			t.Fatalf("expected splash, blank, playlist, override, playlist, blank, got %d frames", len(display.frames))
		}
		for _, i := range []int{1, 5} {
			blank := display.frames[i]
			if blank.Bounds() != splash.Bounds() || blank.At(0, 0) != (color.Gray{}) {
				t.Errorf("frame %d is not a full-size black frame", i)
			}
		}
		if len(normal.contexts) != 2 || len(priority.contexts) != 1 || !priority.contexts[0].Now.Equal(start.Add(2*time.Second)) {
			t.Errorf("unexpected playlist and override visits: %+v, %+v", normal.contexts, priority.contexts)
		}
	})
}

func TestStartupPlaylistSkipsUnavailableBoardsAndKeepsEntryConditionsAligned(t *testing.T) {
	var cfg config.RootConfig
	if err := json.Unmarshal([]byte(`{"boards":[{"id":"missing"},{"id":"ready"}],"datasources":[{"id":"feed"}],"scheduling":{"playlists":[{"id":"normal","boards":[{"board":"missing"},{"board":"ready","when":{"datasource":"feed","field":"away","equals":true}}]}]}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	feed := &factDatasource{}
	sources := map[string]types.Datasource{"feed": feed}
	board := plugins.BoardEntry{Board: &fakeStaticBoard{}, Config: cfg.Boards[1]}
	compiler := NewRuntimeScheduleCompiler(cfg.Datasources, sources, sources)
	plan, err := compiler.CompileRotation(cfg.Scheduling, cfg.Boards, []plugins.BoardEntry{board}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	playlist := plan.playlists.byID["normal"]
	if len(playlist.boards) != 1 || playlist.boards[0].Config.ID != "ready" || len(playlist.entryConditions) != 1 || playlist.entryConditions[0] == nil {
		t.Fatal("remaining playlist entry lost its condition")
	}
	if _, err := compiler.CompileRotation(cfg.Scheduling, cfg.Boards, []plugins.BoardEntry{board}, nil, true); err == nil {
		t.Fatal("live edit accepted an unavailable referenced board")
	}
}
