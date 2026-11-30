package config

type SchedulingConfig struct {
	Timezone string `json:"timezone,omitempty"`
}

type PowerManagementConfig struct {
	OffHours []WeeklyWindowConfig `json:"off_hours,omitempty"`
}

type WeeklyWindowConfig struct {
	Days  []string `json:"days,omitempty"`
	Start string   `json:"start"`
	End   string   `json:"end"`
}
