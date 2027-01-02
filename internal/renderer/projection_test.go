package renderer

import (
	"math"
	"testing"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/query"
)

func TestScaleUsesDeclaredUnitsNearOrigin(t *testing.T) {
	b := query.BBox{MinX: -5, MinY: -5, MaxX: 5, MaxY: 5}
	for code, metres := range map[string]float64{"EPSG:3857": 1, "EPSG:2263": 1200.0 / 3937, "EPSG:4326": 6378137 * math.Pi / 180} {
		d, err := crs.Resolve(code)
		if err != nil {
			t.Fatal(err)
		}
		scale := NewTransformForCRS(b, 10, 10, d).ScaleDenominator()
		if math.Abs(scale*0.00028-metres) > 1e-8 {
			t.Fatal(code, scale)
		}
	}
	if scale := NewGridTransform(b, 512, 512, 5000).ScaleDenominator(); scale != 5000 {
		t.Fatal(scale)
	}
}
