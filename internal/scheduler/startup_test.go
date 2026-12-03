package scheduler

import (
	"context"
	"errors"
	"image"
	"image/color"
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
		return nil
	}
	switch color.RGBAModel.Convert(frame.At(4, 5)) {
	case color.RGBA{R: 0xff, G: 0xbe, B: 0x55, A: 0xff}:
		d.record("warning")
	case color.RGBA{R: 0xff, G: 0x59, B: 0x59, A: 0xff}:
		d.record("fatal")
	default:
		d.record("splash")
	}
	return nil
}

func TestRunWithSplashKeepsWarningVisibleBeforeBoardHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		d := &startupTestDisplay{}
		ctx, cancel := context.WithTimeout(context.Background(), startupWarningDuration+time.Second)
		defer cancel()
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		err := RunWithSplash(ctx, d, nil, splash, func(report plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error) {
			report()
			report()
			return []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []displayEvent{{"splash", start}, {"warning", start}, {"board", start.Add(startupWarningDuration)}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}

func TestRunWithSplashShowsFatalErrorThenReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		d := &startupTestDisplay{}
		fatalErr := errors.New("invalid playlist")
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		err := RunWithSplash(context.Background(), d, nil, splash, func(plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error) {
			return nil, nil, fatalErr
		})
		if !errors.Is(err, fatalErr) {
			t.Fatalf("got error %v, want %v", err, fatalErr)
		}
		want := []displayEvent{{"splash", start}, {"fatal", start}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
		if elapsed := time.Since(start); elapsed != startupFailureDuration {
			t.Fatalf("fatal screen held for %v, want %v", elapsed, startupFailureDuration)
		}
	})
}

func TestRunWithSplashKeepsDisplayBlankOnFatalErrorDuringOffHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		schedule := testOffHours(t, "UTC", config.WeeklyWindowConfig{Start: "00:00", End: "00:01"})
		d := &startupTestDisplay{}
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		err := RunWithSplash(context.Background(), d, schedule, splash, func(plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error) {
			return nil, nil, nil
		})
		if err == nil {
			t.Fatal("expected failure with no usable boards")
		}
		want := []displayEvent{{"sleep", start}}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
		if elapsed := time.Since(start); elapsed != startupFailureDuration {
			t.Fatalf("exited after %v, want %v", elapsed, startupFailureDuration)
		}
	})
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
		err = RunWithSplash(ctx, d, schedule, image.NewRGBA(image.Rect(0, 0, 64, 32)), func(plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error) {
			time.Sleep(loadingTime)
			return []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}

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
		err := RunWithSplash(ctx, d, schedule, image.NewRGBA(image.Rect(0, 0, 64, 32)), func(plugins.StartupErrorReporter) ([]plugins.BoardEntry, *PlaylistSchedule, error) {
			time.Sleep(30 * time.Second)
			return []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}, nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}

		want := []displayEvent{
			{"sleep", start}, {"wake", start.Add(time.Minute)}, {"board", start.Add(time.Minute)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}
