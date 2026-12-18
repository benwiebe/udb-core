package config

// RootConfig defines the shape of the config file.
type RootConfig struct {
	Display         DisplayConfig         `json:"display"`
	Plugins         PluginsConfig         `json:"plugins"`
	Datasources     DatasourcesConfig     `json:"datasources"`
	Boards          BoardsConfig          `json:"boards"`
	AlertBoards     []AlertBoardConfig    `json:"alert_boards,omitempty"`
	Scheduling      SchedulingConfig      `json:"scheduling"`
	PowerManagement PowerManagementConfig `json:"power_management"`
	Management      ManagementConfig      `json:"management,omitempty"`
}

// ManagementConfig controls the local management server. Enabled defaults to true.
type ManagementConfig struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Listen  string `json:"listen,omitempty"`
}

func (c ManagementConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }
