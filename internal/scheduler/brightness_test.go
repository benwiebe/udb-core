package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
)

func TestBrightnessScheduleUsesSharedTimezoneAndLowestMatchingLevel(t *testing.T) {
	var cfg config.RootConfig
	err := json.Unmarshal([]byte(`{
		"display": {"brightness": 50},
		"scheduling": {"timezone": "America/Toronto"},
		"power_management": {"brightness_schedule": [
			{"start": "20:00", "end": "06:00", "brightness": 25},
			{"days": ["mon"], "start": "22:00", "end": "05:00", "brightness": 15},
			{"days": ["mon"], "start": "12:00", "end": "13:00", "brightness": 70}
		]}
	}`), &cfg)
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := NewPowerSchedule(cfg.Scheduling, cfg.PowerManagement, cfg.Display.Brightness)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at   string
		want int
	}{
		{"2026-11-30T17:00:00Z", 70}, // Monday at noon in Toronto
		{"2026-11-30T18:00:00Z", 50},
		{"2026-12-01T01:00:00Z", 25},
		{"2026-12-01T03:00:00Z", 15},
		{"2026-12-01T10:00:00Z", 25}, // Tuesday at the end of Monday's dimmer window
		{"2026-12-01T11:00:00Z", 50},
		{"2026-12-02T03:00:00Z", 25},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := schedule.brightnessAt(at); got != tc.want {
			t.Errorf("brightnessAt(%s) = %d, want %d", tc.at, got, tc.want)
		}
	}
}

func TestBrightnessScheduleRejectsOutOfRangeLevels(t *testing.T) {
	for _, value := range []int{-1, 0, 101} {
		power := config.PowerManagementConfig{BrightnessSchedule: []config.BrightnessWindowConfig{{
			WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "19:00", End: "23:00"},
			Brightness:         value,
		}}}
		_, err := NewPowerSchedule(config.SchedulingConfig{}, power, 50)
		if err == nil || !strings.Contains(err.Error(), "power_management.brightness_schedule[0]") {
			t.Errorf("brightness %d: got error %v, want a brightness schedule error", value, err)
		}
	}
}

type brightnessTestDisplay struct{ scheduledTestDisplay }

func (d *brightnessTestDisplay) SetBrightness(level int) {
	d.record(fmt.Sprintf("brightness %d", level))
}

func TestBrightnessScheduleRedrawsWithoutChangingFrameTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule, err := NewPowerSchedule(config.SchedulingConfig{Timezone: "UTC"}, config.PowerManagementConfig{
			BrightnessSchedule: []config.BrightnessWindowConfig{{
				WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "00:01", End: "00:02"},
				Brightness:         15,
			}},
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		const nextFrame = 140 * time.Second
		d := &brightnessTestDisplay{}
		board := &fakeDynamicBoard{frameDuration: nextFrame}
		ctx, cancel := context.WithTimeout(context.Background(), nextFrame+time.Second)
		defer cancel()
		RunScheduled(ctx, d, []plugins.BoardEntry{makeEntry(board, 0)}, nil, schedule)

		want := []displayEvent{
			{"brightness 100", start}, {"render", start},
			{"brightness 15", start.Add(time.Minute)}, {"render", start.Add(time.Minute)},
			{"brightness 100", start.Add(2 * time.Minute)}, {"render", start.Add(2 * time.Minute)},
			{"render", start.Add(nextFrame)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
		if len(board.contexts) != 2 || board.contexts[1].Elapsed != nextFrame {
			t.Errorf("brightness changes affected the board's render context: %v", board.contexts)
		}
	})
}

func TestBrightnessScheduleAppliesCurrentLevelOnWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule, err := NewPowerSchedule(config.SchedulingConfig{Timezone: "UTC"}, config.PowerManagementConfig{
			OffHours: []config.WeeklyWindowConfig{{Start: "00:01", End: "00:03"}},
			BrightnessSchedule: []config.BrightnessWindowConfig{
				{WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "00:01", End: "00:02"}, Brightness: 20},
				{WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "00:02", End: "00:04"}, Brightness: 15},
			},
		}, 50)
		if err != nil {
			t.Fatal(err)
		}
		d := &brightnessTestDisplay{}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute+time.Second)
		defer cancel()
		RunScheduled(ctx, d, []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil, schedule)

		want := []displayEvent{
			{"brightness 50", start}, {"render", start},
			{"sleep", start.Add(time.Minute)},
			{"wake", start.Add(3 * time.Minute)},
			{"brightness 15", start.Add(3 * time.Minute)}, {"render", start.Add(3 * time.Minute)},
			{"brightness 50", start.Add(4 * time.Minute)}, {"render", start.Add(4 * time.Minute)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}
