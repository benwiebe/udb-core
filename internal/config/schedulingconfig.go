package config

type SchedulingConfig struct {
	Timezone        string           `json:"timezone,omitempty"`
	DefaultPlaylist string           `json:"default_playlist,omitempty"`
	Playlists       []PlaylistConfig `json:"playlists,omitempty"`
}

type PlaylistConfig struct {
	ID       string                `json:"id"`
	Boards   []PlaylistBoardConfig `json:"boards"`
	Windows  []WeeklyWindowConfig  `json:"windows,omitempty"`
	Priority int                   `json:"priority,omitempty"`
}

type PlaylistBoardConfig struct {
	Board           string `json:"board"`
	DurationSeconds *int   `json:"durationSeconds,omitempty"`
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
