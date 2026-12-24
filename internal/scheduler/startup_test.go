package scheduler

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
)

type startupTestDisplay struct{ brightnessTestDisplay }

func (d *startupTestDisplay) Render(frame image.Image) error {
	if frame == blankImg {
		d.record("board")
		return nil
	}
	amber := color.RGBA{R: 0xff, G: 0xbe, B: 0x55, A: 0xff}
	red := color.RGBA{R: 0xff, G: 0x59, B: 0x59, A: 0xff}
	switch {
	case color.RGBAModel.Convert(frame.At(11, 26)) == amber:
		d.record("warning")
	case color.RGBAModel.Convert(frame.At(4, 5)) == red:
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
		splash := func(warning, hadError bool) image.Image {
			return display.StartupProgressSplash(64, 32, 1, 3, warning, hadError)
		}
		err := RunWithSplash(ctx, d, nil, splash, nil, nil, func(report plugins.StartupErrorReporter) (StartupRotation, error) {
			report()
			report()
			return StartupRotation{Boards: []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}}, nil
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
		err := RunWithSplash(context.Background(), d, nil, func(bool, bool) image.Image { return splash }, nil, nil, func(plugins.StartupErrorReporter) (StartupRotation, error) {
			return StartupRotation{}, fatalErr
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
		err := RunWithSplash(context.Background(), d, NewPowerController(schedule), func(bool, bool) image.Image { return splash }, nil, nil, func(plugins.StartupErrorReporter) (StartupRotation, error) {
			return StartupRotation{}, nil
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
		err = RunWithSplash(ctx, d, NewPowerController(schedule), func(bool, bool) image.Image { return image.NewRGBA(image.Rect(0, 0, 64, 32)) }, nil, nil, func(plugins.StartupErrorReporter) (StartupRotation, error) {
			time.Sleep(loadingTime)
			return StartupRotation{Boards: []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}}, nil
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
		err := RunWithSplash(ctx, d, NewPowerController(schedule), func(bool, bool) image.Image { return image.NewRGBA(image.Rect(0, 0, 64, 32)) }, nil, nil, func(plugins.StartupErrorReporter) (StartupRotation, error) {
			time.Sleep(30 * time.Second)
			return StartupRotation{Boards: []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}}, nil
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

type progressTestDisplay struct {
	startupTestDisplay
	progressFrames   []image.Image
	warningFrames    []image.Image
	afterErrorFrames []image.Image
}

func (d *progressTestDisplay) Render(frame image.Image) error {
	if step := slices.Index(d.progressFrames, frame); step >= 0 {
		d.record(fmt.Sprintf("progress %d", step))
		return nil
	}
	if step := slices.Index(d.warningFrames, frame); step >= 0 {
		d.record(fmt.Sprintf("warning %d", step))
		return nil
	}
	if step := slices.Index(d.afterErrorFrames, frame); step >= 0 {
		d.record(fmt.Sprintf("progress after error %d", step))
		return nil
	}
	return d.startupTestDisplay.Render(frame)
}

func TestRunWithSplashKeepsProgressColorAfterWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now().UTC()
		d := &progressTestDisplay{}
		for completed := range 4 {
			d.progressFrames = append(d.progressFrames, display.StartupProgressSplash(64, 32, completed, 4, false, false))
			d.warningFrames = append(d.warningFrames, display.StartupProgressSplash(64, 32, completed, 4, true, true))
			d.afterErrorFrames = append(d.afterErrorFrames, display.StartupProgressSplash(64, 32, completed, 4, false, true))
		}
		var completed atomic.Int64
		updates := make(chan struct{}, 1)
		advance := func() {
			completed.Add(1)
			select {
			case updates <- struct{}{}:
			default:
			}
		}
		splash := func(warning, hadError bool) image.Image {
			if warning && hadError {
				return d.warningFrames[completed.Load()]
			}
			if hadError {
				return d.afterErrorFrames[completed.Load()]
			}
			return d.progressFrames[completed.Load()]
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := RunWithSplash(ctx, d, nil, splash, updates, nil, func(report plugins.StartupErrorReporter) (StartupRotation, error) {
			time.Sleep(time.Second)
			report()
			time.Sleep(250 * time.Millisecond)
			advance()
			time.Sleep(250 * time.Millisecond)
			advance()
			time.Sleep(startupWarningDuration - 250*time.Millisecond)
			advance()
			time.Sleep(250 * time.Millisecond)
			return StartupRotation{Boards: []plugins.BoardEntry{makeEntry(&fakeStaticBoard{}, 600)}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []displayEvent{
			{"progress 0", start},
			{"warning 0", start.Add(time.Second)},
			{"warning 1", start.Add(1250 * time.Millisecond)},
			{"warning 2", start.Add(1500 * time.Millisecond)},
			{"progress after error 2", start.Add(time.Second + startupWarningDuration)},
			{"progress after error 3", start.Add(1250*time.Millisecond + startupWarningDuration)},
			{"board", start.Add(1500*time.Millisecond + startupWarningDuration)},
		}
		if !slices.Equal(d.events, want) {
			t.Fatalf("got %v, want %v", d.events, want)
		}
	})
}

type degradedCaptureDisplay struct {
	brightnessTestDisplay
	frames chan image.Image
}

func (d *degradedCaptureDisplay) Render(frame image.Image) error { d.frames <- frame; return nil }

func TestRunWithSplashShowsDegradedFallbackWithoutStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &degradedCaptureDisplay{frames: make(chan image.Image, 8)}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		splash := image.NewRGBA(image.Rect(0, 0, 64, 32))
		go func() {
			done <- RunWithSplash(ctx, d, nil, func(bool, bool) image.Image { return splash }, nil, nil, func(plugins.StartupErrorReporter) (StartupRotation, error) {
				return StartupRotation{AllowEmpty: true, Degraded: true}, nil
			})
		}()
		<-d.frames
		fallback := <-d.frames
		if !reflect.DeepEqual(fallback, display.StartupDegraded(64, 32)) {
			t.Fatal("expected degraded fallback")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
