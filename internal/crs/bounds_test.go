package crs

import (
	"math"
	"testing"
)

func TestTransformBounds(t *testing.T) {
	p := [4]float64{9, 45, 9, 45}
	b, err := TransformBounds(p, 4326, 7791)
	if err != nil || math.Abs(b[0]-500000) > 0.01 || math.Abs(b[1]-4982950.4001) > 0.01 || b[0] != b[2] || b[1] != b[3] {
		t.Fatalf("point %v %v", b, err)
	}
	for _, src := range [][4]float64{{7, 45, 11.3, 45}, {7, 45, 11.3, 46}} {
		bounds, err := TransformBounds(src, 4326, 7791)
		if err != nil || bounds[1] > b[1] || bounds[1] < b[1]-1 {
			t.Errorf("missed interior edge minimum: %v %v", bounds, err)
		}
	}
	b, err = TransformBounds([4]float64{10, 52, 10, 52}, 4326, 3035)
	if err != nil || math.Abs(b[0]-4321000) > 0.01 || math.Abs(b[1]-3210000) > 0.01 {
		t.Errorf("XY %v %v", b, err)
	}
	b, err = TransformBounds([4]float64{-180, -90, 180, 90}, 4326, 3857)
	if err != nil || math.Abs(b[3]-20037508.342789) > 1e-5 || b[1] != -b[3] {
		t.Errorf("world %v %v", b, err)
	}
	back, err := TransformBounds(b, 3857, 4326)
	if err != nil || math.Abs(back[0]+180) > 1e-8 || math.Abs(back[3]-85.05112878) > 1e-8 {
		t.Errorf("inverse %v %v", back, err)
	}
}

func TestRejectBounds(t *testing.T) {
	wrap := [4]float64{179, -1, -179, 1}
	for _, b := range [][4]float64{wrap, {0, -91, 1, 1}, {0, 0, 181, 1}, {0, 2, 1, 1}, {math.Inf(-1), 0, 1, 1}, {0, math.NaN(), 1, 1}} {
		if _, err := TransformBounds(b, 4326, 4326); err == nil {
			t.Errorf("accepted %v", b)
		}
	}
	if _, err := TransformBounds([4]float64{}, 99999999, 99999999); err == nil {
		t.Error("accepted unknown identity")
	}
	parts, err := SplitBounds(wrap, 4326)
	if err != nil || len(parts) != 2 || parts[0] != [4]float64{179, -1, 180, 1} || parts[1] != [4]float64{-180, -1, -179, 1} {
		t.Errorf("split: %v %v", parts, err)
	}
}
