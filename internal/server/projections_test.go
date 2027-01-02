package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/identity"
	"github.com/tobilg/neoserver/internal/tiles"
	"github.com/tobilg/neoserver/internal/workspace"
)

func TestUnknownSourcePublicationRequiresNativeSRID(t *testing.T) {
	f := newWorkspaceTestServer(t, false)
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	const stores = "/base/api/v1/workspaces/one/services"
	path := filepath.Join(f.root, "unknown.geojson")
	data := `{"type":"FeatureCollection","crs":null,"features":[{"type":"Feature","properties":{"name":"first"},"geometry":{"type":"Point","coordinates":[9,45]}}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, override string
		status         int
	}{
		{"undeclared", "", 422},
		{"declared", `,"srid":4326`, 201},
	} {
		body := fmt.Sprintf(`{"name":%q,"type":"vectorfile","connection_info":{"path":%q%s},"enabled":true}`, tc.name, path, tc.override)
		if rr := f.request("POST", stores, body, admin, nil); rr.Code != 201 {
			t.Fatalf("create store %s: %d %s", tc.name, rr.Code, rr.Body.String())
		}
		rr := f.request("POST", stores+"/"+tc.name+"/layers", `{"source_layer":"unknown","public_id":"parcels","public":true,"target_crs":"EPSG:7791"}`, admin, nil)
		if rr.Code != tc.status || (tc.status == 422 && !strings.Contains(rr.Body.String(), "native srid")) {
			t.Fatalf("publish %s: %d %s", tc.name, rr.Code, rr.Body.String())
		}
	}
}

// Exercise the encrypted catalog, HTTP boundary, GDAL file adapter and
// published snapshots together. Coordinates are offline reference controls.
func TestProjectionPublicationAndReload(t *testing.T) {
	f := newWorkspaceTestServer(t, false)
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	viewer := &identity.Identity{Subject: "viewer", Roles: map[string]string{f.one.ID: "editor"}}
	const api = "/base/api/v1/workspaces/one"
	const layerPath = api + "/services/files/layers"
	const policy = api + "/settings/projections"
	const items = "/base/workspaces/one/ogc/collections/parcels/items"
	const regional = items + "?crs=http://www.opengis.net/def/crs/EPSG/0/7791"
	do := func(method, path, data string, who *identity.Identity, status int) *httptest.ResponseRecorder {
		t.Helper()
		rr := f.request(method, path, data, who, nil)
		if rr.Code != status {
			t.Fatalf("%s %s => %d, want %d: %.500s", method, path, rr.Code, status, rr.Body.String())
		}
		return rr
	}
	do("GET", policy, "", viewer, 403)
	do("GET", api+"/projections?q=7791", "", viewer, 403)
	path := filepath.Join(f.root, "points.geojson")
	data := `{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"name":"first"},"geometry":{"type":"Point","coordinates":[9,45]}}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	do("POST", api+"/services", fmt.Sprintf(`{"name":"files","type":"vectorfile","connection_info":{"path":%q},"enabled":true}`, path), admin, 201)
	do("POST", layerPath, `{"source_layer":"points","public_id":"parcels","public":true,"target_crs":"EPSG:999999"}`, admin, 422)
	created := do("POST", layerPath, `{"source_layer":"points","public_id":"parcels","public":true,"target_crs":"EPSG:7791"}`, admin, 201)
	var layer struct {
		ID     string `json:"id"`
		Target string `json:"target_crs"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &layer); err != nil || layer.Target != "EPSG:7791" {
		t.Fatal(created.Body.String())
	}
	check := func(url string, x, y float64) {
		t.Helper()
		rr := do("GET", url, "", admin, 200)
		var fc struct {
			Features []struct {
				Geometry struct{ Coordinates []float64 }
			}
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &fc); err != nil || len(fc.Features) != 1 {
			t.Fatal(rr.Body.String())
		}
		xy := fc.Features[0].Geometry.Coordinates
		if len(xy) != 2 || math.Abs(xy[0]-x) > 0.01 || math.Abs(xy[1]-y) > 0.01 {
			t.Fatalf("incorrect coordinates %v", xy)
		}
		if url == regional && !strings.Contains(rr.Header().Get("Content-Crs"), "7791") {
			t.Fatal(rr.Header())
		}
	}
	check(items, 9, 45)
	check(regional, 500000, 4982950.400106853)
	do("PUT", layerPath+"/"+layer.ID, `{"title":"Renamed"}`, admin, 200)
	if err := f.srv.registry.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(regional, 500000, 4982950.400106853)
	var review workspace.ProjectionReview
	if err := json.Unmarshal(do("GET", policy, "", admin, 200).Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"revision":%d,"preferred_read_crs":"EPSG:25832"}`, review.Revision)
	do("PUT", policy, body, admin, 200)
	do("PUT", policy, body, admin, 409)
	check(regional, 500000, 4982950.400106853)
	cleared := do("PUT", layerPath+"/"+layer.ID, `{"target_crs":null}`, admin, 200)
	if !strings.Contains(cleared.Body.String(), `"target_srid":25832`) {
		t.Fatal(cleared.Body.String())
	}
	check(items, 9, 45)
	// A workspace publisher can select an existing grid. Definition edits
	// and impact reports across workspaces require a global administrator.
	publisher := &identity.Identity{Subject: "publisher", Roles: map[string]string{f.one.ID: "admin"}}
	const grids = "/base/api/v1/tile-matrix-sets"
	grid, err := os.ReadFile("../../testing/fixtures/projections/Italy7791.json")
	if err != nil {
		t.Fatal(err)
	}
	defer tiles.ReplaceCustomTileMatrixSets(nil)
	do("POST", grids+"/validate", string(grid), publisher, 403)
	do("PUT", grids+"/Italy7791?revision=0", string(grid), admin, 200)
	available := do("GET", api+"/tile-matrix-sets?available=true", "", publisher, 200)
	enabled := do("GET", api+"/tile-matrix-sets", "", publisher, 200)
	if !strings.Contains(available.Body.String(), "Italy7791") || strings.Contains(enabled.Body.String(), "Italy7791") {
		t.Fatal("available grid was hidden or enabled without consent")
	}
	settings := `{"enabled":true,"public":true,"settings":{"tile_matrix_sets":["Italy7791"],"vector_tiles":{"enabled":true,"formats":["application/vnd.mapbox-vector-tile"]},"map_tiles":{"enabled":true,"formats":["image/png"]}}}`
	do("PUT", api+"/settings/ogc-tiles", strings.ReplaceAll(settings, "Italy7791", "Absent"), publisher, 422)
	do("PUT", api+"/settings/ogc-tiles", settings, publisher, 200)
	do("DELETE", grids+"/Italy7791", "", admin, 409)
	if err = f.srv.registry.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := f.srv.registry.GetByID(f.one.ID)
	plan := snapshot.GetResource("parcels").ProjectionPlan()
	if !plan.AllowsGrid(7791) || plan.AllowsRead(7791) || plan.AllowsWrite(7791) {
		t.Fatalf("wrong permissions after reload: %+v", plan)
	}
	tile := do("GET", "/base/workspaces/one/ogc-tiles/collections/parcels/tiles/Italy7791/2/1/1", "", nil, 200)
	if tile.Body.Len() == 0 {
		t.Fatal("missing regional vector tile after reload")
	}
	other := do("GET", "/base/api/v1/workspaces/two/settings/projections", "", admin, 200)
	if strings.Contains(other.Body.String(), "parcels") {
		t.Fatal("cross-workspace disclosure")
	}
}

// The repository fixtures share one point (8 E, 51 N). The projected
// reference comes from cs2cs EPSG:4326 EPSG:25832 with offline PROJ 9.9.
func TestProjectedFilePublicationsAgree(t *testing.T) {
	f := newWorkspaceTestServer(t, false)
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	const api = "/base/api/v1/workspaces/one/services"
	call := func(method, path, data string) []byte {
		t.Helper()
		rr := f.request(method, path, data, admin, nil)
		if rr.Code < 200 || rr.Code >= 300 {
			t.Fatalf("%s %s => %d %.420s", method, path, rr.Code, rr.Body.String())
		}
		return rr.Body.Bytes()
	}
	for _, source := range []struct{ name, kind, file, options string }{
		{"parquet", "geoparquet", "runtime-points.parquet", `,"geometry_column":"geom","id_column":"id"`},
		{"features", "vectorfile", "runtime-points.geojson", ""},
		{"data", "duckdb", "runtime-points.duckdb", `,"read_only":true,"srid":4326`},
	} {
		body, err := os.ReadFile("../../testing/fixtures/vector/" + source.file)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(f.root, source.file)
		if err = os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		call("POST", api, fmt.Sprintf(`{"name":%q,"type":%q,"enabled":true,"connection_info":{"path":%q%s}}`, source.name, source.kind, path, source.options))
		svc := api + "/" + source.name
		found := call("POST", svc+"/discover", "{}")
		var list struct{ Layers []struct{ Name string } }
		if err = json.Unmarshal(found, &list); err != nil || len(list.Layers) == 0 {
			t.Fatal(string(found), err)
		}
		publish := func(id, fields string) {
			t.Helper()
			call("POST", svc+"/layers", fmt.Sprintf(`{"public_id":%q,"public":true,"target_crs":"EPSG:25832",%s}`, id, fields))
			for _, query := range []string{"", "&bbox=429830,5650300,429832,5650302&bbox-crs=EPSG:25832"} {
				result := call("GET", "/base/workspaces/one/ogc/collections/"+id+"/items?crs=EPSG:25832"+query, "")
				var fc struct {
					Features []struct {
						Geometry struct{ Coordinates []float64 }
					}
				}
				if err := json.Unmarshal(result, &fc); err != nil || len(fc.Features) != 1 {
					t.Fatalf("%s %s %s", id, query, result)
				}
				xy := fc.Features[0].Geometry.Coordinates
				if len(xy) != 2 || math.Hypot(xy[0]-429831.13849, xy[1]-5650300.78652) > 0.05 {
					t.Fatal(id, xy)
				}
			}
		}
		publish(source.name, fmt.Sprintf(`"source_layer":%q`, list.Layers[0].Name))
		if source.kind == "duckdb" {
			publish("derived", `"sql_view":{"sql":"SELECT id, name, geom FROM points","geometry_column":"geom","geometry_type":"Point","srid":4326,"id_column":"id"}`)
		}
	}
}

// A grid-only edit must leave both coordinate conventions and query results
// intact. Exercise the real datasource, management routes and public handlers.
func TestRegionalGridPreservesFeatureRequests(t *testing.T) {
	f := newWorkspaceTestServer(t, false, func(cfg *conf.Config) { cfg.WMS.Enabled = true; cfg.WFS.Enabled = true })
	defer tiles.ReplaceCustomTileMatrixSets(nil)
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	const api = "/base/api/v1/workspaces/one"
	const public = "/base/workspaces/one/"
	call := func(method, path, body string) string {
		t.Helper()
		res := f.request(method, path, body, admin, nil)
		if res.Code/100 != 2 || strings.Contains(res.Body.String(), "ExceptionReport") {
			t.Fatalf("%s %s => %d %.400s", method, path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	for _, name := range []string{"wms", "wfs", "ogcapi"} {
		call("PUT", api+"/settings/"+name, `{"enabled":true,"public":true}`)
	}
	for _, item := range []struct {
		name, point string
		srid        int
	}{{"geo", "[9,45]", 4326}, {"utm", "[500000,5539742.549]", 25832}} {
		file := filepath.Join(f.root, item.name+".geojson")
		data := fmt.Sprintf(`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"name":"first"},"geometry":{"type":"Point","coordinates":%s}}]}`, item.point)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		call("POST", api+"/services", fmt.Sprintf(`{"name":%q,"type":"vectorfile","connection_info":{"path":%q,"srid":%d},"enabled":true}`, item.name, file, item.srid))
		call("POST", api+"/services/"+item.name+"/layers", fmt.Sprintf(`{"source_layer":%q,"public_id":%q,"public":true}`, item.name, item.name))
	}
	verify := func() {
		t.Helper()
		if result := call("GET", public+"wms?SERVICE=WMS&VERSION=1.3.0&REQUEST=GetMap&LAYERS=geo&STYLES=&CRS=EPSG:25832&BBOX=499000,4982000,501000,4984000&WIDTH=128&HEIGHT=128&FORMAT=image/png", ""); !strings.HasPrefix(result, "\x89PNG") {
			t.Fatalf("%.200s", result)
		}
		for _, query := range []string{"BBOX=8,44,10,46,CRS:84", "BBOX=8,44,10,46,CRS84", "SRSNAME=EPSG:3857&FILTER=" + url.QueryEscape("S_INTERSECTS(geom,BBOX(1000000,5620000,1003000,5623000))")} {
			result := call("GET", public+"wfs?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=geo&"+query, "")
			if !strings.Contains(result, `numberReturned="1"`) {
				t.Fatal(query, result)
			}
		}
		const collection = public + "ogc/collections/utm"
		var meta struct {
			StorageCRS string `json:"storageCrs"`
		}
		if err := json.Unmarshal([]byte(call("GET", collection, "")), &meta); err != nil || !strings.HasSuffix(meta.StorageCRS, "/25832") {
			t.Fatal(meta, err)
		}
		for _, query := range []string{"bbox=6,50,12,51", "filter=" + url.QueryEscape("S_INTERSECTS(geom,BBOX(6,50,12,51))"), "filter=" + url.QueryEscape("S_INTERSECTS(geom,ENVELOPE(6,50,12,51))")} {
			var fc struct {
				NumberMatched int
				Features      []struct{ Properties struct{ Name string } }
			}
			data := call("GET", collection+"/items?"+query, "")
			if err := json.Unmarshal([]byte(data), &fc); err != nil || fc.NumberMatched != 1 || len(fc.Features) != 1 || fc.Features[0].Properties.Name != "first" {
				t.Fatal(query, data, err)
			}
		}
	}
	verify()
	grid, err := os.ReadFile("../../testing/fixtures/projections/Italy7791.json")
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/base/api/v1/tile-matrix-sets/Italy7791?revision=0", string(grid))
	call("PUT", api+"/settings/ogc-tiles", `{"enabled":true,"public":true,"settings":{"tile_matrix_sets":["WebMercatorQuad","Italy7791"],"map_tiles":{"enabled":true,"formats":["image/png"]}}}`)
	verify()
}
