package config

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

var (
	ErrConfigChanged    = errors.New("config.json changed. Reload the saved playlists before editing again.")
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
	Boards        []PlaylistBoardOption `json:"boards"`
	Timezone      string                `json:"timezone"`
	Applied       bool                  `json:"applied"`
	ReloadError   string                `json:"reloadError,omitempty"`
	RestartFields []string              `json:"restartFields,omitempty"`
	Warning       string                `json:"warning,omitempty"`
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
	path := editor.loader.configPath
	data, err := os.ReadFile(path)
	if err != nil {
		return empty, "", ErrConfigUnreadable
	}
	revision := sha256.Sum256(data)
	if expected != etag(revision) {
		return empty, "", ErrConfigChanged
	}
	current, fields, err := parseConfig(data)
	if err != nil {
		return empty, "", ErrConfigUnreadable
	}
	if restart := editor.loader.restartFields(fields); len(restart) > 0 {
		return empty, "", fmt.Errorf("%w (%s)", ErrConfigRestart, strings.Join(restart, ", "))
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
	candidate, fields, err := parseConfig(data)
	if err != nil {
		return empty, "", err
	}
	enqueue, err := editor.prepare(candidate.Scheduling, candidate.PowerManagement)
	if err != nil {
		return empty, "", fmt.Errorf("%w: %v", ErrPlaylistInvalid, err)
	}
	durability, err := replaceConfig(ctx, path, data, revision)
	if err != nil {
		return empty, "", err
	}
	revision = sha256.Sum256(data)
	editor.submit(revision, settingsFrom(fields), enqueue)
	view := editor.playlistView(candidate, fields, revision)
	if durability != nil {
		slog.Warn("config directory sync failed after saving playlists", "err", durability)
		view.Warning = "Playlists saved, but the filesystem could not confirm the write was durable."
	}
	return view, etag(revision), nil
}

func (editor *ScheduleEditor) playlistView(cfg *RootConfig, fields map[string]any, revision configRevision) PlaylistView {
	view := PlaylistView{
		PlaylistSettings: PlaylistSettings{DefaultPlaylist: cfg.Scheduling.DefaultPlaylist, Playlists: make([]PlaylistEdit, 0, len(cfg.Scheduling.Playlists))},
		Boards:           editor.boards, Timezone: cfg.Scheduling.Timezone, RestartFields: editor.loader.restartFields(fields),
	}
	if revision == editor.observed {
		view.ReloadError = editor.rejected
	}
	view.Applied = len(view.RestartFields) == 0 && reflect.DeepEqual(settingsFrom(fields), *editor.applied.Load())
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

// replaceConfig reports directory sync failures separately because the rename
// has already committed the contents in that case.
func replaceConfig(ctx context.Context, path string, data []byte, expected configRevision) (durability error, failure error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(target)
	dir, err := os.Open(parent)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	tmp, err := os.CreateTemp(parent, ".udb-config-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return nil, err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	latest, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(latest) != expected {
		return nil, ErrConfigChanged
	}
	if destination, err := filepath.EvalSymlinks(path); err != nil || destination != target {
		return nil, ErrConfigChanged
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return nil, err
	}
	return dir.Sync(), nil
}

func etag(revision configRevision) string { return fmt.Sprintf(`"%x"`, revision) }
