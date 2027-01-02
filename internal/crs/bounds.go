package crs

import (
	"errors"
	"fmt"
	"math"

	"github.com/airbusgeo/godal"
)

// SplitBounds splits a geographic envelope crossing the antimeridian for
// protocols that permit a wrapped request. Each part is in traditional XY.
func SplitBounds(b [4]float64, source int) ([][4]float64, error) {
	d, err := resolveEPSG(source)
	if err != nil {
		return nil, err
	}
	if err := checkRange(b, d.Geographic); err != nil {
		return nil, err
	}
	if b[0] <= b[2] {
		return [][4]float64{b}, nil
	}
	if !d.Geographic {
		return nil, errors.New("inverted projected bounds")
	}
	return [][4]float64{{b[0], b[1], 180, b[3]}, {-180, b[1], b[2], b[3]}}, nil
}

func checkRange(b [4]float64, geo bool) error {
	for _, v := range b {
		if !finite(v) {
			return errors.New("nonfinite coordinate")
		}
	}
	if b[1] > b[3] || !finite(b[2]-b[0]) || !finite(b[3]-b[1]) {
		return errors.New("invalid bounds")
	}
	if geo && (math.Abs(b[0]) > 180 || math.Abs(b[2]) > 180 || b[1] < -90 || b[3] > 90) {
		return errors.New("geographic bounds outside longitude/latitude range")
	}
	return nil
}

// TransformBounds returns a candidate envelope in traditional XY. It does
// not implement an exact predicate. Call SplitBounds before this function
// when a protocol supports multiple envelopes. Point and line extents are
// valid. Web Mercator clips to the square tile domain.
func TransformBounds(b [4]float64, source, target int) ([4]float64, error) {
	var zero [4]float64
	src, err := resolveEPSG(source)
	if err != nil {
		return zero, err
	}
	dst, err := resolveEPSG(target)
	if err != nil {
		return zero, err
	}
	if err := checkRange(b, src.Geographic); err != nil {
		return zero, err
	}
	if b[0] > b[2] {
		return zero, errors.New("inverted or wrapped bounds require separate envelopes")
	}
	switch {
	case source == target:
		return b, nil
	case source == 4326 && target == 3857, source == 3857 && target == 4326:
		return webBounds(b, source)
	}
	from, err := godal.NewSpatialRefFromEPSG(source)
	if err != nil {
		return zero, err
	}
	defer from.Close()
	to, err := godal.NewSpatialRefFromEPSG(target)
	if err != nil {
		return zero, err
	}
	defer to.Close()
	tr, err := godal.NewTransform(from, to)
	if err != nil {
		return zero, err
	}
	defer tr.Close()
	out, err := sampleBounds(b, tr, dst.Geographic, dst.MetresPerUnit)
	if err != nil {
		return zero, fmt.Errorf("transform bounds from %s to %s: %w", src.Code, dst.Code, err)
	}
	return out, nil
}

func webBounds(b [4]float64, source int) ([4]float64, error) {
	const radius = 6378137.0
	const edge = radius * math.Pi
	latLimit := math.Atan(math.Sinh(math.Pi)) * 180 / math.Pi
	if source == 4326 {
		if b[1] > latLimit || b[3] < -latLimit {
			return [4]float64{}, errors.New("bounds outside Web Mercator domain")
		}
		for i := 0; i <= 2; i += 2 {
			b[i] *= edge / 180
			lat := min(latLimit, max(-latLimit, b[i+1]))
			b[i+1] = min(edge, max(-edge, radius*math.Asinh(math.Tan(lat*math.Pi/180))))
		}
	} else {
		if b[0] < -edge-1e-6 || b[2] > edge+1e-6 || b[1] > edge || b[3] < -edge {
			return [4]float64{}, errors.New("wrapped or out-of-range Web Mercator bounds")
		}
		for i := 0; i <= 2; i += 2 {
			b[i] = min(180, max(-180, b[i]*180/edge))
			b[i+1] = math.Atan(math.Sinh(min(edge, max(-edge, b[i+1]))/radius)) * 180 / math.Pi
		}
	}
	return b, nil
}

// Refine all four edges until the deviation of each midpoint from its
// chord is below one millionth of the envelope span (floor 1 mm).
// Reject discontinuities and non-convergence instead of trusting a sparse
// envelope. Even a failed refinement uses fewer than 8200 points total.
func sampleBounds(b [4]float64, tr *godal.Transform, geo bool, scale float64) ([4]float64, error) {
	var zero [4]float64
	for n := 16; n <= 1024; n *= 2 {
		x, y := make([]float64, 4*n), make([]float64, 4*n)
		for i := range n {
			t := float64(i) / float64(n)
			x[i], y[i] = b[0]+t*(b[2]-b[0]), b[1]
			x[n+i], y[n+i] = b[2], b[1]+t*(b[3]-b[1])
			x[2*n+i], y[2*n+i] = b[2]-t*(b[2]-b[0]), b[3]
			x[3*n+i], y[3*n+i] = b[0], b[3]-t*(b[3]-b[1])
		}
		ok := make([]bool, len(x))
		if err := tr.TransformEx(x, y, nil, ok); err != nil {
			return zero, err
		}
		out := [4]float64{x[0], y[0], x[0], y[0]}
		var delta float64
		for i := range x {
			if !ok[i] || !finite(x[i]) || !finite(y[i]) {
				return zero, errors.New("invalid transformed point")
			}
			next := (i + 1) % len(x)
			if geo && math.Abs(x[i]-x[next]) > 180 {
				return zero, errors.New("transformed boundary crosses antimeridian or pole")
			}
			out[0], out[1] = min(out[0], x[i]), min(out[1], y[i])
			out[2], out[3] = max(out[2], x[i]), max(out[3], y[i])
			if i%2 != 0 {
				delta = max(delta, math.Abs(x[i]-(x[i-1]+x[next])/2), math.Abs(y[i]-(y[i-1]+y[next])/2))
			}
		}
		if err := checkRange(out, geo); err != nil {
			return zero, err
		}
		tolerance := max(0.001/scale, max(out[2]-out[0], out[3]-out[1])*1e-6)
		if delta <= tolerance {
			// Include a guard for extrema between samples. A point has zero
			// deviation, so this preserves point envelopes exactly.
			out[0] -= delta
			out[1] -= delta
			out[2] += delta
			out[3] += delta
			if geo {
				out[0] = max(-180, out[0])
				out[1] = max(-90, out[1])
				out[2] = min(180, out[2])
				out[3] = min(90, out[3])
			}
			return out, checkRange(out, geo)
		}
	}
	return zero, errors.New("edge sampling did not converge")
}
