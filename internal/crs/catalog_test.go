package crs

import (
	"math"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		value     string
		id        int
		geo, swap bool
		factor    float64
	}{
		{"https://www.opengis.net/def/crs/EPSG/0/3035", 3035, false, true, 1},
		{"urn:ogc:def:crs:EPSG:6.6:4269", 4269, true, true, 111319.49079327358},
		{"EPSG:2263", 2263, false, false, 1200.0 / 3937},
		{"EPSG:7791", 7791, false, false, 1},
		{"EPSG:25832", 25832, false, false, 1},
		{"EPSG:27700", 27700, false, false, 1},
		{"EPSG:2154", 2154, false, false, 1},
		{"EPSG:4326", 4326, true, true, 111319.49079327358},
	} {
		d, err := Resolve(c.value)
		if err != nil || d.Code != ToEPSG(c.id) || d.URI != ToHTTPURI(c.id) || d.SRID != c.id || d.Geographic != c.geo || d.SwapXY != c.swap || d.Unit == "" || d.Name == "" || math.Abs(d.MetresPerUnit-c.factor) > 1e-8 || d.Area == "" || d.Bounds == [4]float64{} {
			t.Errorf("%s: %+v %v", c.value, d, err)
		}
	}
	for _, v := range []string{"OGC:CRS84", "CRS:84", CRS84URI, "urn:ogc:def:crs:OGC:1.3:CRS84"} {
		d, err := Resolve(v)
		if err != nil || d.SRID != 4326 || d.SwapXY || d.Code != "OGC:CRS84" || d.URI != CRS84URI {
			t.Errorf("%s: %+v %v", v, d, err)
		}
	}
}

func TestRejectInvalidReferences(t *testing.T) {
	for _, v := range []string{"http://opengis.net.example/def/crs/EPSG/0/3035", "https://www.opengis.net/def/crs/EPSG/0/3035#bad", "urn:bad:EPSG::4326", "urn:ogc:def:crs:EPSG::4326:1", "EPSG:-1", "EPSG:+4326", "EPSG:0", "EPSG:4326 +proj=longlat", strings.Repeat("x", 257)} {
		if _, err := Parse(v); err == nil {
			t.Errorf("parsed %q", v)
		}
	}
	for _, v := range []string{"EPSG:4979", "EPSG:4978", "EPSG:7405", "EPSG:99999999", "EPSG:4807", "EPSG:2046"} {
		if _, err := Resolve(v); err == nil {
			t.Errorf("resolved %q", v)
		}
	}
}

func TestSearch(t *testing.T) {
	for _, q := range []string{"2154", "EPSG:2154", "https://www.opengis.net/def/crs/EPSG/0/2154", "lambert-93"} {
		ds, err := Search(q, 0, 20)
		if err != nil || len(ds) == 0 || ds[0].SRID != 2154 {
			t.Errorf("%s: %+v %v", q, ds, err)
		}
	}
	first, err := Search("utm", 0, 100)
	if err != nil || len(first) != 20 {
		t.Fatalf("first page: %d %v", len(first), err)
	}
	second, err := Search("UTM", 19, 2)
	if err != nil || len(second) != 2 || second[0] != first[19] || second[1] == second[0] {
		t.Errorf("second page: %+v %v", second, err)
	}
	if _, err := Search("", -1, 20); err == nil {
		t.Error("accepted negative offset")
	}
	if ds, err := Search("EPSG:99999999", 0, 20); err != nil || len(ds) != 0 {
		t.Errorf("unknown: %+v %v", ds, err)
	}
}

func TestBuiltInDescriptorsMatchLocalCatalog(t *testing.T) {
	entries, err := catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{4326, 3857} {
		got, err := resolveEPSG(id)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if e.id == id {
				want, err := e.descriptor()
				if err != nil || got != want {
					t.Fatalf("EPSG:%d lookup mismatch: %v", id, err)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("EPSG:%d missing from catalog", id)
		}
	}
}
