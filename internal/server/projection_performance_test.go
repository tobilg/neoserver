package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/identity"
)

// BenchmarkWarmPublication includes routing, authorization, workspace leasing,
// cache validation and writing the response, independent of loopback scheduling.
func BenchmarkWarmPublication(b *testing.B) {
	f := newWorkspaceTestServer(b, false, func(c *conf.Config) { c.Cache.Enabled = true })
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	setup := func(method, path, body string) {
		b.Helper()
		rr := f.request(method, "/base/api/v1/workspaces/one"+path, body, admin, nil)
		if rr.Code/100 != 2 {
			b.Fatalf("%s: %d %.500s", path, rr.Code, rr.Body.String())
		}
	}
	setup("PUT", "/settings/ogcapi", `{"enabled":true,"public":true}`)
	setup("PUT", "/settings/ogc-tiles", `{"enabled":true,"public":true,"settings":{"tile_matrix_sets":["WebMercatorQuad"],"vector_tiles":{"enabled":true,"formats":["application/vnd.mapbox-vector-tile"]},"map_tiles":{"enabled":true,"formats":["image/png"]}}}`)
	for _, name := range []string{"points", "archive"} {
		var data []byte
		kind, ext := "vectorfile", ".geojson"
		if name == "points" {
			features := make([]string, 100)
			for i := range features {
				features[i] = fmt.Sprintf(`{"type":"Feature","properties":{"id":%d},"geometry":{"type":"Point","coordinates":[%f,%f]}}`, i+1, 8.55+float64(i%10)/10, 44.55+float64(i/10)/10)
			}
			data = []byte(`{"type":"FeatureCollection","features":[` + strings.Join(features, ",") + `]}`)
		} else {
			var err error
			data, err = os.ReadFile("../../testing/fixtures/tilearchives/sample.pmtiles")
			if err != nil {
				b.Fatal(err)
			}
			kind, ext = "pmtiles", ".pmtiles"
		}
		file := filepath.Join(f.root, name+ext)
		if err := os.WriteFile(file, data, 0600); err != nil {
			b.Fatal(err)
		}
		setup("POST", "/services", fmt.Sprintf(`{"name":%q,"type":%q,"connection_info":{"path":%q},"enabled":true}`, name, kind, file))
	}
	setup("POST", "/services/points/layers", `{"source_layer":"points","public_id":"points","public":true}`)
	setup("POST", "/services/archive/tile-archive", `{"public_id":"archive","public":true,"enabled":true,"allowed_roles":[]}`)
	for _, tc := range []struct{ name, path string }{
		{"features", "ogc/collections/points/items?limit=100"},
		{"metadata", "ogc/collections"},
		{"archive", "ogc-tiles/collections/archive/tiles/WebMercatorQuad/4/5/8"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			url := "/base/workspaces/one/" + tc.path
			request := func() string {
				rr := f.request("GET", url, "", nil, nil)
				if rr.Code != 200 || rr.Body.Len() == 0 {
					b.Fatalf("%d %.300s", rr.Code, rr.Body.String())
				}
				return rr.Header().Get("X-Cache")
			}
			deadline := time.Now().Add(time.Second)
			for request() != "HIT" && tc.name != "archive" {
				if time.Now().After(deadline) {
					b.Fatal("response not cached")
				}
				time.Sleep(time.Millisecond)
			}
			b.ReportAllocs()
			for b.Loop() {
				request()
			}
		})
	}
}
