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
)

type startupTestDisplay struct{ brightnessTestDisplay }

func (d *startupTestDisplay) Render(frame image.Image) error {
	if frame == blankImg {
		d.record("board")
	} else {
		d.record("splash")
	}
	return nil
}

func TestRunWithSplashContinuesThroughOffHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule, err := NewPowerSchedule(config.SchedulingConfig{Timezone: "UTC"}, config.PowerManagementConfig{
			OffHours: []config.WeeklyWindowConfig{{Start: "00:01", End: "00:02"}},
			BrightnessSchedule: []config.BrightnessWindowConfig{{
				WeeklyWindowConfig: config.WeeklyWindowConfig{Start: "00:02", End: "00:03"},
				Brightness:         15,
			}},
		}, 50)
		if err != nil {
			t.Fatal(err)
		}
		d := &startupTestDisplay{}
		const loadingTime = 150 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), loadingTime+time.Second)
		defer cancel()
		RunWithSplash(ctx, d, schedule, image.NewRGBA(image.Rect(0, 0, 64, 32)), func() ([]plugins.BoardEntry, *PlaylistSchedule) {
			time.Sleep(loadingTime)
			return []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil
		})

		want := []displayEvent{
			{"brightness 50", start}, {"splash", start},
			{"sleep", start.Add(time.Minute)},
			{"wake", start.Add(2 * time.Minute)}, {"brightness 15", start.Add(2 * time.Minute)}, {"splash", start.Add(2 * time.Minute)},
			{"board", start.Add(loadingTime)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}

func TestRunWithSplashInitializesDuringOffHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:00", End: "00:01"})
		d := &startupTestDisplay{}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute+time.Second)
		defer cancel()
		RunWithSplash(ctx, d, schedule, image.NewRGBA(image.Rect(0, 0, 64, 32)), func() ([]plugins.BoardEntry, *PlaylistSchedule) {
			time.Sleep(30 * time.Second)
			return []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil
		})

		want := []displayEvent{
			{"sleep", start}, {"wake", start.Add(time.Minute)}, {"board", start.Add(time.Minute)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}
