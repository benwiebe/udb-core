package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
)

const defaultConfigPath = "./config.json"

type ConfigLoader struct {
	configPath string
	config     *RootConfig
	revision   [sha256.Size]byte
	fields     map[string]any
}

func NewConfigLoaderWithPath(pathOverride string) *ConfigLoader {
	return &ConfigLoader{
		configPath: pathOverride,
	}
}

func NewDefaultConfigLoader() *ConfigLoader {
	return NewConfigLoaderWithPath(defaultConfigPath)
}

func (loader *ConfigLoader) Load() error {
	path, err := filepath.Abs(loader.configPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	cfg, fields, err := parseConfig(data)
	if err != nil {
		return err
	}
	for _, field := range unknownConfigFields(fields) {
		slog.Warn("unknown configuration field ignored", "field", field)
	}
	loader.configPath, loader.config, loader.fields = path, cfg, fields
	loader.revision = sha256.Sum256(data)
	return nil
}

func parseConfig(data []byte) (*RootConfig, map[string]any, error) {
	warnings, err := validateConfigJSON(data)
	if err != nil {
		return nil, nil, err
	}
	var cfg *RootConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, nil, err
	}
	if cfg == nil {
		return nil, nil, errors.New("config must be a JSON object")
	}
	if err := cfg.ValidateDurations(); err != nil {
		return nil, nil, err
	}
	if err := cfg.Management.Validate(); err != nil {
		return nil, nil, err
	}
	if err := cfg.ValidateStartup(); err != nil {
		return nil, nil, err
	}
	if err := cfg.ValidateRendering(); err != nil {
		return nil, nil, err
	}
	// Compare recognized fields as JSON values, including raw plugin settings.
	// Object key order and formatting do not change the saved configuration.
	normalized, err := json.Marshal(cfg)
	if err != nil {
		return nil, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(normalized))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil, nil, err
	}
	fields[unknownFieldsKey] = warnings
	return cfg, fields, nil
}

// GetConfig returns the loaded configuration
func (loader *ConfigLoader) GetConfig() *RootConfig {
	return loader.config
}
