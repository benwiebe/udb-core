package scheduler

import udbctx "context"

import (
	"context"
	"encoding/json"
	"image"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/display"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

// ── fake display ──────────────────────────────────────────────────────────────

type fakeDisplay struct {
	mu      sync.Mutex
	renders int
}

func (d *fakeDisplay) Render(_ image.Image) error {
	d.mu.Lock()
	d.renders++
	d.mu.Unlock()
	return nil
}

func (d *fakeDisplay) CloseDisplay() {}

func (d *fakeDisplay) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.renders
}

// ── shared blank image ────────────────────────────────────────────────────────

var blankImg image.Image = image.NewRGBA(image.Rect(0, 0, 1, 1))

// ── fake static board ─────────────────────────────────────────────────────────

type fakeStaticBoard struct{}

func (b *fakeStaticBoard) GetId() string                                   { return "s" }
func (b *fakeStaticBoard) GetName() string                                 { return "Static" }
func (b *fakeStaticBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (b *fakeStaticBoard) GetDatasourceType() string                       { return "" }
func (b *fakeStaticBoard) Init(_ udbctx.Context, _ json.RawMessage, _ types.Datasource, _ types.BoardDimensions) error {
	return nil
}
func (b *fakeStaticBoard) Render(udbctx.Context) (image.Image, error) { return blankImg, nil }

// ── fake frame sequence board ─────────────────────────────────────────────────

type fakeSequenceBoard struct {
	frames types.Animation
}

func (b *fakeSequenceBoard) GetId() string                                   { return "a" }
func (b *fakeSequenceBoard) GetName() string                                 { return "Animated" }
func (b *fakeSequenceBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (b *fakeSequenceBoard) GetDatasourceType() string                       { return "" }
func (b *fakeSequenceBoard) Init(_ udbctx.Context, _ json.RawMessage, _ types.Datasource, _ types.BoardDimensions) error {
	return nil
}
func (b *fakeSequenceBoard) Render(_ udbctx.Context, ctx types.RenderContext) (types.AnimationFrame, error) {
	var duration time.Duration
	for _, frame := range b.frames {
		duration += frame.Duration
	}
	if duration <= 0 {
		return types.AnimationFrame{}, nil
	}
	elapsed := ctx.Elapsed % duration
	for _, frame := range b.frames {
		if elapsed < frame.Duration {
			frame.Duration -= elapsed
			return frame, nil
		}
		elapsed -= frame.Duration
	}
	return types.AnimationFrame{}, nil
}

// ── fake dynamic board ────────────────────────────────────────────────────────

type fakeDynamicBoard struct {
	frameDuration time.Duration
	// frameFor, if set, computes each frame's duration from the render context.
	frameFor    func(types.RenderContext) time.Duration
	renderCount int
	contexts    []types.RenderContext
}

func (b *fakeDynamicBoard) GetId() string                                   { return "d" }
func (b *fakeDynamicBoard) GetName() string                                 { return "Dynamic" }
func (b *fakeDynamicBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (b *fakeDynamicBoard) GetDatasourceType() string                       { return "" }
func (b *fakeDynamicBoard) Init(_ udbctx.Context, _ json.RawMessage, _ types.Datasource, _ types.BoardDimensions) error {
	return nil
}
func (b *fakeDynamicBoard) Render(_ udbctx.Context, ctx types.RenderContext) (types.AnimationFrame, error) {
	b.renderCount++
	b.contexts = append(b.contexts, ctx)
	d := b.frameDuration
	if b.frameFor != nil {
		d = b.frameFor(ctx)
	}
	return types.AnimationFrame{Img: blankImg, Duration: d}, nil
}

// ── fake datasource ───────────────────────────────────────────────────────────

var fixtureReady = func() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }()

type fakeDatasource struct {
	changed chan struct{}
}

func newFakeDatasource() *fakeDatasource {
	return &fakeDatasource{changed: make(chan struct{}, 1)}
}

func (d *fakeDatasource) GetId() string                                   { return "ds" }
func (d *fakeDatasource) GetName() string                                 { return "DS" }
func (d *fakeDatasource) GetType() string                                 { return "" }
func (d *fakeDatasource) Init(_ context.Context, _ json.RawMessage) error { return nil }
func (d *fakeDatasource) Ready() <-chan struct{}                          { return fixtureReady }
func (d *fakeDatasource) Stop() error                                     { return nil }
func (d *fakeDatasource) GetData() any                                    { return nil }
func (d *fakeDatasource) Start(_ context.Context) error                   { return nil }
func (d *fakeDatasource) DataChanged() <-chan struct{}                    { return d.changed }

// ── helpers ───────────────────────────────────────────────────────────────────

func makeEntry(board types.Board, durationSeconds int) plugins.BoardEntry {
	return plugins.BoardEntry{
		Board:  board,
		Config: config.BoardConfig{DurationSeconds: &durationSeconds},
	}
}

func makeEntryWithDS(board types.Board, durationSeconds int, ds types.Datasource) plugins.BoardEntry {
	return plugins.BoardEntry{
		Board:      board,
		Config:     config.BoardConfig{DurationSeconds: &durationSeconds},
		Datasource: ds,
	}
}

func runBoard(ctx context.Context, d display.Display, entry plugins.BoardEntry) {
	rotation := boardRotation{display: d}
	rotation.runBoard(ctx, entry)
}

// ── static board tests ────────────────────────────────────────────────────────

func TestStaticBoard_RendersOnce_NoDuration(t *testing.T) {
	d := &fakeDisplay{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runBoard(ctx, d, makeEntry(&fakeStaticBoard{}, 0)); close(done) }()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("indefinite visit ended")
	default:
	}
	cancel()
	<-done
	if d.count() != 1 {
		t.Fatalf("expected 1 render, got %d", d.count())
	}
}

func TestStaticBoard_ContextCancels(t *testing.T) {
	d := &fakeDisplay{}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		runBoard(ctx, d, makeEntry(&fakeStaticBoard{}, 60))
		close(done)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("runBoard did not exit after context cancellation")
	}
	if d.count() != 1 {
		t.Fatalf("expected 1 render before cancel, got %d", d.count())
	}
}

// ── frame sequence board tests ────────────────────────────────────────────────

func TestFrameSequenceRendersUntilCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDisplay{}
		board := &fakeSequenceBoard{frames: types.Animation{
			{Img: blankImg, Duration: time.Millisecond},
			{Img: blankImg, Duration: time.Millisecond},
			{Img: blankImg, Duration: time.Millisecond},
		}}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); runBoard(ctx, d, makeEntry(board, 0)) }()
		time.Sleep(2500 * time.Microsecond)
		cancel()
		<-done
		if d.count() != 3 {
			t.Fatalf("expected three frame renders, got %d", d.count())
		}
	})
}

func TestFrameSequenceDeadlineCap(t *testing.T) {
	// Frame duration (10s) >> board duration (1s). The deadline cap must
	// clamp the sleep so the board exits near the 1s mark, not at 10s.
	d := &fakeDisplay{}
	board := &fakeSequenceBoard{
		frames: types.Animation{
			{Img: blankImg, Duration: 10 * time.Second},
		},
	}
	start := time.Now()
	runBoard(context.Background(), d, makeEntry(board, 1))
	elapsed := time.Since(start)

	if d.count() < 1 {
		t.Fatal("expected at least 1 render")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected board to exit near the 1s deadline, took %v", elapsed)
	}
}

// ── dynamic board tests ───────────────────────────────────────────────────────

func TestDynamicBoard_RendersRepeatedly(t *testing.T) {
	d := &fakeDisplay{}
	board := &fakeDynamicBoard{frameDuration: 5 * time.Millisecond}
	runBoard(context.Background(), d, makeEntry(board, 1))
	if d.count() < 10 {
		t.Fatalf("expected many renders in 1s, got %d", d.count())
	}
}

func TestDynamicBoard_DeadlineCap(t *testing.T) {
	// Frame duration (10s) >> board duration (1s). Deadline cap must kick in.
	d := &fakeDisplay{}
	board := &fakeDynamicBoard{frameDuration: 10 * time.Second}
	start := time.Now()
	runBoard(context.Background(), d, makeEntry(board, 1))
	elapsed := time.Since(start)

	if board.renderCount < 1 {
		t.Fatal("expected at least 1 render")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected board to exit near the 1s deadline, took %v", elapsed)
	}
}

func TestDynamicBoard_DataChangedTriggersReRender(t *testing.T) {
	// Frame duration is very long, so without the DataChanged signal only one
	// render would occur. The signal should cause an immediate second render.
	d := &fakeDisplay{}
	board := &fakeDynamicBoard{frameDuration: 10 * time.Second}
	ds := newFakeDatasource()

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(50 * time.Millisecond)
		ds.changed <- struct{}{}
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	runBoard(ctx, d, makeEntryWithDS(board, 60, ds))

	if board.renderCount < 2 {
		t.Fatalf("expected at least 2 renders (initial + DataChanged), got %d", board.renderCount)
	}
}

func TestDynamicBoard_ContextCancels(t *testing.T) {
	d := &fakeDisplay{}
	board := &fakeDynamicBoard{frameDuration: 10 * time.Second}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runBoard(ctx, d, makeEntry(board, 0)) // duration=0 → infinite
		close(done)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("runBoard did not exit after context cancellation")
	}
}

func TestDynamicBoard_RenderContextResetsOnEachVisit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDisplay{}
		// Request a re-render at the slot midpoint, then at the end. Rendering
		// takes 10ms, which must not shift the requested midpoint.
		board := &fakeDynamicBoard{frameFor: func(ctx types.RenderContext) time.Duration {
			time.Sleep(10 * time.Millisecond)
			if half := ctx.SlotDuration / 2; ctx.Elapsed < half {
				return half - ctx.Elapsed
			}
			return ctx.SlotDuration - ctx.Elapsed
		}}
		ds := newFakeDatasource()
		go func() {
			time.Sleep(time.Second)
			ds.changed <- struct{}{}
		}()

		ctx := context.Background()
		entry := makeEntryWithDS(board, 5, ds)
		start := time.Now()
		runBoard(ctx, d, entry)
		runBoard(ctx, d, makeEntry(&fakeStaticBoard{}, 55))
		runBoard(ctx, d, entry)

		const slot = 5 * time.Second
		want := []struct{ at, elapsed time.Duration }{
			{0, 0}, {time.Second, time.Second}, {2500 * time.Millisecond, 2500 * time.Millisecond},
			{60 * time.Second, 0}, {62500 * time.Millisecond, 2500 * time.Millisecond},
		}
		if len(board.contexts) != len(want) {
			t.Fatalf("got %d renders %v, want %d", len(board.contexts), board.contexts, len(want))
		}
		for i, got := range board.contexts {
			if at := got.Now.Sub(start); at != want[i].at || got.Elapsed != want[i].elapsed || got.SlotDuration != slot {
				t.Errorf("render %d: Now=start+%v Elapsed=%v SlotDuration=%v, want start+%v, %v, %v",
					i, at, got.Elapsed, got.SlotDuration, want[i].at, want[i].elapsed, slot)
			}
		}
		if got := time.Since(start); got != 65*time.Second {
			t.Errorf("rotation elapsed = %v, want 65s", got)
		}
	})
}

func TestDynamicBoard_UnlimitedSlotHasZeroDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		board := &fakeDynamicBoard{frameDuration: time.Second}
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		runBoard(ctx, &fakeDisplay{}, makeEntry(board, 0))
		if len(board.contexts) != 3 {
			t.Fatalf("got %d renders, want 3", len(board.contexts))
		}
		for i, got := range board.contexts {
			if got.SlotDuration != 0 || got.Elapsed != time.Duration(i)*time.Second {
				t.Errorf("render %d: Elapsed=%v SlotDuration=%v, want %v, 0", i, got.Elapsed, got.SlotDuration, time.Duration(i)*time.Second)
			}
		}
	})
}

// ── Run() tests ───────────────────────────────────────────────────────────────

func TestRun_CyclesThroughAllBoards(t *testing.T) {
	d := &fakeDisplay{}
	boards := []plugins.BoardEntry{
		makeEntry(&fakeStaticBoard{}, 1),
		makeEntry(&fakeStaticBoard{}, 1),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()

	Run(ctx, d, boards, nil)

	if d.count() < 2 {
		t.Fatalf("expected both boards rendered, got %d total renders", d.count())
	}
}
