package config

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
)

var (
	ErrConfigChanged    = errors.New("config.json changed. Reload the saved configuration before editing again.")
	ErrConfigRestart    = errors.New("config.json contains changes that need a restart")
	ErrConfigUnreadable = errors.New("config.json could not be read as a valid configuration")
	ErrPlaylistInvalid  = errors.New("invalid playlist edit")
)

type PlaylistBoardOption struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	DurationSeconds int    `json:"durationSeconds"`
}

// Source is the index in the saved revision. It lets Core keep conditions with
// their playlist or visit when an operator renames or reorders it.
type PlaylistEdit struct {
	Source      *int                 `json:"source,omitempty"`
	Conditional bool                 `json:"conditional,omitempty"`
	ID          string               `json:"id"`
	Priority    int                  `json:"priority"`
	Windows     []WeeklyWindowConfig `json:"windows"`
	Boards      []PlaylistBoardEdit  `json:"boards"`
}

type PlaylistBoardEdit struct {
	Source          *int   `json:"source,omitempty"`
	Conditional     bool   `json:"conditional,omitempty"`
	Board           string `json:"board"`
	DurationSeconds *int   `json:"durationSeconds,omitempty"`
}

type PlaylistSettings struct {
	DefaultPlaylist string         `json:"defaultPlaylist"`
	Playlists       []PlaylistEdit `json:"playlists"`
}

type PlaylistView struct {
	PlaylistSettings
	ConfigEditStatus
	Boards   []PlaylistBoardOption `json:"boards"`
	Timezone string                `json:"timezone"`
}

func (editor *ScheduleEditor) Playlists() (PlaylistView, string, error) {
	editor.mu.Lock()
	defer editor.mu.Unlock()
	data, err := os.ReadFile(editor.loader.configPath)
	if err != nil {
		return PlaylistView{}, "", ErrConfigUnreadable
	}
	cfg, fields, err := parseConfig(data)
	if err != nil {
		return PlaylistView{}, "", ErrConfigUnreadable
	}
	revision := sha256.Sum256(data)
	return editor.playlistView(cfg, fields, revision), etag(revision), nil
}

func (editor *ScheduleEditor) SavePlaylists(ctx context.Context, expected string, edit PlaylistSettings) (PlaylistView, string, error) {
	editor.mu.Lock()
	defer editor.mu.Unlock()
	var empty PlaylistView
	current, fields, data, revision, err := editor.readForSave(expected)
	if err != nil {
		return empty, "", err
	}
	next, err := mergePlaylists(current.Scheduling, edit)
	if err != nil {
		return empty, "", fmt.Errorf("%w: %v", ErrPlaylistInvalid, err)
	}
	if reflect.DeepEqual(current.Scheduling, next) {
		return editor.playlistView(current, fields, revision), expected, nil
	}
	data, err = updatePlaylistDocument(data, next)
	if err != nil {
		return empty, "", err
	}
	candidate, fields, revision, warning, err := editor.commitEdit(ctx, data, revision, ErrPlaylistInvalid)
	if err != nil {
		return empty, "", err
	}
	view := editor.playlistView(candidate, fields, revision)
	view.Warning = warning
	return view, etag(revision), nil
}

func (editor *ScheduleEditor) playlistView(cfg *RootConfig, fields map[string]any, revision configRevision) PlaylistView {
	applied := editor.applied.Load()
	view := PlaylistView{
		PlaylistSettings: PlaylistSettings{DefaultPlaylist: cfg.Scheduling.DefaultPlaylist, Playlists: make([]PlaylistEdit, 0, len(cfg.Scheduling.Playlists))},
		ConfigEditStatus: editor.editStatus(fields, revision, applied),
		Boards:           applied.boards, Timezone: cfg.Scheduling.Timezone,
	}
	for i, playlist := range cfg.Scheduling.Playlists {
		entry := PlaylistEdit{
			Source: &i, ID: playlist.ID, Priority: playlist.Priority, Conditional: playlist.When != nil,
			Windows: playlist.Windows, Boards: make([]PlaylistBoardEdit, 0, len(playlist.Boards)),
		}
		for j, board := range playlist.Boards {
			entry.Boards = append(entry.Boards, PlaylistBoardEdit{Source: &j, Board: board.Board, DurationSeconds: board.DurationSeconds, Conditional: board.When != nil})
		}
		view.Playlists = append(view.Playlists, entry)
	}
	return view
}

func mergePlaylists(current SchedulingConfig, edit PlaylistSettings) (SchedulingConfig, error) {
	next := current
	next.DefaultPlaylist = edit.DefaultPlaylist
	next.Playlists = nil
	used := make(map[int]bool)
	for _, entry := range edit.Playlists {
		var original PlaylistConfig
		if index := entry.Source; index != nil {
			if !claimSource(*index, len(current.Playlists), used) {
				return SchedulingConfig{}, fmt.Errorf("playlist %q has an invalid or duplicate original entry", entry.ID)
			}
			original = current.Playlists[*index]
		}
		playlist := PlaylistConfig{ID: entry.ID, Priority: entry.Priority, Windows: entry.Windows, When: original.When}
		usedBoards := make(map[int]bool)
		for _, board := range entry.Boards {
			ref := PlaylistBoardConfig{Board: board.Board, DurationSeconds: board.DurationSeconds}
			if index := board.Source; index != nil {
				if !claimSource(*index, len(original.Boards), usedBoards) {
					return SchedulingConfig{}, fmt.Errorf("playlist %q has an invalid or duplicate original board entry", entry.ID)
				}
				ref.When = original.Boards[*index].When
			}
			playlist.Boards = append(playlist.Boards, ref)
		}
		next.Playlists = append(next.Playlists, playlist)
	}
	return next, nil
}

func claimSource(index, count int, used map[int]bool) bool {
	if index < 0 || index >= count || used[index] {
		return false
	}
	used[index] = true
	return true
}

func updatePlaylistDocument(data []byte, next SchedulingConfig) ([]byte, error) {
	var root map[string]json.RawMessage
	var sections struct{ Scheduling map[string]json.RawMessage }
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &sections); err != nil {
		return nil, err
	}
	if sections.Scheduling == nil {
		sections.Scheduling = make(map[string]json.RawMessage)
	}
	for key := range sections.Scheduling {
		if strings.EqualFold(key, "playlists") || strings.EqualFold(key, "default_playlist") {
			delete(sections.Scheduling, key)
		}
	}
	if len(next.Playlists) > 0 {
		value, err := json.Marshal(next.Playlists)
		if err != nil {
			return nil, err
		}
		sections.Scheduling["playlists"] = value
	}
	if next.DefaultPlaylist != "" {
		value, _ := json.Marshal(next.DefaultPlaylist)
		sections.Scheduling["default_playlist"] = value
	}
	value, err := json.Marshal(sections.Scheduling)
	if err != nil {
		return nil, err
	}
	for key := range root {
		if strings.EqualFold(key, "scheduling") {
			delete(root, key)
		}
	}
	root["scheduling"] = value
	out, err := json.MarshalIndent(root, "", "  ")
	return append(out, '\n'), err
}
