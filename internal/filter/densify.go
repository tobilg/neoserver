package filter

import (
	"fmt"
	"math"

	"github.com/airbusgeo/godal"
	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/wkt"
	"github.com/tobilg/neoserver/internal/crs"
)

// DensifyWKT subdivides the filter in its original XY coordinates. The SQL
// engine still performs the actual transform, once per literal. Keeping the
// stored geometry untouched preserves native segments and spatial indexes.
func DensifyWKT(literal string, from, to int) (string, error) {
	if from == to || from == 0 || to == 0 {
		return literal, nil
	}
	g, err := wkt.Unmarshal(literal)
	if err != nil {
		return "", err
	}
	switch g.(type) {
	case orb.Point, orb.MultiPoint:
		return literal, nil
	}
	target, err := crs.Resolve(crs.ToEPSG(to))
	if err != nil {
		return "", err
	}
	src, err := godal.NewSpatialRefFromEPSG(from)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := godal.NewSpatialRefFromEPSG(to)
	if err != nil {
		return "", err
	}
	defer dst.Close()
	tr, err := godal.NewTransform(src, dst)
	if err != nil {
		return "", err
	}
	defer tr.Close()
	d := subdivision{tr: tr, tolerance: 0.01 / target.MetresPerUnit, geographic: target.Geographic, remaining: 16384}
	g, err = d.geometry(g)
	if err != nil {
		return "", err
	}
	return wkt.MarshalString(g), nil
}

type subdivision struct {
	tr         *godal.Transform
	tolerance  float64
	geographic bool
	remaining  int
}

func (d *subdivision) geometry(g orb.Geometry) (orb.Geometry, error) {
	var err error
	switch v := g.(type) {
	case orb.LineString:
		line, err := d.line(v)
		return orb.LineString(line), err
	case orb.MultiLineString:
		for i := range v {
			v[i], err = d.line(v[i])
			if err != nil {
				return nil, err
			}
		}
	case orb.Polygon:
		for i := range v {
			v[i], err = d.line(v[i])
			if err != nil {
				return nil, err
			}
		}
	case orb.MultiPolygon:
		for _, p := range v {
			if _, err = d.geometry(p); err != nil {
				return nil, err
			}
		}
	case orb.Collection:
		for i := range v {
			v[i], err = d.geometry(v[i])
			if err != nil {
				return nil, err
			}
		}
	}
	return g, nil
}

// Probe at least four subsegments per edge to catch inflections. Stop when
// the projected midpoint lies within one centimetre of its chord. Reject
// discontinuities and excessive subdivisions instead of silently coarsening.
func (d *subdivision) line(line []orb.Point) ([]orb.Point, error) {
	for depth := 0; depth < 20; depth++ {
		n := len(line)
		if n < 2 || n > d.remaining {
			break
		}
		x, y := make([]float64, 2*n-1), make([]float64, 2*n-1)
		for i, p := range line {
			x[2*i], y[2*i] = p[0], p[1]
			if i > 0 {
				x[2*i-1], y[2*i-1] = (line[i-1][0]+p[0])/2, (line[i-1][1]+p[1])/2
			}
		}
		ok := make([]bool, len(x))
		if err := d.tr.TransformEx(x, y, nil, ok); err != nil {
			return nil, err
		}
		next := make([]orb.Point, 0, 2*n-1)
		for i := range x {
			if !ok[i] || math.IsNaN(x[i]) || math.IsNaN(y[i]) || math.IsInf(x[i], 0) || math.IsInf(y[i], 0) {
				return nil, fmt.Errorf("invalid projected filter coordinate")
			}
			if i%2 == 0 {
				next = append(next, line[i/2])
				continue
			}
			dx, dy := x[i+1]-x[i-1], y[i+1]-y[i-1]
			mx, my := x[i]-x[i-1], y[i]-y[i-1]
			t := 0.0
			if len2 := dx*dx + dy*dy; len2 > 0 {
				t = max(0, min(1, (mx*dx+my*dy)/len2))
			}
			if depth < 2 || (d.geographic && math.Abs(dx) > 180) || math.Hypot(mx-t*dx, my-t*dy) > d.tolerance {
				a, b := line[i/2], line[i/2+1]
				next = append(next, orb.Point{(a[0] + b[0]) / 2, (a[1] + b[1]) / 2})
			}
		}
		if len(next) == n {
			d.remaining -= n
			return line, nil
		}
		line = next
	}
	return nil, fmt.Errorf("cannot safely approximate projected filter boundary within subdivision limit")
}
