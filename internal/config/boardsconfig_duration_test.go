package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBoardDurationDistinguishesOmittedAndZero(t *testing.T) {
	for _, tc := range []struct {
		input    string
		want     int
		contains bool
	}{
		{`{"plugin":"p","boardId":"b"}`, 10, false},
		{`{"plugin":"p","boardId":"b","durationSeconds":0}`, 0, true},
		{`{"plugin":"p","boardId":"b","durationSeconds":23}`, 23, true},
	} {
		var board BoardConfig
		if err := json.Unmarshal([]byte(tc.input), &board); err != nil {
			t.Fatal(err)
		}
		if got := board.EffectiveDurationSeconds(); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.input, got, tc.want)
		}
		output, err := json.Marshal(board)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(output), `"durationSeconds"`) != tc.contains {
			t.Errorf("%s: round trip %s", tc.input, output)
		}
	}
}

func TestInvalidDurationsFailBeforeComponentStartup(t *testing.T) {
	for _, raw := range []string{
		`{"boards":[{"durationSeconds":-1}]}`,
		`{"alert_boards":[{"minDurationSeconds":0}]}`,
		`{"alert_boards":[{"minDurationSeconds":3,"maxDurationSeconds":2}]}`,
		`{"scheduling":{"playlists":[{"boards":[{"durationSeconds":-1}]}]}}`,
		`{"scheduling":{"board_overrides":[{"durationSeconds":0}]}}`,
	} {
		if _, _, err := parseConfig([]byte(raw)); err == nil {
			t.Errorf("accepted invalid duration: %s", raw)
		}
	}
}
