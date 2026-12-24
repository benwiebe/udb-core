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
	Startup         *StartupConfig        `json:"startup,omitempty"`
	Rendering       *RenderingConfig      `json:"rendering,omitempty"`
}

// ManagementConfig controls the local management server. Enabled defaults to true.
type ManagementConfig struct {
	Enabled        *bool                `json:"enabled,omitempty"`
	Listen         string               `json:"listen,omitempty"`
	AllowedOrigins []string             `json:"allowedOrigins,omitempty"`
	BasicAuth      *ManagementBasicAuth `json:"basicAuth,omitempty"`
}

func (c ManagementConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// ManagementBasicAuth configures one operator; keep the config file private.
type ManagementBasicAuth struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
