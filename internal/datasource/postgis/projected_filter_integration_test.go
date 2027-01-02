package postgis

import (
	"fmt"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/filter"
)

// Run against the same disposable PostGIS fixture as the projected write
// tests. VALUES keeps the projection controls independent of catalog data.
func TestLiveProjectedBBoxAndCQLAgree(t *testing.T) {
	ds, err := New("projected-filter", liveInsertConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	for _, tc := range []struct {
		source, input int
		bbox          datasource.BBox
		in, out       string
	}{
		{25832, 4326, datasource.BBox{MinX: 6, MinY: 50, MaxX: 12, MaxY: 51}, "POINT(500000 5539742.549)", "POINT(500000 5538500)"},
		{4326, 25832, datasource.BBox{MinX: 499950, MinY: 5538581, MaxX: 500050, MaxY: 5538681}, "LINESTRING(6 50,12 50)", "LINESTRING(6 49.99,12 49.99)"},
	} {
		b := tc.bbox
		check := func(predicate string, args []any, next int, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			query := fmt.Sprintf(`SELECT string_agg(id,',') FROM
 (VALUES ('in',ST_GeomFromText($%d,%d)),('out',ST_GeomFromText($%d,%d))) AS t(id,geom)
 WHERE %s`, next, tc.source, next+1, tc.source, predicate)
			var ids string
			if err = ds.pool.QueryRow(t.Context(), query, append(args, tc.in, tc.out)...).Scan(&ids); err != nil || ids != "in" {
				t.Fatalf("EPSG:%d filter EPSG:%d got %q %v SQL %s", tc.source, tc.input, ids, err, predicate)
			}
		}
		check(buildBBoxPredicate("geom", tc.source, tc.input, 1, &b))
		cql := fmt.Sprintf("S_INTERSECTS(geom,BBOX(%g,%g,%g,%g))", b.MinX, b.MinY, b.MaxX, b.MaxY)
		check(filter.Compile(cql, filter.Options{SourceSRID: tc.source, FilterSRID: tc.input}))
	}
}
