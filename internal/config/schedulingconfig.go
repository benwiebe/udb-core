package config

type SchedulingConfig struct {
	Timezone string `json:"timezone,omitempty"`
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
