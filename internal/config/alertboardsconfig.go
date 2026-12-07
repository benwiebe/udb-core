package config

import "encoding/json"

// AlertBoardConfig binds an alert board to a configured datasource instance.
type AlertBoardConfig struct {
	Plugin             string          `json:"plugin"`
	BoardID            string          `json:"boardId"`
	Datasource         string          `json:"datasource"`
	Config             json.RawMessage `json:"config,omitempty"`
	MinDurationSeconds *int            `json:"minDurationSeconds,omitempty"`
	MaxDurationSeconds *int            `json:"maxDurationSeconds,omitempty"`
}
