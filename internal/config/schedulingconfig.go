package config

import "encoding/json"

type SchedulingConfig struct {
	Timezone        string                `json:"timezone,omitempty"`
	DefaultPlaylist string                `json:"default_playlist,omitempty"`
	Playlists       []PlaylistConfig      `json:"playlists,omitempty"`
	BoardOverrides  []BoardOverrideConfig `json:"board_overrides,omitempty"`
}

type BoardOverrideConfig struct {
	Board           string          `json:"board"`
	Priority        int             `json:"priority,omitempty"`
	DurationSeconds *int            `json:"durationSeconds,omitempty"`
	When            ConditionConfig `json:"when"`
}

type ConditionConfig struct {
	Datasource string             `json:"datasource,omitempty"`
	Field      string             `json:"field,omitempty"`
	Equals     json.RawMessage    `json:"equals,omitempty"`
	LTE        json.RawMessage    `json:"lte,omitempty"`
	GTE        json.RawMessage    `json:"gte,omitempty"`
	All        *[]ConditionConfig `json:"all,omitempty"`
	Any        *[]ConditionConfig `json:"any,omitempty"`
}

type PlaylistConfig struct {
	ID       string                `json:"id"`
	Boards   []PlaylistBoardConfig `json:"boards"`
	Windows  []WeeklyWindowConfig  `json:"windows,omitempty"`
	Priority int                   `json:"priority,omitempty"`
	When     *ConditionConfig      `json:"when,omitempty"`
}

type PlaylistBoardConfig struct {
	Board           string           `json:"board"`
	DurationSeconds *int             `json:"durationSeconds,omitempty"`
	When            *ConditionConfig `json:"when,omitempty"`
}

type PowerManagementConfig struct {
	OffHours           []WeeklyWindowConfig     `json:"off_hours,omitempty"`
	BrightnessSchedule []BrightnessWindowConfig `json:"brightness_schedule,omitempty"`
}

type WeeklyWindowConfig struct {
	Days  []string `json:"days,omitempty"`
	Start string   `json:"start"`
	End   string   `json:"end"`
}

type BrightnessWindowConfig struct {
	WeeklyWindowConfig
	Brightness int `json:"brightness"`
}
