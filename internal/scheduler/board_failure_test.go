package scheduler

import (
	"context"
	"errors"
	"image"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-plugin-library/types"

	"github.com/benwiebe/udb-core/internal/plugins"
)

type failingDisplay struct{}

func (failingDisplay) Render(image.Image) error { return errors.New("display failed") }
func (failingDisplay) CloseDisplay()            {}

func TestThreeFailedVisitsDisableBoardAndAdvance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		bad := &cancellableStatic{render: func(context.Context) (image.Image, error) { calls.Add(1); return nil, errors.New("bad board") }}
		broken := makeEntry(bad, 1)
		broken.Instance = &plugins.BoardInstance{}
		good := makeEntry(&fakeStaticBoard{}, 0)
		good.Instance = &plugins.BoardInstance{}
		d := &fakeDisplay{}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); Run(ctx, d, []plugins.BoardEntry{broken, good}, nil) }()
		synctest.Wait()
		// The healthy indefinite board gets control after the first failed visit.
		if calls.Load() != 1 || d.count() != 1 {
			t.Fatalf("calls %d, frames %d", calls.Load(), d.count())
		}
		cancel()
		<-done
		rotation := boardRotation{display: d}
		rotation.runBoard(context.Background(), broken)
		rotation.runBoard(context.Background(), broken)
		if !broken.Health().Disabled() || calls.Load() != 3 {
			t.Fatalf("calls %d, disabled %v", calls.Load(), broken.Health().Disabled())
		}
		ctx2, stop := context.WithCancel(context.Background())
		defer stop()
		done = make(chan struct{})
		go func() { defer close(done); Run(ctx2, d, []plugins.BoardEntry{broken, good}, nil) }()
		synctest.Wait()
		if calls.Load() != 3 || d.count() != 2 {
			t.Fatalf("disabled board selected: calls %d frames %d", calls.Load(), d.count())
		}
		stop()
		<-done
	})
}

func TestSuccessfulVisitResetsFailuresAndInterruptionDoesNot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		board := &cancellableStatic{}
		entry := makeEntry(board, 1)
		entry.Instance = &plugins.BoardInstance{}
		rotation := boardRotation{display: &fakeDisplay{}}
		board.render = func(context.Context) (image.Image, error) { return nil, errors.New("bad") }
		rotation.runBoard(context.Background(), entry)
		rotation.runBoard(context.Background(), entry)
		board.render = func(context.Context) (image.Image, error) { return blankImg, nil }
		rotation.runBoard(context.Background(), entry)
		board.render = func(context.Context) (image.Image, error) { return nil, errors.New("bad") }
		rotation.runBoard(context.Background(), entry)
		if entry.Health().Disabled() {
			t.Fatal("success did not reset failures")
		}
		// A cancelled visit remains neutral between failed visits.
		board.render = func(ctx context.Context) (image.Image, error) { <-ctx.Done(); return nil, ctx.Err() }
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rotation.runBoard(ctx, entry)
		board.render = func(context.Context) (image.Image, error) { return nil, errors.New("bad") }
		rotation.runBoard(context.Background(), entry)
		if entry.Health().Disabled() {
			t.Fatal("interruption counted as failure")
		}
		rotation.runBoard(context.Background(), entry)
		if !entry.Health().Disabled() {
			t.Fatal("third failure did not disable")
		}
	})
}

func TestDisplayFailureDoesNotChangeBoardHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entry := makeEntry(&fakeStaticBoard{}, 1)
		entry.Instance = &plugins.BoardInstance{}
		entry.Health().Failed()
		entry.Health().Failed()
		rotation := boardRotation{display: failingDisplay{}}
		rotation.runBoard(context.Background(), entry)
		if entry.Health().Disabled() {
			t.Fatal("display failure disabled board")
		}
		_, disabled := entry.Health().Failed()
		if !disabled {
			t.Fatal("display failure reset previous failures")
		}
	})
}

func TestFailedPinReleasesAndResumesRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		good := makeEntry(&fakeStaticBoard{}, 0)
		good.Instance = &plugins.BoardInstance{}
		bad := makeEntry(&cancellableStatic{render: func(context.Context) (image.Image, error) { return nil, errors.New("bad") }}, 0)
		bad.Instance = &plugins.BoardInstance{}
		playback := NewPlaybackController()
		playback.setPlan([]plugins.BoardEntry{good, bad}, nil)
		playback.mu.Lock()
		playback.intent = playbackIntent{mode: PlaybackPin, board: 1}
		playback.mu.Unlock()
		d := &fakeDisplay{}
		rotation := boardRotation{display: d, playback: playback}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); rotation.run(ctx, []plugins.BoardEntry{good, bad}, nil, nil) }()
		synctest.Wait()
		if playback.Status().Mode != PlaybackAutomatic || d.count() != 1 {
			t.Fatalf("pin not released: %+v frames=%d", playback.Status(), d.count())
		}
		_, disabled := bad.Health().Failed()
		if disabled {
			t.Fatal("pin failure counted more than once")
		}
		_, disabled = bad.Health().Failed()
		if !disabled {
			t.Fatal("pin failure was not recorded")
		}
		cancel()
		<-done
	})
}

func TestAlertRendererFailuresDisableOnlyAlertInstance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		board := &testAlertBoard{render: func(context.Context, types.RenderContext) (types.AnimationFrame, error) {
			return types.AnimationFrame{}, errors.New("bad alert")
		}}
		source := &testAlertSource{}
		target := plugins.AlertBoardEntry{Binding: &plugins.AlertBinding{}, Board: board, EventType: testAlertType, Config: config.AlertBoardConfig{Datasource: "source", BoardID: "alert"}}
		queue := NewAlertQueue([]plugins.AlertBoardEntry{target}, map[string]types.Datasource{"source": source})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		queue.open(ctx, nil)
		defer queue.close()
		rotation := boardRotation{display: &fakeDisplay{}, alerts: queue}
		for range 3 {
			if !source.publish(testEvent(time.Second, time.Minute, `{}`)) {
				t.Fatal("event rejected")
			}
			rotation.runAlerts(ctx)
		}
		if !target.Health().Disabled() || len(board.events) != 3 {
			t.Fatalf("disabled=%v preparations=%d", target.Health().Disabled(), len(board.events))
		}
		if source.publish(testEvent(time.Second, time.Minute, `{}`)) {
			t.Fatal("event for a disabled route was accepted")
		}
		rotation.runAlerts(ctx)
		if len(board.events) != 3 {
			t.Fatal("disabled alert board prepared another event")
		}
	})
}

func TestAllDisabledBoardsShowFallbackWithoutSpinning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		bad := makeEntry(&cancellableStatic{render: func(context.Context) (image.Image, error) { calls.Add(1); return nil, errors.New("bad") }}, 1)
		bad.Instance = &plugins.BoardInstance{}
		display := &fakeDisplay{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); Run(ctx, display, []plugins.BoardEntry{bad}, nil) }()
		synctest.Wait()
		if calls.Load() != 1 || bad.Health().Disabled() {
			t.Fatalf("failed board was immediately retried: calls=%d", calls.Load())
		}
		time.Sleep(2 * boardRetryDelay)
		synctest.Wait()
		if calls.Load() != 3 || display.count() != 1 || !bad.Health().Disabled() {
			t.Fatalf("calls=%d frames=%d disabled=%v", calls.Load(), display.count(), bad.Health().Disabled())
		}
		time.Sleep(time.Hour)
		if calls.Load() != 3 || display.count() != 1 {
			t.Fatal("disabled board or fallback repeatedly rendered")
		}
		cancel()
		<-done
	})
}

func TestPinReleasedWhenBoardInstanceIsReplaced(t *testing.T) {
	playback := NewPlaybackController()
	old := makeEntry(&fakeStaticBoard{}, 0)
	old.Config.ID = "same"
	old.Instance = &plugins.BoardInstance{}
	replacement := makeEntry(&fakeStaticBoard{}, 0)
	replacement.Config.ID = "same"
	replacement.Instance = &plugins.BoardInstance{}
	playback.setPlan([]plugins.BoardEntry{old}, nil)
	playback.mu.Lock()
	playback.intent = playbackIntent{mode: PlaybackPin, board: 0}
	playback.mu.Unlock()
	playback.setPlan([]plugins.BoardEntry{replacement}, nil)
	if playback.Status().Mode != PlaybackAutomatic {
		t.Fatal("pin survived replacement of its instance")
	}
}
