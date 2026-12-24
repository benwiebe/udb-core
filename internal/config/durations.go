package config

import (
	"fmt"
	"math"
	"time"
)

func (c *RootConfig) ValidateDurations() error {
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	for i, board := range c.Boards {
		v := board.EffectiveDurationSeconds()
		if v < 0 || int64(v) > maxSeconds {
			return fmt.Errorf("boards[%d].durationSeconds must be between 0 and %d", i, maxSeconds)
		}
	}
	for i, board := range c.AlertBoards {
		for _, field := range []struct {
			name  string
			value *int
		}{{"minDurationSeconds", board.MinDurationSeconds}, {"maxDurationSeconds", board.MaxDurationSeconds}} {
			if field.value != nil && (*field.value <= 0 || int64(*field.value) > maxSeconds) {
				return fmt.Errorf("alert_boards[%d].%s must be between 1 and %d", i, field.name, maxSeconds)
			}
		}
		if board.MinDurationSeconds != nil && board.MaxDurationSeconds != nil && *board.MinDurationSeconds > *board.MaxDurationSeconds {
			return fmt.Errorf("alert_boards[%d]: minDurationSeconds exceeds maxDurationSeconds", i)
		}
	}
	for i, playlist := range c.Scheduling.Playlists {
		for j, board := range playlist.Boards {
			if board.DurationSeconds != nil && (*board.DurationSeconds < 0 || int64(*board.DurationSeconds) > maxSeconds) {
				return fmt.Errorf("scheduling.playlists[%d].boards[%d].durationSeconds must be between 0 and %d", i, j, maxSeconds)
			}
		}
	}
	for i, rule := range c.Scheduling.BoardOverrides {
		if rule.DurationSeconds != nil && (*rule.DurationSeconds <= 0 || int64(*rule.DurationSeconds) > maxSeconds) {
			return fmt.Errorf("scheduling.board_overrides[%d].durationSeconds must be between 1 and %d", i, maxSeconds)
		}
	}
	return nil
}
