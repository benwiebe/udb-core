package config

import (
	"fmt"
	"math"
	"time"
)

// StartupConfig controls startup deadlines in seconds. Omitted values use the
// defaults; explicitly configured values must be positive.
type StartupConfig struct {
	TimeoutSeconds           *int `json:"timeoutSeconds,omitempty"`
	DatasourceTimeoutSeconds *int `json:"datasourceTimeoutSeconds,omitempty"`
}

func startupDuration(value *int, fallback time.Duration, path string) (time.Duration, error) {
	if value == nil {
		return fallback, nil
	}
	if *value <= 0 || int64(*value) > math.MaxInt64/int64(time.Second) {
		return 0, fmt.Errorf("%s must be positive and fit in a duration", path)
	}
	return time.Duration(*value) * time.Second, nil
}

func (c *RootConfig) StartupDurations() (global, datasource time.Duration, err error) {
	global, datasource = 30*time.Second, 10*time.Second
	if c.Startup != nil {
		if global, err = startupDuration(c.Startup.TimeoutSeconds, global, "startup.timeoutSeconds"); err != nil {
			return
		}
		if datasource, err = startupDuration(c.Startup.DatasourceTimeoutSeconds, datasource, "startup.datasourceTimeoutSeconds"); err != nil {
			return
		}
	}
	return
}

func (c DatasourceConfig) StartupTimeout(fallback time.Duration) (time.Duration, error) {
	return startupDuration(c.StartupTimeoutSeconds, fallback, "datasource.startupTimeoutSeconds")
}

func (c *RootConfig) ValidateStartup() error {
	_, fallback, err := c.StartupDurations()
	if err != nil {
		return err
	}
	for i, source := range c.Datasources {
		if _, err := source.StartupTimeout(fallback); err != nil {
			return fmt.Errorf("datasources[%d]: %w", i, err)
		}
	}
	return nil
}
