package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoardSaveUpdatesOneRevisionAndPreservesUneditedSettings(t *testing.T) {
	const initial = `{
		"boards":[{"id":"clock","plugin":"example","boardId":"clock","config":{"number":9007199254740993},"future_board_setting":true}],
		"scheduling":{"timezone":"UTC","playlists":[{"id":"daily","boards":[{"board":"clock"}]}],"future_schedule_setting":true},
		"plugins":[{"id":"example","config":{"token":"private-value"}}],
		"future_root_setting":true
	}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	var apply func()
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, func(cfg *RootConfig) (PreparedConfig, error) {
		if len(cfg.Boards) != 2 || len(cfg.AlertBoards) != 1 || len(cfg.Scheduling.BoardOverrides) != 1 {
			t.Fatalf("partial candidate: %+v", cfg)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, cfg.Boards[0].Config); err != nil || compact.String() != `{"number":9007199254740993}` {
			t.Fatalf("plugin JSON lost precision: %s", cfg.Boards[0].Config)
		}
		return PreparedConfig{Submit: func(applied func()) { apply = applied }}, nil
	})
	view, revision, err := editor.Boards()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(view.BoardSettings)
	if err != nil {
		t.Fatal(err)
	}
	var edit BoardSettings
	if err := json.Unmarshal(encoded, &edit); err != nil {
		t.Fatal(err)
	}
	const standalone = "{\n  \"number\": 9007199254740993\n}"
	if !view.Applied || edit.Boards[0].ConfigJSON != standalone || view.PlaylistReferences["clock"][0] != "daily" {
		t.Fatalf("unexpected editor projection: %s, %+v", encoded, view)
	}
	if _, unchanged, err := editor.SaveBoards(context.Background(), revision, edit); err != nil || unchanged != revision {
		t.Fatalf("formatting the editor view alone changed the saved revision: %s, %v", unchanged, err)
	}
	edit.Boards = append(edit.Boards, BoardEdit{BoardConfig: BoardConfig{ID: "score", Plugin: "example", BoardId: "score"}})
	edit.AlertBoards = append(edit.AlertBoards, AlertBoardEdit{
		ConfigJSON:       "{\n\t\"colour\": [255, 0, 0]\n}",
		AlertBoardConfig: AlertBoardConfig{Plugin: "example", BoardID: "goal", Datasource: "events"},
	})
	edit.Overrides = append(edit.Overrides, BoardOverrideEdit{BoardOverrideConfig: BoardOverrideConfig{
		Board: "score", When: ConditionConfig{Datasource: "events", Field: "live", Equals: json.RawMessage("true")},
	}})
	before := edit.Boards[0].ConfigJSON
	edit.Boards[0].ConfigJSON = "{bad}"
	if _, _, err := editor.SaveBoards(context.Background(), revision, edit); !errors.Is(err, ErrBoardInvalid) {
		t.Fatalf("invalid JSON save returned %v", err)
	}
	edit.Boards[0].ConfigJSON = before
	if _, _, err := editor.SaveBoards(context.Background(), revision, BoardSettings{}); !errors.Is(err, ErrBoardInvalid) || !strings.Contains(err.Error(), "daily") {
		t.Fatalf("referenced removal returned %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != initial {
		t.Fatalf("rejected candidate changed the config: %s", data)
	}
	pending, savedRevision, err := editor.SaveBoards(context.Background(), revision, edit)
	if err != nil || pending.Applied || savedRevision == revision || apply == nil {
		t.Fatalf("expected a pending save: %+v, %s, %v", pending, savedRevision, err)
	}
	apply()
	saved, _, err := editor.Boards()
	if err != nil || !saved.Applied {
		t.Fatalf("expected scheduler acknowledgement: %+v, %v", saved, err)
	}
	const alertStandalone = "{\n  \"colour\": [\n    255,\n    0,\n    0\n  ]\n}"
	if saved.Boards[0].ConfigJSON != standalone || saved.AlertBoards[0].ConfigJSON != alertStandalone {
		t.Fatalf("expected standalone board JSON after saving, got %q and %q", saved.Boards[0].ConfigJSON, saved.AlertBoards[0].ConfigJSON)
	}
	if _, _, err := editor.SavePlaylists(context.Background(), revision, PlaylistSettings{}); !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("old playlist revision returned %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("\n      \"config\": {\n        \"number\": 9007199254740993\n      }")) ||
		!bytes.Contains(data, []byte("\n      \"config\": {\n        \"colour\": [\n          255,\n          0,\n          0\n        ]\n      }")) {
		t.Fatalf("saved board configs are not indented with the surrounding document: %s", data)
	}
	for _, field := range []string{"future_board_setting", "future_schedule_setting", "future_root_setting", "private-value", "9007199254740993"} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("save lost %s: %s", field, data)
		}
	}
}

func TestCancelledConfigSaveDiscardsPreparedCandidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"boards":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	discarded := false
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, func(*RootConfig) (PreparedConfig, error) {
		return PreparedConfig{Submit: func(func()) { t.Fatal("submitted canceled save") }, Discard: func() { discarded = true }}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, _, err := editor.commitEdit(ctx, []byte(`{"boards":[{"id":"test","plugin":"p","boardId":"b"}]}`), loader.revision, ErrBoardInvalid)
	if !errors.Is(err, context.Canceled) || !discarded {
		t.Fatalf("error=%v discarded=%v", err, discarded)
	}
}

func TestBoardSaveRejectsDuplicatePluginJSONWithoutChangingFile(t *testing.T) {
	initial := `{"boards":[{"id":"clock","plugin":"p","boardId":"b","config":{"valid":true}}]}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoaderWithPath(path)
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	editor := NewScheduleEditor(loader, BoardCatalog{}, nil, func(*RootConfig) (PreparedConfig, error) {
		return PreparedConfig{Submit: func(func()) { t.Fatal("submitted invalid config") }}, nil
	})
	view, revision, err := editor.Boards()
	if err != nil {
		t.Fatal(err)
	}
	view.Boards[0].ConfigJSON = `{"nested":{"x":1,"x":2}}`
	if _, _, err := editor.SaveBoards(context.Background(), revision, view.BoardSettings); !errors.Is(err, ErrBoardInvalid) {
		t.Fatalf("expected invalid edit, got %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil || string(saved) != initial {
		t.Fatalf("invalid save changed file: %s %v", saved, err)
	}
}
