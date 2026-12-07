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
}
