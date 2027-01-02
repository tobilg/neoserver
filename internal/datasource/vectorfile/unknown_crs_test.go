package vectorfile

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

func TestWKBFilterUsesDecodedGeometry(t *testing.T) {
	ds := &DataSource{}
	info := &datasource.LayerInfo{SRID: 25832, GeometryColumn: "geom", PGTypes: map[string]string{"geom": "BLOB"}}
	for _, build := range []func(*datasource.LayerInfo, string, datasource.QueryParams) (string, []any, error){ds.buildCountSQL, ds.buildListSQL, ds.buildWKBSQL} {
		sql, _, err := build(info, "points", datasource.QueryParams{Filter: "S_INTERSECTS(geom,BBOX(6,50,12,51))"})
		if err != nil || !strings.Contains(sql, `ST_Intersects(ST_GeomFromWKB(t."geom")`) {
			t.Fatalf("expected decoded WKB geometry, got %s %v", sql, err)
		}
	}
}

func TestShapefileRequiresSourceBeforeReadingCoordinates(t *testing.T) {
	path, cleanup := createTestShapefile(t)
	defer cleanup()
	ds, err := New("raw", Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	layers, err := ds.DiscoverLayers(t.Context())
	if err != nil || len(layers) != 1 || layers[0].SRID != 0 {
		t.Fatal(layers, err)
	}
	layer := layers[0].Name
	if count, err := ds.Count(t.Context(), layer, datasource.QueryParams{}); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	for _, target := range []int{0, 4326, 3857} {
		if _, err := ds.Query(t.Context(), layer, datasource.QueryParams{Limit: 10, OutputSRID: target}); err == nil || !strings.Contains(err.Error(), "unknown source CRS") {
			t.Fatal(target, err)
		}
	}
}
