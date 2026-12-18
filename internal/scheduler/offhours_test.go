package scheduler

import (
	"context"
	"errors"
	"image"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

func testOffHours(t *testing.T, timezone string, windows ...config.WeeklyWindowConfig) *PowerSchedule {
	t.Helper()
	hours, err := NewPowerSchedule(config.SchedulingConfig{Timezone: timezone}, config.PowerManagementConfig{OffHours: windows}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return hours
}

func TestOffHoursWeeklyWindows(t *testing.T) {
	hours := testOffHours(t, "America/Toronto",
		config.WeeklyWindowConfig{Days: []string{"sat"}, Start: "23:00", End: "07:00"},
		config.WeeklyWindowConfig{Days: []string{"sun"}, Start: "06:00", End: "09:00"},
		config.WeeklyWindowConfig{Start: "12:00", End: "13:00"},
	)
	for _, tc := range []struct {
		at  string
		off bool
	}{
		{"2026-11-28T22:59:59-05:00", false},
		{"2026-11-28T23:00:00-05:00", true},
		{"2026-11-29T00:00:00-05:00", true},
		{"2026-11-29T07:00:00-05:00", true},
		{"2026-11-29T09:00:00-05:00", false},
		{"2026-11-29T17:00:00Z", true},
		{"2026-11-30T00:00:00-05:00", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := hours.isOff(at); got != tc.off {
			t.Errorf("isOff(%s) = %v, want %v", tc.at, got, tc.off)
		}
	}
}

func TestOffHoursFollowsLocalClockThroughDST(t *testing.T) {
	hours := testOffHours(t, "America/Toronto",
		config.WeeklyWindowConfig{Start: "01:30", End: "01:45"},
		config.WeeklyWindowConfig{Start: "02:30", End: "03:15"},
	)
	for _, tc := range []struct {
		at  string
		off bool
	}{
		{"2026-03-08T01:59:59-05:00", false},
		{"2026-03-08T03:00:00-04:00", true},
		{"2026-03-08T03:15:00-04:00", false},
		{"2026-11-01T01:30:00-04:00", true},
		{"2026-11-01T01:00:00-05:00", false},
		{"2026-11-01T01:30:00-05:00", true},
		{"2026-11-01T01:45:00-05:00", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := hours.isOff(at); got != tc.off {
			t.Errorf("isOff(%s) = %v, want %v", tc.at, got, tc.off)
		}
	}
}

func TestOffHoursRejectsInvalidConfig(t *testing.T) {
	if _, err := NewPowerSchedule(config.SchedulingConfig{Timezone: "Nowhere/Invalid"}, config.PowerManagementConfig{}, 0); err == nil {
		t.Error("expected unknown timezone to be rejected")
	}
	for _, window := range []config.WeeklyWindowConfig{
		{Start: "7:00", End: "09:00"},
		{Start: "07:00", End: "24:00"},
		{Start: "07:00", End: "07:00"},
		{Days: []string{}, Start: "07:00", End: "09:00"},
		{Days: []string{"weekday"}, Start: "07:00", End: "09:00"},
	} {
		if _, err := NewPowerSchedule(config.SchedulingConfig{}, config.PowerManagementConfig{OffHours: []config.WeeklyWindowConfig{window}}, 0); err == nil {
			t.Errorf("expected invalid window to be rejected: %+v", window)
		}
	}
}

type scheduledTestDisplay struct {
	events      []displayEvent
	wakeFailure bool
}

type displayEvent struct {
	name string
	at   time.Time
}

func (d *scheduledTestDisplay) record(name string) {
	d.events = append(d.events, displayEvent{name, time.Now().UTC()})
}

func (d *scheduledTestDisplay) Render(image.Image) error {
	d.record("render")
	return nil
}

func (d *scheduledTestDisplay) CloseDisplay() {}

func (d *scheduledTestDisplay) Sleep() error {
	d.record("sleep")
	return nil
}

func (d *scheduledTestDisplay) Wake() error {
	if d.wakeFailure {
		d.wakeFailure = false
		d.record("wake failed")
		return errors.New("simulated wake failure")
	}
	d.record("wake")
	return nil
}

func TestRunScheduledInterruptsUnlimitedBoardAndRetriesWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		hours := testOffHours(t, "UTC", config.WeeklyWindowConfig{
			Start: start.Add(time.Minute).Format("15:04"),
			End:   start.Add(2 * time.Minute).Format("15:04"),
		})
		d := &scheduledTestDisplay{wakeFailure: true}
		board := &fakeDynamicBoard{frameDuration: 10 * time.Minute}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			RunScheduled(ctx, d, []plugins.BoardEntry{makeEntry(board, 0)}, nil, hours)
			close(done)
		}()

		retryAt := 2*time.Minute + 5*time.Second
		time.Sleep(retryAt)
		synctest.Wait()
		cancel()
		<-done
		want := []displayEvent{
			{"render", start},
			{"sleep", start.Add(time.Minute)},
			{"wake failed", start.Add(2 * time.Minute)},
			{"wake", start.Add(retryAt)},
			{"render", start.Add(retryAt)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
		if len(board.contexts) != 2 || board.contexts[1].Elapsed != 0 {
			t.Errorf("expected a fresh visit on wake, got contexts %v", board.contexts)
		}
	})
}

func TestRunScheduledStartsAsleepAndStopsOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		hours := testOffHours(t, "UTC", config.WeeklyWindowConfig{
			Start: start.Format("15:04"),
			End:   start.Add(time.Minute).Format("15:04"),
		})
		d := &scheduledTestDisplay{}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		RunScheduled(ctx, d, []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 10)}, nil, hours)
		if want := []displayEvent{{"sleep", start}}; !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}

func TestDatasourceSleepWakeLeadAndDST(t *testing.T) {
	hours := testOffHours(t, "America/Toronto",
		config.WeeklyWindowConfig{Start: "00:00", End: "07:00"},
		config.WeeklyWindowConfig{Start: "06:55", End: "07:05"},
	)
	for _, tc := range []struct {
		at     string
		asleep bool
	}{
		{"2026-11-29T06:59:59-05:00", true},
		{"2026-11-29T07:00:00-05:00", false},
		{"2026-11-29T07:05:00-05:00", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := (powerState{schedule: hours}).datasourceSleeping(at); got != tc.asleep {
			t.Errorf("%s: sleeping=%v, want %v", tc.at, got, tc.asleep)
		}
	}
	dst := testOffHours(t, "America/Toronto", config.WeeklyWindowConfig{Start: "01:30", End: "01:59"})
	at, err := time.Parse(time.RFC3339, "2026-11-01T01:58:00-04:00")
	if err != nil {
		t.Fatal(err)
	}
	if (powerState{schedule: dst}).datasourceSleeping(at) {
		t.Error("datasources should wake before off-hours end near a DST transition")
	}
	fallBack := testOffHours(t, "America/Toronto", config.WeeklyWindowConfig{Start: "01:30", End: "02:00"})
	at, err = time.Parse(time.RFC3339, "2026-11-01T01:57:00-04:00")
	if err != nil {
		t.Fatal(err)
	}
	if (powerState{schedule: fallBack}).datasourceSleeping(at) {
		t.Error("datasources should wake before the clock repeats an awake interval")
	}
	springForward := testOffHours(t, "America/Toronto", config.WeeklyWindowConfig{Start: "01:30", End: "03:02"})
	at, err = time.Parse(time.RFC3339, "2026-03-08T01:57:00-05:00")
	if err != nil {
		t.Fatal(err)
	}
	if (powerState{schedule: springForward}).datasourceSleeping(at) {
		t.Error("datasources should wake before off-hours end after the clock jumps forward")
	}
}

type powerTestDatasource struct {
	fakeDatasource
	events []displayEvent
}

func (d *powerTestDatasource) SetSleeping(sleeping bool) {
	name := "awake"
	if sleeping {
		name = "sleep"
	}
	d.events = append(d.events, displayEvent{name, time.Now().UTC()})
}

func TestDatasourcePowerStartsSleepingAndWakesBeforeDisplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		hours := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: start.Format("15:04"), End: start.Add(10 * time.Minute).Format("15:04")})
		d := &powerTestDatasource{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		StartDatasourcePower(ctx, NewPowerController(hours), map[string]types.Datasource{"test": d})
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		want := []displayEvent{{"sleep", start}, {"awake", start.Add(5 * time.Minute)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}
