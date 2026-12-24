// Package frames selects and applies Core's board-to-display transformations.
package frames

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"reflect"

	"github.com/benwiebe/udb-plugin-library/types"
	xdraw "golang.org/x/image/draw"
)

// Plan describes a single aspect-preserving integer or reciprocal-integer scale.
type Plan struct {
	Native      types.BoardDimensions
	Display     types.BoardDimensions
	Output      types.BoardDimensions
	Numerator   int
	Denominator int
}

func validDimensions(d types.BoardDimensions) bool {
	return d.Width > 0 && d.Height > 0 && d.Height <= math.MaxInt/4 && d.Width <= math.MaxInt/4/d.Height
}

func policy(value types.ScalingPolicy, allowEmpty bool) (bool, bool, error) {
	switch value {
	case "":
		if allowEmpty {
			return true, true, nil
		}
	case types.ScalingNone:
		return false, false, nil
	case types.ScalingUp:
		return true, false, nil
	case types.ScalingDown:
		return false, true, nil
	case types.ScalingBoth:
		return true, true, nil
	}
	return false, false, fmt.Errorf("invalid scaling policy %q", value)
}

// Choose selects the preferred valid native size and scale for a display.
// An empty user policy defaults to both; an empty native-size list asks the
// board to render at the display size and must have no board scaling policy.
func Choose(sizing types.BoardSizing, display types.BoardDimensions, user types.ScalingPolicy) (Plan, error) {
	if !validDimensions(display) {
		return Plan{}, errors.New("invalid display dimensions")
	}
	userUp, userDown, err := policy(user, true)
	if err != nil {
		return Plan{}, err
	}
	if len(sizing.NativeSizes) == 0 {
		if sizing.Scaling != "" {
			return Plan{}, errors.New("a board without native sizes must not declare a scaling policy")
		}
		return Plan{Native: display, Display: display, Output: display, Numerator: 1, Denominator: 1}, nil
	}
	boardUp, boardDown, err := policy(sizing.Scaling, false)
	if err != nil {
		return Plan{}, err
	}
	up, down := userUp && boardUp, userDown && boardDown
	type candidate struct {
		plan     Plan
		category int
		area     int64
		scale    int
	}
	var best candidate
	found := false
	seen := make(map[types.BoardDimensions]bool, len(sizing.NativeSizes))
	for _, native := range sizing.NativeSizes {
		if !validDimensions(native) {
			return Plan{}, fmt.Errorf("invalid native size %dx%d", native.Width, native.Height)
		}
		if seen[native] {
			continue
		}
		seen[native] = true
		p := Plan{Native: native, Display: display, Numerator: 1, Denominator: 1}
		category, scale := 1, 1
		if native == display {
			category = 0
			p.Output = native
		} else if native.Width <= display.Width && native.Height <= display.Height {
			factor := 1
			if up {
				factor = min(display.Width/native.Width, display.Height/native.Height)
			}
			p.Numerator = factor
			p.Output = types.BoardDimensions{Width: native.Width * factor, Height: native.Height * factor}
			scale = factor
		} else {
			if !down {
				continue
			}
			minimum := max(ceilDiv(native.Width, display.Width), ceilDiv(native.Height, display.Height))
			divisor := smallestDivisorAtLeast(gcd(native.Width, native.Height), minimum)
			if divisor == 0 {
				continue
			}
			p.Denominator = divisor
			p.Output = types.BoardDimensions{Width: native.Width / divisor, Height: native.Height / divisor}
			category = 2
			scale = divisor
		}
		area := int64(p.Output.Width) * int64(p.Output.Height)
		if !found || category < best.category || (category == best.category && (area > best.area || (area == best.area && (scale < best.scale || (scale == best.scale && (native.Width < best.plan.Native.Width || (native.Width == best.plan.Native.Width && native.Height < best.plan.Native.Height))))))) {
			best = candidate{plan: p, category: category, area: area, scale: scale}
			found = true
		}
	}
	if !found {
		return Plan{}, errors.New("no native size fits the display under the allowed scaling policies")
	}
	return best.plan, nil
}

func ceilDiv(n, d int) int {
	q := n / d
	if n%d != 0 {
		q++
	}
	return q
}
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
func smallestDivisorAtLeast(n, minimum int) int {
	if minimum > n {
		return 0
	}
	best := n
	for d := 1; d <= n/d; d++ {
		if n%d != 0 {
			continue
		}
		other := n / d
		if d >= minimum && d < best {
			best = d
		}
		if other >= minimum && other < best {
			best = other
		}
	}
	return best
}

// Apply validates the board-owned frame and returns a new, opaque display-sized
// image. It supports nonzero image origins and uses nearest-neighbor scaling.
func (p Plan) Apply(frame image.Image) (image.Image, error) {
	if frame == nil || nilImage(frame) {
		return nil, errors.New("board returned a nil frame")
	}
	if !validDimensions(p.Native) || !validDimensions(p.Display) || !validDimensions(p.Output) || p.Output.Width > p.Display.Width || p.Output.Height > p.Display.Height || p.Numerator <= 0 || p.Denominator <= 0 {
		return nil, errors.New("invalid frame transform")
	}
	if (p.Numerator != 1 && p.Denominator != 1) || p.Native.Width%p.Denominator != 0 || p.Native.Height%p.Denominator != 0 || p.Output.Width%p.Numerator != 0 || p.Output.Height%p.Numerator != 0 || p.Native.Width/p.Denominator != p.Output.Width/p.Numerator || p.Native.Height/p.Denominator != p.Output.Height/p.Numerator {
		return nil, errors.New("frame transform must preserve aspect ratio with an integer scale")
	}
	bounds := frame.Bounds()
	if bounds.Dx() != p.Native.Width || bounds.Dy() != p.Native.Height {
		return nil, fmt.Errorf("frame size %dx%d does not match initialized size %dx%d", bounds.Dx(), bounds.Dy(), p.Native.Width, p.Native.Height)
	}
	out := image.NewRGBA(image.Rect(0, 0, p.Display.Width, p.Display.Height))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	left, top := (p.Display.Width-p.Output.Width)/2, (p.Display.Height-p.Output.Height)/2
	target := image.Rect(left, top, left+p.Output.Width, top+p.Output.Height)
	xdraw.NearestNeighbor.Scale(out, target, frame, bounds, draw.Over, nil)
	return out, nil
}

func nilImage(frame image.Image) bool {
	value := reflect.ValueOf(frame)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
