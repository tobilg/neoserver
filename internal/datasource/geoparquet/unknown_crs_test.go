package geoparquet

import (
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
)

func TestUnknownSourceProjection(t *testing.T) {
	ds := &DataSource{layerCache: map[string]*datasource.LayerInfo{"points": {IDColumn: "id", GeometryColumn: "geom"}}}
	check := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "unknown source CRS") {
			t.Fatalf("expected unknown source rejection, got %v", err)
		}
	}
	_, _, err := ds.QueryByID(t.Context(), "points", "1", 25832)
	check(err)
	_, _, err = ds.QueryByID(t.Context(), "points", "1", 0)
	check(err)
	_, err = ds.QueryStream(t.Context(), "points", datasource.QueryParams{})
	check(err)
	for _, q := range []datasource.QueryParams{{OutputSRID: 4326}, {OutputSRID: 25832}, {BBox: &datasource.BBox{}, BBoxSRID: 25832}, {Filter: "S_INTERSECTS(geom, POINT(500000 5539742))", FilterSRID: 25832}} {
		_, err = ds.QueryStream(t.Context(), "points", q)
		check(err)
		_, err = ds.QueryWKBStream(t.Context(), "points", q)
		check(err)
		_, err = ds.Count(t.Context(), "points", q)
		check(err)
	}
}
