package config

import "encoding/json"

// BoardsConfig defines the board instances and their fallback rotation order.
type BoardsConfig = []BoardConfig

// BoardConfig defines the configuration for a single board. The plugin ID and board ID
// are required to identify the exact board to display.
//
// ID is an optional user-defined identifier for playlist references.
//
// Plugin represents the ID of the plugin containing the desired board.
//
// BoardId represents the ID of the board within the plugin.
//
// DurationSeconds is the default visit length in seconds. Omission defaults to ten
// seconds; zero holds the board indefinitely.
//
// Config is a JSON object containing the configuration for the board. This varies
// depending on the type of board.
//
// Datasource is the user-defined ID of a datasource from the top-level datasources config.
// If omitted, UDB requires exactly one compatible configured datasource. An
// unknown datasource type makes automatic selection unavailable.
type BoardConfig struct {
	ID              string          `json:"id,omitempty"`
	Plugin          string          `json:"plugin"`
	BoardId         string          `json:"boardId"`
	DurationSeconds *int            `json:"durationSeconds,omitempty"`
	Config          json.RawMessage `json:"config,omitempty"`
	Datasource      string          `json:"datasource,omitempty"`
}

// EffectiveDurationSeconds returns the configured visit length or the default.
func (b BoardConfig) EffectiveDurationSeconds() int {
	if b.DurationSeconds == nil {
		return 10
	}
	return *b.DurationSeconds
}
