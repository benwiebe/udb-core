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

// PowerSchedule matches weekly display settings by local wall time.
type PowerSchedule struct {
	location          *time.Location
	offHours          *[minutesPerWeek]bool
	brightness        *[minutesPerWeek]uint8
	defaultBrightness int
}

// NewPowerSchedule validates the timezone and the weekly display settings.
func NewPowerSchedule(scheduling config.SchedulingConfig, power config.PowerManagementConfig, defaultBrightness int) (*PowerSchedule, error) {
	location, err := scheduleLocation(scheduling.Timezone)
	if err != nil {
		return nil, err
	}
	if defaultBrightness <= 0 {
		defaultBrightness = 100
	}
	schedule := &PowerSchedule{location: location, defaultBrightness: defaultBrightness}
	if len(power.OffHours) > 0 {
		schedule.offHours = new([minutesPerWeek]bool)
	}
	for i, window := range power.OffHours {
		if err := eachWindowMinute(window, func(minute int) { schedule.offHours[minute] = true }); err != nil {
			return nil, fmt.Errorf("power_management.off_hours[%d]: %w", i, err)
		}
	}
	if len(power.BrightnessSchedule) > 0 {
		schedule.brightness = new([minutesPerWeek]uint8)
	}
	for i, window := range power.BrightnessSchedule {
		if window.Brightness < 1 || window.Brightness > 100 {
			return nil, fmt.Errorf("power_management.brightness_schedule[%d]: brightness must be between 1 and 100", i)
		}
		level := uint8(window.Brightness)
		if err := eachWindowMinute(window.WeeklyWindowConfig, func(minute int) {
			current := schedule.brightness[minute]
			if current == 0 || level < current {
				schedule.brightness[minute] = level
			}
		}); err != nil {
			return nil, fmt.Errorf("power_management.brightness_schedule[%d]: %w", i, err)
		}
	}
	return schedule, nil
}

// HasOffHours reports whether the display can be closed by the schedule.
func (s *PowerSchedule) HasOffHours() bool { return s != nil && s.offHours != nil }

func eachWindowMinute(window config.WeeklyWindowConfig, visit func(int)) error {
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
			visit((day*minutesPerDay + minute) % minutesPerWeek)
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

func scheduleLocation(timezone string) (*time.Location, error) {
	if timezone == "" {
		return time.Local, nil
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("scheduling.timezone: %w", err)
	}
	return location, nil
}

func minuteOfWeek(local time.Time) int {
	return int(local.Weekday())*minutesPerDay + local.Hour()*60 + local.Minute()
}

func (s *PowerSchedule) isOff(now time.Time) bool {
	return s.HasOffHours() && s.offHours[minuteOfWeek(now.In(s.location))]
}

func (s *PowerSchedule) brightnessAt(now time.Time) int {
	if s == nil {
		return 100
	}
	if s.brightness != nil {
		if level := s.brightness[minuteOfWeek(now.In(s.location))]; level != 0 {
			return int(level)
		}
	}
	return s.defaultBrightness
}

func (s *PowerSchedule) sameOffHours(other *PowerSchedule) bool {
	if !s.HasOffHours() || !other.HasOffHours() {
		return s.HasOffHours() == other.HasOffHours()
	}
	return s.location.String() == other.location.String() && *s.offHours == *other.offHours
}

// Follow the real clock so a weekly boundary skipped by daylight saving can
// be found in the next week. Always-on and always-off schedules have no edge.
func (s *PowerSchedule) nextTransition(now, deadline time.Time) time.Time {
	if !s.HasOffHours() {
		return deadline
	}
	off := s.isOff(now)
	if !slices.Contains(s.offHours[:], !off) {
		return deadline
	}
	end := now.Add(15 * 24 * time.Hour)
	if !deadline.IsZero() && deadline.Before(end) {
		end = deadline
	}
	for now.Before(end) {
		now = now.Add(untilNextScheduleCheck(now.In(s.location)))
		if !now.After(end) && s.isOff(now) != off {
			return now
		}
	}
	return deadline
}

// Recheck at each wall-clock minute or timezone transition. A bounded wait
// also lets the schedule catch up when the system clock is corrected.
func untilNextScheduleCheck(now time.Time) time.Duration {
	next := now.Truncate(time.Second).Add(time.Duration(60-now.Second()) * time.Second)
	if _, zoneEnd := now.ZoneBounds(); zoneEnd.After(now) && zoneEnd.Before(next) {
		next = zoneEnd
	}
	return next.Sub(now)
}

func wait(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
