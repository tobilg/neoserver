package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/airbusgeo/godal"
	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/identity"
)

// Check georeferencing and pixel values on the actual encoded response.
// A presentation target alone must never silently resample a coverage.
func TestProjectionCoverageRoundTrip(t *testing.T) {
	f := newWorkspaceTestServer(t, false, func(cfg *conf.Config) { cfg.WCS.Enabled = true })
	path := filepath.Join(f.root, "footprint.tif")
	src, err := godal.Create(godal.GTiff, path, 1, godal.Byte, 5, 5)
	if err != nil {
		t.Fatal(err)
	}
	srs, err := godal.NewSpatialRefFromEPSG(4326)
	if err != nil {
		t.Fatal(err)
	}
	defer srs.Close()
	if err = src.SetSpatialRef(srs); err != nil {
		t.Fatal(err)
	}
	if err = src.SetGeoTransform([6]float64{8.975, 0.01, 0, 45.025, 0, -0.01}); err != nil {
		t.Fatal(err)
	}
	pixels := make([]byte, 25)
	for i := range pixels {
		pixels[i] = byte(i + 1)
	}
	if err = src.Bands()[0].Write(0, 0, pixels, 5, 5); err != nil {
		t.Fatal(err)
	}
	if err = src.Close(); err != nil {
		t.Fatal(err)
	}
	admin := &identity.Identity{Subject: "publisher", Roles: map[string]string{"*": "super_admin"}}
	const api = "/base/api/v1/workspaces/one"
	const coverage = api + "/services/files/coverages"
	call := func(method, url, body string, status int) []byte {
		t.Helper()
		rr := f.request(method, url, body, admin, nil)
		if rr.Code != status {
			t.Fatalf("%s %s => %d, want %d: %.500s", method, url, rr.Code, status, rr.Body.String())
		}
		return rr.Body.Bytes()
	}
	call("PUT", api+"/settings/wcs", `{"enabled":true,"public":true,"extensions":["crs"],"allowed_output_crs":["EPSG:7791"]}`, 200)
	call("POST", api+"/services", fmt.Sprintf(`{"name":"files","type":"rasterfile","connection_info":{"path":%q},"enabled":true}`, path), 201)
	call("POST", coverage, `{"source_coverage":"raster","public_id":"terrain","public":true,"target_crs":"EPSG:7791"}`, 201)
	for _, version := range []string{"2.0.1", "2.1.0"} {
		base := "/base/workspaces/one/wcs?SERVICE=WCS&VERSION=" + version + "&REQUEST=GetCoverage&COVERAGEID=terrain&FORMAT=image/tiff"
		for _, code := range []string{"4326", "7791"} {
			url := base
			if code != "4326" {
				url += "&OUTPUTCRS=EPSG:" + code
			}
			data := call("GET", url, "", 200)
			dst := filepath.Join(f.root, version+"-"+code+".tif")
			if err = os.WriteFile(dst, data, 0600); err != nil {
				t.Fatal(err)
			}
			ds, err := godal.Open(dst)
			if err != nil {
				t.Fatalf("%v: %.250s", err, data)
			}
			defer ds.Close()
			if got := ds.SpatialRef().AuthorityCode(""); got != code {
				t.Fatalf("%s expected %s, got %s", version, code, got)
			}
			size := ds.Structure()
			gt, err := ds.GeoTransform()
			if err != nil || gt[1] <= 0 || gt[5] >= 0 {
				t.Fatal(gt, err)
			}
			if code == "7791" {
				if !(gt[0] < 500000 && gt[0]+float64(size.SizeX)*gt[1] > 500000 && gt[3] > 4982950.4 && gt[3]+float64(size.SizeY)*gt[5] < 4982950.4) {
					t.Fatalf("projected control outside grid: %v", gt)
				}
			} else if size.SizeX != 5 || size.SizeY != 5 {
				t.Fatal("native size changed")
			}
			var center = [1]byte{}
			if err = ds.Bands()[0].Read(size.SizeX/2, size.SizeY/2, center[:], 1, 1); err != nil || center[0] != 13 {
				t.Fatalf("%s %s center %v %v", version, code, center, err)
			}
		}
	}
}
