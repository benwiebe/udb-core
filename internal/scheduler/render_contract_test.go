package scheduler

import (
	"context"
	"errors"
	"image"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/display/frames"
	"github.com/benwiebe/udb-plugin-library/types"
)

type cancellableStatic struct {
	fakeStaticBoard
	render func(context.Context) (image.Image, error)
}

func (b *cancellableStatic) Render(ctx context.Context) (image.Image, error) { return b.render(ctx) }

func TestVisitCancelsRenderAtDeadlineAndDiscardsLateFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		display := &fakeDisplay{}
		board := &cancellableStatic{render: func(ctx context.Context) (image.Image, error) { <-ctx.Done(); return blankImg, nil }}
		start := time.Now()
		runBoard(context.Background(), display, makeEntry(board, 2))
		if elapsed := time.Since(start); elapsed != 2*time.Second {
			t.Fatalf("elapsed %v", elapsed)
		}
		if display.count() != 0 {
			t.Fatal("displayed frame returned after cancellation")
		}
	})
}

func TestRenderErrorDoesNotDisplayFrame(t *testing.T) {
	display := &fakeDisplay{}
	board := &cancellableStatic{render: func(context.Context) (image.Image, error) { return blankImg, errors.New("failed") }}
	runBoard(context.Background(), display, makeEntry(board, 1))
	if display.count() != 0 {
		t.Fatal("displayed frame returned with error")
	}
}

func TestSustainedRenderOverrunIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := boardRotation{display: &fakeDisplay{}}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		calls := 0
		r.runDynamic(ctx, "overrun", 0, nil, frames.Plan{}, func(context.Context, types.RenderContext) (types.AnimationFrame, error) {
			calls++
			time.Sleep(time.Millisecond)
			return types.AnimationFrame{Img: blankImg, Duration: time.Nanosecond}, nil
		})
		if calls < 3 || calls > 10 {
			t.Fatalf("overrun rendered %d times in 100ms", calls)
		}
	})
}
