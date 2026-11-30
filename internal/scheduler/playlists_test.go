package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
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
				durations = append(durations, entry.Config.DurationSeconds)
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
