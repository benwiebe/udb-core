package scheduler

import udbctx "context"

import (
	"context"
	"image"
	"image/color"
	"testing"
	"testing/synctest"
	"time"

	"github.com/benwiebe/udb-core/internal/display/frames"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

type scaleCaptureDisplay struct{ frames chan image.Image }

func (d *scaleCaptureDisplay) Render(frame image.Image) error { d.frames <- frame; return nil }
func (*scaleCaptureDisplay) CloseDisplay()                    {}

type scaleStaticBoard struct {
	fakeStaticBoard
	frame image.Image
}

func (b *scaleStaticBoard) Render(udbctx.Context) (image.Image, error) { return b.frame, nil }

func TestStaticVisitAppliesSizingPlan(t *testing.T) {
	source := image.NewRGBA(image.Rect(2, 3, 4, 4))
	source.SetRGBA(2, 3, color.RGBA{R: 255, A: 255})
	source.SetRGBA(3, 3, color.RGBA{G: 255, A: 255})
	plan, err := frames.Choose(types.BoardSizing{NativeSizes: []types.BoardDimensions{{Width: 2, Height: 1}}, Scaling: types.ScalingUp}, types.BoardDimensions{Width: 6, Height: 4}, types.ScalingBoth)
	if err != nil {
		t.Fatal(err)
	}
	d := &scaleCaptureDisplay{frames: make(chan image.Image, 1)}
	rotation := newBoardRotation(context.Background(), d, nil)
	defer rotation.stopBrightnessTimer()
	rotation.renderBoardVisit(context.Background(), plugins.BoardEntry{Board: &scaleStaticBoard{frame: source}, Transform: plan}, 100*time.Millisecond, false)
	select {
	case result := <-d.frames:
		if result.Bounds().Dx() != 6 || result.Bounds().Dy() != 4 || color.RGBAModel.Convert(result.At(0, 0)) != (color.RGBA{R: 255, A: 255}) || color.RGBAModel.Convert(result.At(5, 0)) != (color.RGBA{G: 255, A: 255}) || color.RGBAModel.Convert(result.At(0, 3)) != (color.RGBA{A: 255}) {
			t.Fatal("static board was not scaled and padded")
		}
	default:
		t.Fatal("board did not render")
	}
}

func TestDynamicVisitRejectsWrongFrameSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		plan, err := frames.Choose(types.BoardSizing{}, types.BoardDimensions{Width: 2, Height: 2}, "")
		if err != nil {
			t.Fatal(err)
		}
		d := &scaleCaptureDisplay{frames: make(chan image.Image, 1)}
		rotation := newBoardRotation(context.Background(), d, nil)
		defer rotation.stopBrightnessTimer()
		calls := 0
		rotation.runDynamic(context.Background(), "test", time.Second, nil, plan, func(context.Context, types.RenderContext) (types.AnimationFrame, error) {
			calls++
			return types.AnimationFrame{Img: image.NewRGBA(image.Rect(0, 0, 1, 1)), Duration: time.Second}, nil
		})
		if calls != 1 || len(d.frames) != 0 {
			t.Fatal("invalid frame was displayed or retried during the same visit")
		}
	})
}
