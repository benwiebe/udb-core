package frames

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"

	"github.com/benwiebe/udb-plugin-library/types"
)

func dims(w, h int) types.BoardDimensions { return types.BoardDimensions{Width: w, Height: h} }

func TestChooseSizingAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name           string
		sizing         types.BoardSizing
		display        types.BoardDimensions
		user           types.ScalingPolicy
		native, output types.BoardDimensions
		num, den       int
		wantErr        string
	}{
		{name: "adaptive", display: dims(64, 32), native: dims(64, 32), output: dims(64, 32), num: 1, den: 1},
		{name: "exact preferred to scaled exact", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(32, 16), dims(64, 32)}, Scaling: types.ScalingBoth}, display: dims(64, 32), native: dims(64, 32), output: dims(64, 32), num: 1, den: 1},
		{name: "upscale integer", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(20, 10)}, Scaling: types.ScalingUp}, display: dims(64, 32), native: dims(20, 10), output: dims(60, 30), num: 3, den: 1},
		{name: "user prevents upscaling", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(20, 10)}, Scaling: types.ScalingBoth}, display: dims(64, 32), user: types.ScalingDown, native: dims(20, 10), output: dims(20, 10), num: 1, den: 1},
		{name: "unscaled fit before larger downscale", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(128, 128), dims(40, 30)}, Scaling: types.ScalingDown}, display: dims(64, 64), native: dims(40, 30), output: dims(40, 30), num: 1, den: 1},
		{name: "least scaling wins same area", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(16, 8), dims(32, 16)}, Scaling: types.ScalingUp}, display: dims(64, 32), native: dims(32, 16), output: dims(64, 32), num: 2, den: 1},
		{name: "stable width ordering", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(4, 2), dims(2, 4), dims(2, 4)}, Scaling: types.ScalingNone}, display: dims(8, 8), native: dims(2, 4), output: dims(2, 4), num: 1, den: 1},
		{name: "reciprocal downscale", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(192, 96)}, Scaling: types.ScalingDown}, display: dims(64, 32), native: dims(192, 96), output: dims(64, 32), num: 1, den: 3},
		{name: "nonintegral downscale rejected", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(65, 33)}, Scaling: types.ScalingBoth}, display: dims(64, 32), wantErr: "no native size"},
		{name: "user prevents downscale", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(128, 64)}, Scaling: types.ScalingBoth}, display: dims(64, 32), user: types.ScalingUp, wantErr: "no native size"},
		{name: "adaptive policy invalid", sizing: types.BoardSizing{Scaling: types.ScalingBoth}, display: dims(64, 32), wantErr: "without native sizes"},
		{name: "unknown board policy", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(64, 32)}, Scaling: "weird"}, display: dims(64, 32), wantErr: "invalid scaling"},
		{name: "unknown user policy", sizing: types.BoardSizing{}, display: dims(64, 32), user: "weird", wantErr: "invalid scaling"},
		{name: "invalid native size", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(64, 32), dims(0, 1)}, Scaling: types.ScalingBoth}, display: dims(64, 32), wantErr: "invalid native"},
		{name: "overflowing native size", sizing: types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(math.MaxInt, 2)}, Scaling: types.ScalingBoth}, display: dims(64, 32), wantErr: "invalid native"},
		{name: "invalid display", display: dims(0, 32), wantErr: "invalid display"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Choose(tc.sizing, tc.display, tc.user)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Native != tc.native || got.Output != tc.output || got.Numerator != tc.num || got.Denominator != tc.den {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestApplyScalesNonzeroOriginAndPadsBlack(t *testing.T) {
	plan, err := Choose(types.BoardSizing{NativeSizes: []types.BoardDimensions{dims(2, 1)}, Scaling: types.ScalingUp}, dims(6, 4), types.ScalingBoth)
	if err != nil {
		t.Fatal(err)
	}
	src := image.NewRGBA(image.Rect(3, 4, 5, 5))
	src.SetRGBA(3, 4, color.RGBA{R: 255, A: 255})
	src.SetRGBA(4, 4, color.RGBA{G: 255, A: 255})
	got, err := plan.Apply(src)
	if err != nil {
		t.Fatal(err)
	}
	// The limiting width gives a 3x scale, leaving a black row at the bottom.
	for _, tc := range []struct {
		x, y int
		want color.RGBA
	}{{0, 0, color.RGBA{R: 255, A: 255}}, {2, 2, color.RGBA{R: 255, A: 255}}, {3, 0, color.RGBA{G: 255, A: 255}}, {5, 2, color.RGBA{G: 255, A: 255}}, {0, 3, color.RGBA{A: 255}}} {
		if color.RGBAModel.Convert(got.At(tc.x, tc.y)) != tc.want {
			t.Errorf("pixel (%d,%d) = %v, want %v", tc.x, tc.y, got.At(tc.x, tc.y), tc.want)
		}
	}
	src.SetRGBA(3, 4, color.RGBA{B: 255, A: 255})
	if color.RGBAModel.Convert(got.At(0, 0)) != (color.RGBA{R: 255, A: 255}) {
		t.Fatal("transformed frame retained mutable board pixels")
	}
}

func TestApplyRejectsInvalidFrames(t *testing.T) {
	plan, err := Choose(types.BoardSizing{}, dims(2, 2), "")
	if err != nil {
		t.Fatal(err)
	}
	var typedNil *image.RGBA
	for _, frame := range []image.Image{nil, typedNil, image.NewRGBA(image.Rect(0, 0, 1, 2))} {
		if _, err := plan.Apply(frame); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	bad := plan
	bad.Output = dims(1, 2)
	if _, err := bad.Apply(image.NewRGBA(image.Rect(0, 0, 2, 2))); err == nil {
		t.Fatal("stretching transform accepted")
	}
}
