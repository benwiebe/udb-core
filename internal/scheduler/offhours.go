package scheduler

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
)

const minutesPerDay = 24 * 60
const minutesPerWeek = 7 * minutesPerDay

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// OffHours matches weekly windows by local wall time.
type OffHours struct {
	location *time.Location
	minutes  [minutesPerWeek]bool
}

// NewOffHours validates the shared timezone and the weekly off-hours windows.
// A nil schedule means no off-hours were configured.
func NewOffHours(scheduling config.SchedulingConfig, power config.PowerManagementConfig) (*OffHours, error) {
	location := time.Local
	if scheduling.Timezone != "" {
		var err error
		location, err = time.LoadLocation(scheduling.Timezone)
		if err != nil {
			return nil, fmt.Errorf("scheduling.timezone: %w", err)
		}
	}
	if len(power.OffHours) == 0 {
		return nil, nil
	}

	hours := &OffHours{location: location}
	for i, window := range power.OffHours {
		if err := hours.add(window); err != nil {
			return nil, fmt.Errorf("power_management.off_hours[%d]: %w", i, err)
		}
	}
	return hours, nil
}

func (h *OffHours) add(window config.WeeklyWindowConfig) error {
	start, err := parseMinute(window.Start)
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	end, err := parseMinute(window.End)
	if err != nil {
		return fmt.Errorf("end: %w", err)
	}
	if start == end {
		return fmt.Errorf("start and end must differ")
	}
	if end < start {
		end += minutesPerDay
	}

	days := window.Days
	if days == nil {
		days = weekdays
	}
	if len(days) == 0 {
		return fmt.Errorf("days must include at least one weekday when specified")
	}
	for _, name := range days {
		day := slices.Index(weekdays, name)
		if day < 0 {
			return fmt.Errorf("invalid weekday %q", name)
		}
		for minute := start; minute < end; minute++ {
			h.minutes[(day*minutesPerDay+minute)%minutesPerWeek] = true
		}
	}
	return nil
}

func parseMinute(value string) (int, error) {
	t, err := time.Parse("15:04", value)
	if err != nil || len(value) != len("15:04") {
		return 0, fmt.Errorf("expected a 24-hour HH:MM time, got %q", value)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func (h *OffHours) isOff(now time.Time) bool {
	local := now.In(h.location)
	return h.minutes[int(local.Weekday())*minutesPerDay+local.Hour()*60+local.Minute()]
}

func (h *OffHours) waitForChange(ctx context.Context, off bool) {
	for ctx.Err() == nil {
		now := time.Now().In(h.location)
		if h.isOff(now) != off {
			return
		}
		// Recheck at each wall-clock minute or timezone transition. A bounded
		// wait also lets the schedule catch up when the system clock is corrected.
		next := now.Truncate(time.Second).Add(time.Duration(60-now.Second()) * time.Second)
		if _, zoneEnd := now.ZoneBounds(); !zoneEnd.IsZero() && zoneEnd.Before(next) {
			next = zoneEnd
		}
		wait(ctx, next.Sub(now))
	}
}

func wait(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
