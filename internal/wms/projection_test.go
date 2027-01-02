package wms

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/sld"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

type projectionRaster struct {
	wmsCoverageSource
	requests []datasource.CoverageRenderRequest
}

func (s *projectionRaster) RenderCoverage(ctx context.Context, id string, r datasource.CoverageRenderRequest) (*datasource.CoverageRenderGrid, error) {
	s.requests = append(s.requests, r)
	return s.wmsCoverageSource.RenderCoverage(ctx, id, r)
}

func TestManagedWMSMapAndIdentify(t *testing.T) {
	h, ws := rasterWMSFixture()
	svc, cov := ws.GetCoverage("elevation")
	source := &projectionRaster{}
	svc.CoverageSource = source
	cov.Projection = &projection.Plan{Native: 4326, Read: []int{3035}, Fingerprint: "a"}
	const q = "/wms?SERVICE=WMS&VERSION=1.3.0&STYLES=&CRS=EPSG:3035&BBOX=3200000,4300000,3200100,4300100&WIDTH=10&HEIGHT=10&FORMAT=image/png"
	req := httptest.NewRequest("GET", q+"&REQUEST=GetMap&LAYERS=elevation", nil)
	parsed, err := ParseGetMapRequest(req, 512, 512)
	if err != nil || parsed.BBox.MinX != 4300000 || wireBBox(parsed) != "3200000,4300000,3200100,4300100" {
		t.Fatal(parsed, err)
	}
	before := getMapCacheKey(ws, parsed)
	cov.Projection.Fingerprint = "b"
	if before == getMapCacheKey(ws, parsed) {
		t.Fatal("stale map cache key")
	}
	rec := httptest.NewRecorder()
	h.handleGetMap(rec, req, ws)
	if rec.Code != 200 || len(source.requests) != 1 || source.requests[0].BBox != [4]float64{4300000, 3200000, 4300100, 3200100} {
		t.Fatal(rec.Code, source.requests)
	}
	rec = httptest.NewRecorder()
	h.handleGetFeatureInfo(rec, httptest.NewRequest("GET", q+"&REQUEST=GetFeatureInfo&LAYERS=elevation&QUERY_LAYERS=elevation&INFO_FORMAT=application/json&I=1&J=2", nil), ws)
	if rec.Code != 200 || len(source.requests) != 2 || source.requests[1].BBox != [4]float64{4300010, 3200070, 4300020, 3200080} {
		t.Fatal(rec.Code, source.requests)
	}
	other := *cov
	other.ID, other.PublicID = "second", "second"
	other.Projection = &projection.Plan{Native: 4326, Read: []int{2154}}
	svc.Coverages["second"] = &other
	for _, identify := range []bool{false, true} {
		rec = httptest.NewRecorder()
		target := q + "&LAYERS=elevation,second"
		if identify {
			h.handleGetFeatureInfo(rec, httptest.NewRequest("GET", target+"&REQUEST=GetFeatureInfo&QUERY_LAYERS=elevation&INFO_FORMAT=application/json&I=1&J=2", nil), ws)
		} else {
			h.handleGetMap(rec, httptest.NewRequest("GET", target+"&REQUEST=GetMap", nil), ws)
		}
		if !strings.Contains(rec.Body.String(), "InvalidCRS") || len(source.requests) != 2 {
			t.Fatal(rec.Code, rec.Body.String(), len(source.requests))
		}
	}
}

func TestProjectionDiscoveryAndLegend(t *testing.T) {
	var buf strings.Builder
	layer := &workspace.Layer{Projection: &projection.Plan{Native: 3035, Read: []int{3035, 2154}}, NativeExtent: &store.SpatialExtent{SRID: 3035, MinX: 4300000, MinY: 3200000, MaxX: 4300100, MaxY: 3200100}}
	writeMapCRS(&buf, layer.MapMetadata())
	for _, want := range []string{"<CRS>EPSG:3857</CRS>", "<CRS>EPSG:4326</CRS>", "<CRS>CRS:84</CRS>", `<BoundingBox CRS="EPSG:3035" minx="3200000" miny="4300000" maxx="3200100" maxy="4300100"/>`, `<BoundingBox CRS="EPSG:2154"`} {
		if !strings.Contains(buf.String(), want) {
			t.Fatal(buf.String())
		}
	}
	if _, err := parseBBox("NaN,0,1,1", "EPSG:3035"); err == nil {
		t.Fatal("nonfinite coordinate")
	}
	style := &sld.Style{Rules: []sld.ResolvedRule{{MinScale: 500}, {MaxScale: 400}}}
	if got := legendScale(style, 300); len(got.Rules) != 1 || got.Rules[0].MaxScale != 400 || len(style.Rules) != 2 {
		t.Fatal(got)
	}
}

func TestLegacyMapCRSWithUnrelatedPlans(t *testing.T) {
	h, ws := rasterWMSFixture()
	svc, cov := ws.GetCoverage("elevation")
	src := &projectionRaster{}
	svc.CoverageSource = src
	for i, p := range []*projection.Plan{nil, {Native: 4326, Grids: []int{7791}}, {Native: 4326, Read: []int{7791}}} {
		cov.Projection = p
		req := httptest.NewRequest("GET", "/wms?SERVICE=WMS&VERSION=1.3.0&STYLES=&CRS=EPSG:25832&BBOX=500000,4982000,501000,4983000&WIDTH=10&HEIGHT=10&FORMAT=image/png&REQUEST=GetMap&LAYERS=elevation", nil)
		w := httptest.NewRecorder()
		h.handleGetMap(w, req, ws)
		if w.Code != 200 || len(src.requests) != i+1 {
			t.Fatalf("%v %d %s", p, w.Code, w.Body)
		}
	}
}
