package geoparquet

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/sqlutil"
)

func TestGeoParquetMetadata(t *testing.T) {
	for raw, want := range map[string]int{"": 4326, "null": 0, `{"id":{"authority":"EPSG","code":7791}}`: 7791, `{"id":{"authority":"EPSG","code":"2154"}}`: 2154, `{"id":{"authority":"OGC","code":"CRS84"}}`: 4326, `{"id":{"authority":"unknown","code":"4326"}}`: 0} {
		data := []byte(raw)
		if raw == "" {
			data = nil
		}
		if got := metadataSRID(data); got != want {
			t.Errorf("%q got %d want %d", raw, got, want)
		}
	}
}

func TestGeoParquetProjectedMetadata(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(t.TempDir(), "points.parquet")
	if _, err := db.Exec(`LOAD spatial; COPY (SELECT 1 AS id, ST_SetCRS(ST_Point(500000,4982950.4),'EPSG:7791') AS location) TO ` + sqlutil.QuoteLiteral(path) + ` (FORMAT PARQUET)`); err != nil {
		t.Fatal(err)
	}
	for _, override := range []int{0, 25832} {
		ds, err := New("test", Config{Path: path, SRID: override})
		if err != nil {
			t.Fatal(err)
		}
		defer ds.Close()
		info, err := ds.GetLayerInfo(context.Background(), "points")
		want := override
		if want == 0 {
			want = 7791
		}
		if err != nil || info.SRID != want || info.GeometryColumn != "location" {
			t.Fatalf("metadata %+v, %v", info, err)
		}
		p := datasource.QueryParams{Limit: 1, BBox: &datasource.BBox{MinX: 8.999, MinY: 44.999, MaxX: 9.001, MaxY: 45.001}, BBoxSRID: 4326, OutputSRID: 4326}
		rows, err := ds.QueryWKB(context.Background(), "points", p)
		if err != nil || len(rows) != 1 {
			t.Fatalf("WKB: %+v %v", rows, err)
		}
	}
}
