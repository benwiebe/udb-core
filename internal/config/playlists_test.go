package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const playlistFixture = `{
  "display":{"width":64},
  "plugins":[{"id":"example","config":{"token":"private-value"}}],
  "scheduling":{
    "timezone":"UTC", "default_playlist":"regular",
    "board_overrides":[{"board":"abc","when":{"datasource":"games","field":"active","equals":true}}],
    "playlists":[{"id":"regular", "when":{"datasource":"games","field":"active","equals":true},
      "boards":[{"board":"abc","when":{"datasource":"games","field":"active","equals":false}},{"board":"xyz"}]}]
  },
  "power_management":{"off_hours":[{"start":"23:00","end":"07:00"}]},
  "other_setting":{"future":true}
}`

func testPlaylistLoader(t *testing.T) *ConfigLoader {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(playlistFixture), 0o640); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	return loader
}

func TestPlaylistSavePreservesConditionsAndAcknowledgesAfterPersisting(t *testing.T) {
	loader := testPlaylistLoader(t)
	var acknowledge func()
	editor := testScheduleEditor(loader, []PlaylistBoardOption{{ID: "abc"}, {ID: "xyz"}}, func(cfg SchedulingConfig, power PowerManagementConfig) (func(func()), error) {
		if cfg.Playlists[0].Boards[0].Board != "xyz" || cfg.Timezone != "UTC" || len(power.OffHours) != 1 {
			t.Fatalf("prepared schedule lost settings: %+v, %+v", cfg, power)
		}
		before, _ := os.ReadFile(loader.configPath)
		if string(before) != playlistFixture {
			t.Fatal("config changed before validation")
		}
		return func(done func()) { acknowledge = done }, nil
	})
	view, revision, err := editor.Playlists()
	if err != nil || !view.Applied || !view.Playlists[0].Boards[0].Conditional {
		t.Fatalf("initial view: %+v, %v", view, err)
	}
	rows := view.Playlists[0].Boards
	rows[0], rows[1] = rows[1], rows[0]
	seconds := 12
	rows[0].DurationSeconds = &seconds
	view.Playlists[0].ID = "named"
	view.DefaultPlaylist = "named"
	saved, newRevision, err := editor.SavePlaylists(context.Background(), revision, view.PlaylistSettings)
	if err != nil || saved.Applied || revision == newRevision || acknowledge == nil {
		t.Fatalf("save should wait for scheduler: %+v, revision %s, %v", saved, newRevision, err)
	}
	acknowledge()
	if applied, _, err := editor.Playlists(); err != nil || !applied.Applied {
		t.Fatalf("missing acknowledgement: %+v, %v", applied, err)
	}
	data, err := os.ReadFile(loader.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg RootConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	old := loader.GetConfig().Scheduling
	playlist := cfg.Scheduling.Playlists[0]
	if !reflect.DeepEqual(playlist.When, old.Playlists[0].When) || playlist.Boards[0].When != nil ||
		!reflect.DeepEqual(playlist.Boards[1].When, old.Playlists[0].Boards[0].When) ||
		!reflect.DeepEqual(cfg.Scheduling.BoardOverrides, old.BoardOverrides) {
		t.Fatalf("condition or override changed: %+v", cfg.Scheduling)
	}
	if !strings.Contains(string(data), "private-value") || !strings.Contains(string(data), "other_setting") || cfg.Scheduling.DefaultPlaylist != "named" {
		t.Fatalf("saved config lost a field: %s", data)
	}
	if info, err := os.Stat(loader.configPath); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("config file mode changed: %v, %v", info, err)
	}
}

func TestPlaylistSaveRefusesStaleAndRestartPendingEdits(t *testing.T) {
	loader := testPlaylistLoader(t)
	editor := testScheduleEditor(loader, nil, func(SchedulingConfig, PowerManagementConfig) (func(func()), error) {
		t.Fatal("a refused edit reached validation")
		return nil, nil
	})
	view, version, _ := editor.Playlists()
	changed := strings.Replace(playlistFixture, `"width":64`, `"width":32`, 1)
	if err := os.WriteFile(loader.configPath, []byte(changed), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := editor.SavePlaylists(context.Background(), version, view.PlaylistSettings); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("save with stale revision returned %v", err)
	}
	pending, version, err := editor.Playlists()
	if err != nil || !reflect.DeepEqual(pending.RestartFields, []string{"display"}) {
		t.Fatalf("restart-required view: %+v, %v", pending, err)
	}
	if _, _, err := editor.SavePlaylists(context.Background(), version, view.PlaylistSettings); !errors.Is(err, ErrConfigRestart) {
		t.Fatalf("save with pending restart returned %v", err)
	}
}

func TestPlaylistSaveRechecksFileAfterValidation(t *testing.T) {
	loader := testPlaylistLoader(t)
	changed := playlistFixture + "\n"
	editor := testScheduleEditor(loader, nil, func(SchedulingConfig, PowerManagementConfig) (func(func()), error) {
		if err := os.WriteFile(loader.configPath, []byte(changed), 0o640); err != nil {
			t.Fatal(err)
		}
		return func(func()) { t.Fatal("stale edit reached the scheduler") }, nil
	})
	view, version, _ := editor.Playlists()
	view.Playlists[0].Priority++
	if _, _, err := editor.SavePlaylists(context.Background(), version, view.PlaylistSettings); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("save racing an external edit returned %v", err)
	}
	if data, err := os.ReadFile(loader.configPath); err != nil || string(data) != changed {
		t.Fatalf("external edit was lost: %v", err)
	}
}

func testScheduleEditor(loader *ConfigLoader, boards []PlaylistBoardOption, prepare func(SchedulingConfig, PowerManagementConfig) (func(func()), error)) *ScheduleEditor {
	return NewScheduleEditor(loader, BoardCatalog{}, boards, func(cfg *RootConfig) (PreparedConfig, error) {
		submit, err := prepare(cfg.Scheduling, cfg.PowerManagement)
		return PreparedConfig{Boards: boards, Submit: submit}, err
	})
}

func TestPlaylistEditPreservesUnknownFieldsAcrossReordering(t *testing.T) {
	const initial = `{"boards":[{"id":"one"},{"id":"two"}],"scheduling":{"default_playlist":"p","playlists":[{"id":"p","futurePlaylist":{"keep":1},"when":{"datasource":"d","field":"f","equals":true,"futureCondition":"keep"},"boards":[{"board":"one","futureVisit":"one","when":{"datasource":"d","field":"f","equals":true,"futureNested":"keep"}},{"board":"two","futureVisit":"two"}],"windows":[{"start":"01:00","end":"02:00","futureWindow":"first"},{"start":"03:00","end":"04:00","futureWindow":"second"}]}]}}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, func(*RootConfig) (PreparedConfig, error) {
		return PreparedConfig{Submit: func(done func()) { done() }}, nil
	})
	view, revision, err := editor.Playlists()
	if err != nil {
		t.Fatal(err)
	}
	entry := &view.Playlists[0]
	entry.Boards[0], entry.Boards[1] = entry.Boards[1], entry.Boards[0]
	entry.Windows[0], entry.Windows[1] = entry.Windows[1], entry.Windows[0]
	entry.Windows[0].Start = "03:15"
	if _, _, err := editor.SavePlaylists(context.Background(), revision, view.PlaylistSettings); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Scheduling struct {
			Playlists []struct {
				FuturePlaylist map[string]int   `json:"futurePlaylist"`
				When           map[string]any   `json:"when"`
				Boards         []map[string]any `json:"boards"`
				Windows        []map[string]any `json:"windows"`
			} `json:"playlists"`
		} `json:"scheduling"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	p := root.Scheduling.Playlists[0]
	if p.FuturePlaylist["keep"] != 1 || p.When["futureCondition"] != "keep" || p.Boards[0]["futureVisit"] != "two" || p.Boards[1]["futureVisit"] != "one" || p.Boards[1]["when"].(map[string]any)["futureNested"] != "keep" || p.Windows[0]["futureWindow"] != "second" || p.Windows[1]["futureWindow"] != "first" || p.Windows[0]["start"] != "03:15" {
		t.Fatalf("unknown fields lost or mismatched: %s", data)
	}
}

func TestReorderingIdenticalWindowsMovesUnknownFields(t *testing.T) {
	initial := `{"scheduling":{"playlists":[{"id":"p","boards":[],"windows":[{"start":"01:00","end":"02:00","future":"first"},{"start":"01:00","end":"02:00","future":"second"}]}]}}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, func(*RootConfig) (PreparedConfig, error) {
		t.Fatal("semantically unchanged schedule should not be submitted")
		return PreparedConfig{}, nil
	})
	view, revision, err := editor.Playlists()
	if err != nil {
		t.Fatal(err)
	}
	windows := view.Playlists[0].Windows
	windows[0], windows[1] = windows[1], windows[0]
	if _, next, err := editor.SavePlaylists(context.Background(), revision, view.PlaylistSettings); err != nil || next == revision {
		t.Fatalf("reorder not saved: %q %v", next, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Scheduling struct {
			Playlists []struct {
				Windows []map[string]any `json:"windows"`
			} `json:"playlists"`
		} `json:"scheduling"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	got := root.Scheduling.Playlists[0].Windows
	if got[0]["future"] != "second" || got[1]["future"] != "first" {
		t.Fatalf("lost window identity: %s", data)
	}
}
