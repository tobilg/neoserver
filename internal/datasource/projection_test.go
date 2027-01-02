package datasource

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/filter"
	"github.com/tobilg/neoserver/internal/projection"
)

func TestProjectionControls(t *testing.T) {
	data, err := os.ReadFile("../../testing/fixtures/projections/controls.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			SourceSRID int `json:"source_srid"`
			SRID       int
			Operation  string
			Input, XY  [][2]float64
			Tolerance  float64
		}
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("LOAD spatial"); err != nil {
		t.Fatal(err)
	}
	if err := RestrictDuckDBAccess(db, nil, nil); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if len(fixture.Cases) < 7 {
		t.Fatal("missing controls")
	}
	for _, c := range fixture.Cases {
		if c.Operation != "offline" {
			continue
		}
		actual, err := crs.ControlPoints(c.SourceSRID, c.SRID, c.Input, true)
		if err != nil {
			t.Fatal(err)
		}
		for i, pt := range actual {
			if math.Hypot(pt[0]-c.XY[i][0], pt[1]-c.XY[i][1]) > c.Tolerance {
				t.Errorf("EPSG:%d to EPSG:%d control %d: got %v, want %v within %g", c.SourceSRID, c.SRID, i, pt, c.XY[i], c.Tolerance)
			}
		}
		p := projection.Probe{Source: c.SourceSRID, Target: c.SRID}
		a, err := VerifyDuckDBProjection(ctx, db, p)
		if err != nil {
			t.Errorf("DuckDB %d: %v", c.SRID, err)
			continue
		}
		b, err := VerifyDuckDBProjection(ctx, db, p)
		if err != nil || a != b || a == "" {
			t.Errorf("unstable fingerprint %q %q %v", a, b, err)
		}
		if _, err := VerifyRasterProjection(ctx, p); err != nil {
			t.Errorf("GDAL %d: %v", c.SRID, err)
		}
	}
}

func TestProjectionWrappedControlArea(t *testing.T) {
	wrapped := [4]float64{167, 14, -40, 86}
	for _, tc := range []struct {
		name       string
		area, want [4]float64
	}{
		{"New York", [4]float64{-75, 40, -72, 42}, [4]float64{-75, 40, -72, 42}},
		{"east", [4]float64{165, 12, 175, 20}, [4]float64{167, 14, 175, 20}},
		{"both wrap", [4]float64{170, 15, -150, 88}, [4]float64{-180, 15, -150, 86}},
		{"longitude gap", [4]float64{0, 40, 5, 45}, [4]float64{}},
		{"latitude gap", [4]float64{-75, 0, -72, 10}, [4]float64{}},
	} {
		for _, pair := range [][2][4]float64{{wrapped, tc.area}, {tc.area, wrapped}} {
			got, err := commonControlArea(pair[0], pair[1])
			if got != tc.want || (err != nil) != (tc.want == [4]float64{}) {
				t.Errorf("%s: got %v, %v; want %v", tc.name, got, err, tc.want)
			}
		}
	}
}

func TestProjectionRefusal(t *testing.T) {
	ctx := context.Background()
	p := projection.Probe{Source: 4326, Target: 7791, Bounds: [4]float64{-74, 40, -73, 41}}
	if _, err := VerifyRasterProjection(ctx, p); err == nil {
		t.Error("out of area")
	}
	p.Bounds = [4]float64{8, 44, 10, 46}
	p.Write = true
	if _, err := VerifyDuckDBProjection(ctx, nil, p); err == nil {
		t.Error("write allowed")
	}
	calls := 0
	_, err := CheckProjection(ctx, p, func(_ context.Context, s, d int, pts [][2]float64) (string, [][2]float64, error) {
		calls++
		out, err := crs.ControlPoints(s, d, pts, true)
		if err == nil && calls == 2 {
			out[0][0] += 0.0001
		}
		return "fake", out, err
	})
	if err == nil || calls != 2 {
		t.Fatalf("missed inverse disagreement: %v %d", err, calls)
	}
	p.Write = false
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := VerifyRasterProjection(cancelled, p); err == nil {
		t.Error("cancelled")
	}
}

func TestCurvedCandidateAndRefinement(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("LOAD spatial"); err != nil {
		t.Fatal(err)
	}
	// The point on the central meridian is below the straight line joining
	// the transformed southern corners. The second point falls inside the
	// native envelope, but outside the geographic query.
	bbox := &BBox{MinX: 7, MinY: 45, MaxX: 11, MaxY: 46}
	predicate, args, next, err := DuckDBBBoxPredicate("geom", 7791, 4326, 1, bbox)
	if err != nil || next != 2 || len(args) != 1 {
		t.Fatalf("%s %v", predicate, args)
	}
	var ids string
	err = db.QueryRow(`SELECT string_agg(id,',') FROM (
 SELECT id,ST_Transform(ST_Point(x,y),'EPSG:4326','EPSG:7791',always_xy:=true) AS geom
 FROM (VALUES ('in',9.0,45.001),('out',10.98,44.999)) pts(id,x,y)
 ) AS t WHERE `+predicate, args...).Scan(&ids)
	if err != nil || ids != "in" {
		t.Fatalf("got %q %v SQL %s", ids, err, predicate)
	}
	sqlText, _, _, err := BBoxPredicate(SQLPostGIS, "t.geom", 7791, 4326, 1, bbox)
	if err != nil || !strings.Contains(sqlText, "ST_Intersects(t.geom, ST_Transform(ST_GeomFromText($1,4326), 7791)") {
		t.Error(sqlText)
	}
}

func TestProjectionDatumAgreement(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("LOAD spatial"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{2263, 27700} {
		p := projection.Probe{Source: 4326, Target: id}
		if id == 27700 {
			p.Bounds = [4]float64{-0.1, 51.5, -0.1, 51.5}
		}
		fp, err := VerifyDuckDBProjection(context.Background(), db, p)
		if err != nil {
			if fp != "" || !strings.Contains(ProjectionReason(err), "differs from non-ballpark") {
				t.Fatalf("unexpected result: %v", err)
			}
			t.Log(ProjectionReason(err))
		} else {
			t.Logf("EPSG:%d passes on this installation", id)
		}
	}
}

func TestNonlinearBBoxAndCQLAgree(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("LOAD spatial"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		source, input int
		bbox          BBox
		in, out       string
	}{
		{25832, 4326, BBox{6, 50, 12, 51}, "POINT(500000 5539742.549)", "POINT(500000 5538500)"},
		{4326, 25832, BBox{499950, 5538581, 500050, 5538681}, "LINESTRING(6 50,12 50)", "LINESTRING(6 49.99,12 49.99)"},
		{4326, 32632, BBox{499950, 5538581, 500050, 5538681}, "LINESTRING(6 50,12 50)", "LINESTRING(6 49.99,12 49.99)"},
	} {
		b := tc.bbox
		check := func(predicate string, args []any, _ int, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			var ids string
			err = db.QueryRow(`SELECT string_agg(id,',') FROM (SELECT id,ST_GeomFromText(wkt) AS geom FROM (VALUES ('in','`+tc.in+`'),('out','`+tc.out+`')) pts(id,wkt)) AS t WHERE `+predicate, args...).Scan(&ids)
			if err != nil || ids != "in" {
				t.Fatalf("EPSG:%d filter EPSG:%d got %q %v SQL %s", tc.source, tc.input, ids, err, predicate)
			}
		}
		check(DuckDBBBoxPredicate("geom", tc.source, tc.input, 1, &b))
		cql := fmt.Sprintf("S_INTERSECTS(geom,BBOX(%g,%g,%g,%g))", b.MinX, b.MinY, b.MaxX, b.MaxY)
		check(filter.CompileForDuckDB(cql, filter.DuckDBOptions{SourceSRID: tc.source, FilterSRID: tc.input}))
		sqlText, args, _, err := filter.Compile(cql, filter.Options{SourceSRID: tc.source, FilterSRID: tc.input})
		if err != nil || !strings.Contains(sqlText, `ST_Intersects("geom",ST_Transform(`) || strings.Count(args[0].(string), ",") <= 4 {
			t.Fatalf("%s %v", sqlText, err)
		}
	}
}

func BenchmarkProjectedBBox(b *testing.B) {
	for _, tc := range []struct {
		source, input int
		box           BBox
	}{
		{4326, 4326, BBox{6, 50, 12, 51}}, {25832, 4326, BBox{6, 50, 12, 51}}, {4326, 25832, BBox{499950, 5538581, 500050, 5538681}},
	} {
		b.Run(fmt.Sprintf("%d_to_%d", tc.input, tc.source), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, _, err := DuckDBBBoxPredicate("geom", tc.source, tc.input, 1, &tc.box); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestProjectedBBoxUsesNativeSpatialIndex(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`LOAD spatial;
 CREATE TABLE features AS SELECT i,ST_Point(i/1000., 50) geom FROM range(100000) t(i);
 CREATE INDEX features_geom ON features USING RTREE (geom)`); err != nil {
		t.Fatal(err)
	}
	b := BBox{499950, 5538581, 500050, 5538681}
	predicate, args, _, err := DuckDBBBoxPredicate("geom", 4326, 25832, 1, &b)
	if err != nil {
		t.Fatal(err)
	}
	var key, plan string
	if err = db.QueryRow("EXPLAIN SELECT i FROM features WHERE "+predicate, args...).Scan(&key, &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "RTREE_INDEX_SCAN") {
		t.Fatalf("expected native index scan: %s", plan)
	}
}

// BenchmarkProjectionSQL isolates a single vectorized output expression from
// file access, feature encoding, HTTP and caching. Keep the points in a table
// so the optimizer cannot constant-fold the transformation.
func BenchmarkProjectionSQL(b *testing.B) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`LOAD spatial;
 CREATE TABLE positions AS SELECT i, ST_Point(8.55+(i%10)/10.0,44.55+floor(i/10)/10.0) AS geom FROM range(100) t(i)`); err != nil {
		b.Fatal(err)
	}
	for _, target := range []int{4326, 3857, 7791} {
		b.Run(fmt.Sprintf("EPSG%d", target), func(b *testing.B) {
			expr := "geom"
			if target != 4326 {
				expr = fmt.Sprintf("ST_Transform(geom, 'EPSG:4326', 'EPSG:%d', always_xy := true)", target)
			}
			q := "SELECT count(*),sum(ST_X(pt)),sum(ST_Y(pt)) FROM (SELECT " + expr + " AS pt FROM positions)"
			run := func() {
				var count int
				var x, y float64
				if err := db.QueryRowContext(b.Context(), q).Scan(&count, &x, &y); err != nil {
					b.Fatal(err)
				}
				if count != 100 || math.IsNaN(x+y) || math.IsInf(x+y, 0) {
					b.Fatal(count, x, y)
				}
			}
			run()
			b.ReportAllocs()
			for b.Loop() {
				run()
			}
		})
	}
}
