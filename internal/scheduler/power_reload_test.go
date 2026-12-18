package scheduler

import (
	"context"
	"image"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

func TestReloadBrightnessPreservesCurrentVisit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		scheduling := config.SchedulingConfig{Timezone: "UTC"}
		base, err := NewPowerSchedule(scheduling, config.PowerManagementConfig{}, 50)
		if err != nil {
			t.Fatal(err)
		}
		dimmed, err := NewPowerSchedule(scheduling, config.PowerManagementConfig{
			BrightnessSchedule: []config.BrightnessWindowConfig{{
				WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "00:00", End: "00:01"},
				Brightness:         15,
			}},
		}, 50)
		if err != nil {
			t.Fatal(err)
		}
		splash := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{splash: "splash", blankImg: "board"}}
		board := &fakeDynamicBoard{frameDuration: 10 * time.Second}
		rotation := RotationPlan{config: scheduling}
		updates := NewScheduleUpdates()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- RunWithSplash(ctx, d, NewPowerController(base), func(bool, bool) image.Image { return splash }, nil, updates,
				func(plugins.StartupErrorReporter) (StartupRotation, error) {
					return StartupRotation{Boards: []plugins.BoardEntry{makeEntry(board, 0)}, Plan: rotation}, nil
				})
		}()
		time.Sleep(2 * time.Second)
		updates.Submit(SchedulePlan{Rotation: rotation, Power: dimmed}, nil)
		time.Sleep(2 * time.Second)
		updates.Submit(SchedulePlan{Rotation: rotation, Power: base}, nil)
		time.Sleep(7 * time.Second)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		want := []displayEvent{
			{"splash", start}, {"board", start}, {"brightness 15", start.Add(2 * time.Second)}, {"board", start.Add(2 * time.Second)},
			{"brightness 50", start.Add(4 * time.Second)}, {"board", start.Add(4 * time.Second)}, {"board", start.Add(10 * time.Second)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("frames %v, want %v", d.events, want)
		}
		if len(board.contexts) != 2 || board.contexts[1].Elapsed != 10*time.Second {
			t.Fatalf("brightness reload changed the board visit: %v", board.contexts)
		}
	})
}

func TestReloadAddsOffHoursAndWakesWhenRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		scheduling := config.SchedulingConfig{Timezone: "UTC"}
		base, err := NewPowerSchedule(scheduling, config.PowerManagementConfig{}, 50)
		if err != nil {
			t.Fatal(err)
		}
		offHours := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:00", End: "00:10"})
		power := NewPowerController(base)
		rotation := RotationPlan{config: scheduling}
		updates := NewScheduleUpdates()
		splash := image.NewGray(image.Rect(0, 0, 1, 1))
		d := &alertTestDisplay{labels: map[image.Image]string{splash: "splash", blankImg: "board"}}
		source := &powerTestDatasource{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		StartDatasourcePower(ctx, power, map[string]types.Datasource{"feed": source})
		done := make(chan error, 1)
		go func() {
			done <- RunWithSplash(ctx, d, power, func(bool, bool) image.Image { return splash }, nil, updates,
				func(plugins.StartupErrorReporter) (StartupRotation, error) {
					boards := []plugins.BoardEntry{makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0)}
					return StartupRotation{Boards: boards, Plan: rotation}, nil
				})
		}()
		time.Sleep(time.Second)
		updates.Submit(SchedulePlan{Rotation: rotation, Power: offHours}, nil)
		time.Sleep(time.Second)
		updates.Submit(SchedulePlan{Rotation: rotation, Power: base}, nil)
		time.Sleep(time.Second)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		want := []displayEvent{{"splash", start}, {"board", start}, {"sleep", start.Add(time.Second)},
			{"wake", start.Add(2 * time.Second)}, {"board", start.Add(2 * time.Second)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("display events %v, want %v", d.events, want)
		}
		want = []displayEvent{{"sleep", start.Add(time.Second)}, {"awake", start.Add(2 * time.Second)}}
		if !slices.Equal(source.events, want) {
			t.Fatalf("datasource events %v, want %v", source.events, want)
		}
	})
}

func TestTemporaryWakeResumesScheduleAtNextBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule := testOffHours(t, "UTC",
			config.WeeklyWindowConfig{Start: "00:00", End: "00:10"},
			config.WeeklyWindowConfig{Start: "00:11", End: "00:20"},
		)
		power := NewPowerController(schedule)
		d := &scheduledTestDisplay{}
		source := &powerTestDatasource{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		StartDatasourcePower(ctx, power, map[string]types.Datasource{"feed": source})
		done := make(chan struct{})
		go func() {
			defer close(done)
			runDisplaySchedule(ctx, d, power, nil, nil, func(active context.Context) {
				runRotation(active, d, []plugins.BoardEntry{makeEntry(&fakeDynamicBoard{frameDuration: time.Hour}, 0)}, nil, power)
			})
		}()
		time.Sleep(time.Minute)
		until, err := power.SetOverride(ForceAwake, 30*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if want := start.Add(10 * time.Minute); !until.Equal(want) {
			t.Fatalf("override expires at %v, want %v", until, want)
		}
		time.Sleep(11 * time.Minute)
		cancel()
		<-done
		synctest.Wait()
		want := []displayEvent{{"sleep", start}, {"wake", start.Add(time.Minute)}, {"render", start.Add(time.Minute)}, {"sleep", start.Add(11 * time.Minute)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("display events %v, want %v", d.events, want)
		}
		want = []displayEvent{{"sleep", start}, {"awake", start.Add(time.Minute)}, {"sleep", start.Add(11 * time.Minute)}}
		if !slices.Equal(source.events, want) {
			t.Fatalf("datasource events %v, want %v", source.events, want)
		}
	})
}

func TestTimedSleepOverrideWithoutScheduleKeepsWakeLead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		power := NewPowerController(nil)
		if _, err := power.SetOverride(ForceAsleep, 0); err == nil {
			t.Fatal("override without a schedule or duration was accepted")
		}
		if _, err := power.SetOverride(ForceAsleep, 10*time.Minute+time.Second); err != nil {
			t.Fatal(err)
		}
		source := &powerTestDatasource{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		StartDatasourcePower(ctx, power, map[string]types.Datasource{"feed": source})
		time.Sleep(10*time.Minute + time.Second)
		if power.isOff(time.Now()) {
			t.Error("manual sleep lasted beyond its deadline")
		}
		cancel()
		synctest.Wait()
		want := []displayEvent{{"sleep", start}, {"awake", start.Add(5*time.Minute + time.Second)}}
		if !slices.Equal(source.events, want) {
			t.Fatalf("datasource events %v, want %v", source.events, want)
		}
	})
}

func TestPowerOverrideTracksOffHoursEditsAndIgnoresBrightnessEdits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		window := config.WeeklyWindowConfig{Start: "00:00", End: "00:10"}
		power := NewPowerController(testOffHours(t, "UTC", window))
		until, err := power.SetOverride(ForceAwake, 0)
		if err != nil || !until.Equal(time.Now().Add(10*time.Minute)) {
			t.Fatalf("override expiry %v, err %v", until, err)
		}
		powerConfig := config.PowerManagementConfig{
			OffHours:           []config.WeeklyWindowConfig{window},
			BrightnessSchedule: []config.BrightnessWindowConfig{{WeeklyWindowConfig: window, Brightness: 15}},
		}
		changed, err := NewPowerSchedule(config.SchedulingConfig{Timezone: "UTC"}, powerConfig, 50)
		if err != nil {
			t.Fatal(err)
		}
		power.setSchedule(changed)
		state, _ := power.snapshot()
		if state.isOff(time.Now()) || !state.until.Equal(until) || state.schedule.brightnessAt(time.Now()) != 15 {
			t.Fatalf("brightness reload changed the wake override: %+v", state)
		}
		window.End = "00:11"
		power.setSchedule(testOffHours(t, "UTC", window))
		if !power.isOff(time.Now()) {
			t.Error("off-hours edit failed to clear the wake override")
		}
	})
}

func TestNextPowerTransitionAtRepeatedHour(t *testing.T) {
	schedule := testOffHours(t, "America/Toronto", config.WeeklyWindowConfig{Start: "01:30", End: "02:00"})
	now := time.Date(2026, 11, 1, 5, 58, 0, 0, time.UTC)
	if got, want := schedule.nextTransition(now, time.Time{}), now.Add(2*time.Minute); !got.Equal(want) {
		t.Fatalf("next transition = %v, want %v", got, want)
	}
}
