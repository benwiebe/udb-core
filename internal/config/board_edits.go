package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
)

var ErrBoardInvalid = errors.New("invalid board edit")

type BoardTypeOption struct {
	Plugin         string `json:"plugin"`
	BoardID        string `json:"boardId"`
	Name           string `json:"name"`
	DatasourceType string `json:"datasourceType"`
}

type AlertTypeOption struct {
	Plugin    string `json:"plugin"`
	BoardID   string `json:"boardId"`
	EventType string `json:"eventType,omitempty"`
}

type BoardDatasourceOption struct {
	ID         string                         `json:"id"`
	Type       string                         `json:"type"`
	AlertTypes []string                       `json:"alertTypes,omitempty"`
	Fields     map[string]BoardConditionField `json:"fields,omitempty"`
}

type BoardConditionField struct {
	Description string   `json:"description,omitempty"`
	Numeric     bool     `json:"numeric,omitempty"`
	EnumValues  []string `json:"enumValues,omitempty"`
	Unit        string   `json:"unit,omitempty"`
}

type BoardCatalog struct {
	BoardTypes  []BoardTypeOption       `json:"boardTypes"`
	AlertTypes  []AlertTypeOption       `json:"alertTypes"`
	Datasources []BoardDatasourceOption `json:"datasources"`
}

type BoardEdit struct {
	Source     *int   `json:"source,omitempty"`
	ConfigJSON string `json:"config,omitempty"`
	BoardConfig
}

type AlertBoardEdit struct {
	Source     *int   `json:"source,omitempty"`
	ConfigJSON string `json:"config,omitempty"`
	AlertBoardConfig
}

// The browser edits plugin JSON as text so JavaScript cannot round numeric values.
func (e BoardEdit) boardConfig() BoardConfig {
	cfg := e.BoardConfig
	cfg.Config = json.RawMessage(e.ConfigJSON)
	return cfg
}

func (e AlertBoardEdit) alertConfig() AlertBoardConfig {
	cfg := e.AlertBoardConfig
	cfg.Config = json.RawMessage(e.ConfigJSON)
	return cfg
}

type BoardOverrideEdit struct {
	Source *int `json:"source,omitempty"`
	BoardOverrideConfig
}

type BoardSettings struct {
	Boards      []BoardEdit         `json:"boards"`
	AlertBoards []AlertBoardEdit    `json:"alertBoards"`
	Overrides   []BoardOverrideEdit `json:"overrides"`
}

type BoardView struct {
	BoardSettings
	BoardCatalog
	ConfigEditStatus
	PlaylistReferences map[string][]string `json:"playlistReferences,omitempty"`
}

func (editor *ScheduleEditor) Boards() (BoardView, string, error) {
	editor.mu.Lock()
	defer editor.mu.Unlock()
	data, err := os.ReadFile(editor.loader.configPath)
	if err != nil {
		return BoardView{}, "", ErrConfigUnreadable
	}
	cfg, fields, err := parseConfig(data)
	if err != nil {
		return BoardView{}, "", ErrConfigUnreadable
	}
	revision := sha256.Sum256(data)
	return editor.boardView(cfg, fields, revision), etag(revision), nil
}

func (editor *ScheduleEditor) SaveBoards(ctx context.Context, expected string, edit BoardSettings) (BoardView, string, error) {
	editor.mu.Lock()
	defer editor.mu.Unlock()
	current, fields, data, revision, err := editor.readForSave(expected)
	if err != nil {
		return BoardView{}, "", err
	}
	next := *current
	next.Boards, next.AlertBoards, next.Scheduling.BoardOverrides, err = mergeBoardSettings(current, edit)
	if err != nil {
		return BoardView{}, "", fmt.Errorf("%w: %v", ErrBoardInvalid, err)
	}
	if reflect.DeepEqual(current, &next) && boardSourcesUnchanged(edit) {
		return editor.boardView(current, fields, revision), expected, nil
	}
	data, err = updateBoardDocument(data, edit)
	if err != nil {
		return BoardView{}, "", fmt.Errorf("%w: %v", ErrBoardInvalid, err)
	}
	candidate, fields, revision, warning, err := editor.commitEdit(ctx, data, revision, ErrBoardInvalid)
	if err != nil {
		return BoardView{}, "", err
	}
	view := editor.boardView(candidate, fields, revision)
	view.Warning = warning
	return view, etag(revision), nil
}

func (editor *ScheduleEditor) boardView(cfg *RootConfig, fields map[string]any, revision configRevision) BoardView {
	view := BoardView{
		BoardSettings: BoardSettings{
			Boards:      make([]BoardEdit, 0, len(cfg.Boards)),
			AlertBoards: make([]AlertBoardEdit, 0, len(cfg.AlertBoards)),
			Overrides:   make([]BoardOverrideEdit, 0, len(cfg.Scheduling.BoardOverrides)),
		},
		BoardCatalog:       editor.catalog,
		ConfigEditStatus:   editor.editStatus(fields, revision, editor.applied.Load()),
		PlaylistReferences: playlistReferences(cfg.Scheduling.Playlists),
	}
	for i, board := range cfg.Boards {
		view.Boards = append(view.Boards, BoardEdit{Source: &i, ConfigJSON: standaloneBoardJSON(board.Config), BoardConfig: board})
	}
	for i, board := range cfg.AlertBoards {
		view.AlertBoards = append(view.AlertBoards, AlertBoardEdit{Source: &i, ConfigJSON: standaloneBoardJSON(board.Config), AlertBoardConfig: board})
	}
	for i, rule := range cfg.Scheduling.BoardOverrides {
		view.Overrides = append(view.Overrides, BoardOverrideEdit{&i, rule})
	}
	return view
}

func boardSourcesUnchanged(edit BoardSettings) bool {
	for i, row := range edit.Boards {
		if row.Source == nil || *row.Source != i {
			return false
		}
	}
	for i, row := range edit.AlertBoards {
		if row.Source == nil || *row.Source != i {
			return false
		}
	}
	for i, row := range edit.Overrides {
		if row.Source == nil || *row.Source != i {
			return false
		}
	}
	return true
}

func standaloneBoardJSON(raw json.RawMessage) string {
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, bytes.TrimSpace(raw), "", "  "); err != nil {
		return string(raw)
	}
	return formatted.String()
}

func playlistReferences(playlists []PlaylistConfig) map[string][]string {
	refs := make(map[string][]string)
	for _, list := range playlists {
		seen := make(map[string]bool)
		for _, visit := range list.Boards {
			if !seen[visit.Board] {
				refs[visit.Board] = append(refs[visit.Board], list.ID)
				seen[visit.Board] = true
			}
		}
	}
	return refs
}

func mergeBoardSettings(current *RootConfig, edit BoardSettings) (BoardsConfig, []AlertBoardConfig, []BoardOverrideConfig, error) {
	boards, err := mergeBoardEntries(current.Boards, edit.Boards, "board", func(row BoardEdit) (*int, BoardConfig) {
		return row.Source, row.boardConfig()
	}, func(index *int, old BoardConfig, next *BoardConfig) error {
		if index == nil && next.ID == "" {
			return errors.New("new boards need an ID")
		}
		if index != nil && old.ID != "" && old.ID != next.ID {
			return fmt.Errorf("the ID for board %q cannot be changed", old.ID)
		}
		return mergeBoardJSON(old.Config, &next.Config)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	alerts, err := mergeBoardEntries(current.AlertBoards, edit.AlertBoards, "alert board", func(row AlertBoardEdit) (*int, AlertBoardConfig) {
		return row.Source, row.alertConfig()
	}, func(_ *int, old AlertBoardConfig, next *AlertBoardConfig) error {
		return mergeBoardJSON(old.Config, &next.Config)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	rules, err := mergeBoardEntries(current.Scheduling.BoardOverrides, edit.Overrides, "override rule", func(row BoardOverrideEdit) (*int, BoardOverrideConfig) {
		return row.Source, row.BoardOverrideConfig
	}, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(boards) == 0 && current.Boards != nil {
		boards = BoardsConfig{}
	}
	return boards, alerts, rules, checkRemovedBoards(current, boards, rules)
}

func mergeBoardEntries[Edit, Row any](current []Row, edits []Edit, label string, split func(Edit) (*int, Row), validate func(*int, Row, *Row) error) ([]Row, error) {
	used := make(map[int]bool)
	var result []Row
	for i, edit := range edits {
		index, next := split(edit)
		var old Row
		if index != nil {
			if !claimSource(*index, len(current), used) {
				return nil, fmt.Errorf("%s %d has an invalid or duplicate original entry", label, i+1)
			}
			old = current[*index]
		}
		if validate != nil {
			if err := validate(index, old, &next); err != nil {
				return nil, fmt.Errorf("%s %d: %w", label, i+1, err)
			}
		}
		result = append(result, next)
	}
	return result, nil
}

func mergeBoardJSON(old json.RawMessage, next *json.RawMessage) error {
	if len(*next) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(*next)
	if len(old) > 0 && (bytes.Equal(bytes.TrimSpace(old), trimmed) || standaloneBoardJSON(old) == string(trimmed)) {
		*next = old
		return nil
	}
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed) {
		return nil
	}
	return errors.New("plugin settings must be a JSON object")
}

func checkRemovedBoards(current *RootConfig, boards BoardsConfig, rules []BoardOverrideConfig) error {
	removed := make(map[string]bool)
	for _, board := range current.Boards {
		if board.ID != "" {
			removed[board.ID] = true
		}
	}
	for _, board := range boards {
		delete(removed, board.ID)
	}
	if len(removed) == 0 {
		return nil
	}
	refs := playlistReferences(current.Scheduling.Playlists)
	for id, lists := range refs {
		for i, name := range lists {
			lists[i] = fmt.Sprintf("playlist %q", name)
		}
		refs[id] = lists
	}
	for i, rule := range rules {
		refs[rule.Board] = append(refs[rule.Board], fmt.Sprintf("override rule %d", i+1))
	}
	var blocked []string
	for id := range removed {
		if uses := refs[id]; len(uses) > 0 {
			blocked = append(blocked, fmt.Sprintf("board %q is used by %s", id, strings.Join(uses, ", ")))
		}
	}
	if len(blocked) == 0 {
		return nil
	}
	sort.Strings(blocked)
	return errors.New(strings.Join(blocked, "; "))
}

func updateBoardDocument(data []byte, edit BoardSettings) ([]byte, error) {
	var root map[string]json.RawMessage
	var sections struct {
		Boards     []json.RawMessage `json:"boards"`
		Alerts     []json.RawMessage `json:"alert_boards"`
		Scheduling json.RawMessage   `json:"scheduling"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &sections); err != nil {
		return nil, err
	}
	boards, err := writeBoardRows(sections.Boards, edit.Boards, []string{"id", "plugin", "boardId", "durationSeconds", "config", "datasource"},
		func(row BoardEdit) (*int, any) { return row.Source, row.boardConfig() })
	if err != nil {
		return nil, err
	}
	alerts, err := writeBoardRows(sections.Alerts, edit.AlertBoards, []string{"plugin", "boardId", "datasource", "config", "minDurationSeconds", "maxDurationSeconds"},
		func(row AlertBoardEdit) (*int, any) { return row.Source, row.alertConfig() })
	if err != nil {
		return nil, err
	}
	var scheduling map[string]json.RawMessage
	var existing struct {
		Overrides []json.RawMessage `json:"board_overrides"`
	}
	if len(sections.Scheduling) != 0 {
		if err := json.Unmarshal(sections.Scheduling, &scheduling); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(sections.Scheduling, &existing); err != nil {
			return nil, err
		}
	}
	rules, err := writeBoardRows(existing.Overrides, edit.Overrides, []string{"board", "priority", "durationSeconds"},
		func(row BoardOverrideEdit) (*int, any) { return row.Source, row.BoardOverrideConfig })
	if err != nil {
		return nil, err
	}
	if len(edit.Overrides) != 0 {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(rules, &rows); err != nil {
			return nil, err
		}
		for i, rule := range edit.Overrides {
			var previous json.RawMessage
			if rule.Source != nil {
				var object map[string]json.RawMessage
				if err := json.Unmarshal(existing.Overrides[*rule.Source], &object); err != nil {
					return nil, err
				}
				previous = rawField(object, "when")
			}
			next, err := json.Marshal(rule.When)
			if err != nil {
				return nil, err
			}
			condition, err := mergeCondition(previous, next)
			if err != nil {
				return nil, fmt.Errorf("override rule %d: %w", i+1, err)
			}
			setConfigField(rows[i], "when", condition)
		}
		rules, err = json.Marshal(rows)
		if err != nil {
			return nil, err
		}
	}
	if boards == nil {
		boards = json.RawMessage("[]")
	}
	setConfigField(root, "boards", boards)
	setConfigField(root, "alert_boards", alerts)
	if scheduling != nil || rules != nil {
		if scheduling == nil {
			scheduling = make(map[string]json.RawMessage)
		}
		setConfigField(scheduling, "board_overrides", rules)
		rawScheduling, err := json.Marshal(scheduling)
		if err != nil {
			return nil, err
		}
		setConfigField(root, "scheduling", rawScheduling)
	}
	out, err := json.MarshalIndent(root, "", "  ")
	return append(out, '\n'), err
}

// writeBoardRows preserves fields this version of the editor does not model.
// The source indices have already been validated by mergeBoardSettings.
func writeBoardRows[Edit any](original []json.RawMessage, edits []Edit, keys []string, split func(Edit) (*int, any)) (json.RawMessage, error) {
	if len(edits) == 0 {
		return nil, nil
	}
	rows := make([]map[string]json.RawMessage, 0, len(edits))
	for _, edit := range edits {
		index, row := split(edit)
		var previous map[string]json.RawMessage
		if index != nil {
			if err := json.Unmarshal(original[*index], &previous); err != nil {
				return nil, err
			}
		}
		if previous == nil {
			previous = make(map[string]json.RawMessage)
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		var updated map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &updated); err != nil {
			return nil, err
		}
		for _, key := range keys {
			setConfigField(previous, key, updated[key])
		}
		rows = append(rows, previous)
	}
	return json.Marshal(rows)
}
