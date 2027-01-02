package vectorfile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestLocalGeoJSONSRID(t *testing.T) {
	const named = `"crs":{"type":"name","properties":{"name":"urn:ogc:def:crs:EPSG::32632"}}`
	const nested = `"features":[{"type":"Feature","properties":{"crs":"EPSG:3035","text":"escaped \"},] {"},"geometry":null}]`
	for _, tc := range []struct {
		name, body string
		srid       int
		origin     string
	}{
		{"absent", nested, 4326, "format_default"},
		{"named", named + "," + nested, 32632, "metadata"},
		{"after features", nested + "," + named, 32632, "metadata"},
		{"legacy code", `"features":[],"crs":{"type":"EPSG","properties":{"code":3857}}`, 3857, "metadata"},
		{"escaped key", `"c\u0072s":{"type":"name","properties":{"name":"urn:ogc:def:crs:OGC:1.3:CRS84"}},"features":[]`, 4326, "metadata"},
		{"null", `"crs":null,"features":[]`, 0, "unknown"},
		{"link", `"crs":{"type":"link","properties":{"href":"https://example.invalid"}},"features":[]`, 0, "unknown"},
		{"large feature", `"features":[{"properties":{"text":"` + strings.Repeat("x", 130000) + `"}}],` + named, 32632, "metadata"},
		{"oversized declaration", `"crs":{"type":"name","properties":{"name":"` + strings.Repeat("x", 10000) + `"}}`, 0, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := `{"type":"FeatureCollection",` + tc.body + "}"
			srid, origin := geoJSONSRID(context.Background(), iotest.OneByteReader(strings.NewReader(data)))
			if srid != tc.srid || origin != tc.origin {
				t.Fatalf("got %d %s", srid, origin)
			}
		})
	}
}

func TestGeoJSONSRIDPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example.json")
	if err := os.WriteFile(path, []byte(`{"type":"FeatureCollection","crs":{"type":"name","properties":{"name":"EPSG:3035"}},"features":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	ds := &DataSource{cfg: Config{Path: path}, format: detectFormat(path)}
	if id, origin := ds.detectSRID(context.Background(), "example"); id != 3035 || origin != "metadata" {
		t.Fatalf("got %d %s", id, origin)
	}
	ds.cfg.SRID = 4326
	if id, origin := ds.detectSRID(context.Background(), "example"); id != 4326 || origin != "override" {
		t.Fatalf("got %d %s", id, origin)
	}
}
