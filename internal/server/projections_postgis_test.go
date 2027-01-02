package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/identity"
	"github.com/tobilg/neoserver/internal/tiles"
)

// Run against the disposable PostGIS database used by the adapter tests.
// Verify the same point through the public HTTP stack in two different grids.
func TestLiveProjectedPublication(t *testing.T) {
	dsn := os.Getenv("NEOSRV_POSTGIS_SQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostGIS fixture")
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	f := newWorkspaceTestServer(t, false, func(cfg *conf.Config) { cfg.WMS.Enabled = true; cfg.WFS.Enabled = true; cfg.Cache.Enabled = true })
	defer tiles.ReplaceCustomTileMatrixSets(nil)
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	const api = "/base/api/v1/workspaces/one"
	const root = "/base/workspaces/one/"
	call := func(method, path string, data []byte) []byte {
		t.Helper()
		rr := f.request(method, path, string(data), admin, nil)
		if rr.Code < 200 || rr.Code >= 300 || strings.Contains(rr.Body.String(), "ExceptionReport") {
			t.Fatalf("%s %s => %d %.430s", method, path, rr.Code, rr.Body.String())
		}
		return rr.Body.Bytes()
	}
	cfg := db.Config()
	svc, _ := json.Marshal(map[string]any{"name": "pg", "type": "postgis", "enabled": true, "connection_info": map[string]any{"host": cfg.Host, "port": cfg.Port, "database": cfg.Database, "user": cfg.User, "password": cfg.Password, "sslmode": "disable", "schemas": []string{"public"}}})
	call("POST", api+"/services", svc)
	for _, key := range []string{"wms", "wfs", "wmts", "ogcapi"} {
		call("PUT", api+"/settings/"+key, []byte(`{"enabled":true,"public":true}`))
	}
	for _, c := range []struct {
		id                        string
		srid                      int
		lon, lat, x, y, left, top float64
	}{
		{"Italy7791", 7791, 9, 45, 500000, 4982950.400106853, 464000, 5036000},
		{"France2154", 2154, 3, 46.5, 700000, 6600000, 664000, 6636000},
	} {
		table := fmt.Sprintf("public.test_region_%d_%d", c.srid, time.Now().UnixNano())
		if _, err = db.Exec(ctx, "CREATE TABLE "+table+"(id int PRIMARY KEY,geom geometry(Point,4326))"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec(ctx, "DROP TABLE "+table)
		if _, err = db.Exec(ctx, "INSERT INTO "+table+" VALUES (1,ST_SetSRID(ST_Point($1,$2),4326))", c.lon, c.lat); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("points%d", c.srid)
		call("POST", api+"/services/pg/layers", []byte(fmt.Sprintf(`{"public_id":%q,"source_layer":%q,"target_crs":"EPSG:%d","enabled":true,"public":true}`, id, table, c.srid)))
		grid, err := os.ReadFile("../../testing/fixtures/projections/" + c.id + ".json")
		if err != nil {
			t.Fatal(err)
		}
		call("PUT", "/base/api/v1/tile-matrix-sets/"+c.id, grid)
		call("PUT", api+"/settings/ogc-tiles", []byte(fmt.Sprintf(`{"enabled":true,"public":true,"settings":{"tile_matrix_sets":[%q],"vector_tiles":{"enabled":true,"formats":["application/vnd.mapbox-vector-tile"]},"map_tiles":{"enabled":true,"formats":["image/png"]}}}`, c.id)))
		wfs := call("GET", root+"wfs?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES="+id, nil)
		if !bytes.Contains(wfs, []byte(fmt.Sprint(c.srid))) || !bytes.Contains(wfs, []byte(fmt.Sprintf("%.0f", c.x))) {
			t.Fatalf("incorrect WFS default %.1300s", wfs)
		}
		items := call("GET", root+"ogc/collections/"+id+"/items?crs=EPSG:"+fmt.Sprint(c.srid), nil)
		var fc struct {
			Features []struct {
				Geometry struct{ Coordinates []float64 }
			}
		}
		if err = json.Unmarshal(items, &fc); err != nil || len(fc.Features) != 1 {
			t.Fatalf("feature response %.400s", items)
		}
		xy := fc.Features[0].Geometry.Coordinates
		if len(xy) != 2 || math.Hypot(xy[0]-c.x, xy[1]-c.y) > 0.05 {
			t.Fatal(c.id, xy)
		}
		base := root + "ogc-tiles/collections/" + id
		raw := call("GET", base+"/tiles/"+c.id+"/2/1/1", nil)
		layers, err := mvt.Unmarshal(raw)
		if err != nil || len(layers) != 1 || len(layers[0].Features) != 1 {
			t.Fatalf("MVT %v %.100s", err, raw)
		}
		pt := layers[0].Features[0].Geometry.(orb.Point)
		if math.Abs(pt[0]-(c.x-c.left)*4096/64000) > 1 || math.Abs(pt[1]-(c.top-c.y)*4096/64000) > 1 {
			t.Fatal("MVT coordinates", pt)
		}
		mapTile := call("GET", base+"/map/tiles/"+c.id+"/2/1/1", nil)
		wmts := call("GET", root+"wmts/1.0.0/"+id+"/default/"+c.id+"/2/1/1.png", nil)
		if !bytes.Equal(mapTile, wmts) {
			t.Fatal(c.id, "WMTS and OGC map tile disagree")
		}
		wms := call("GET", root+fmt.Sprintf("wms?SERVICE=WMS&VERSION=1.3.0&REQUEST=GetMap&LAYERS=%s&STYLES=&CRS=EPSG:%d&BBOX=%.0f,%.0f,%.0f,%.0f&WIDTH=256&HEIGHT=256&TRANSPARENT=TRUE&FORMAT=image/png", id, c.srid, c.left, c.top-64000, c.left+64000, c.top), nil)
		for _, image := range [][]byte{wms, mapTile} {
			img, err := png.Decode(bytes.NewReader(image))
			if err != nil {
				t.Fatalf("%v: %.350s", err, image)
			}
			_, _, _, alpha := img.At(int((c.x-c.left)/250), int((c.top-c.y)/250)).RGBA()
			if alpha == 0 {
				t.Fatal(c.id, "point missing from expected pixel")
			}
		}
	}
}
