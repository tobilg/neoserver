package wmts

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tiles"
)

type gridSource struct {
	testCoverageSource
	last datasource.CoverageRenderRequest
}

func (s *gridSource) RenderCoverage(ctx context.Context, id string, r datasource.CoverageRenderRequest) (*datasource.CoverageRenderGrid, error) {
	s.last = r
	return s.testCoverageSource.RenderCoverage(ctx, id, r)
}

func TestRegionalWMTS(t *testing.T) {
	h, ws := testHandler()
	data, err := os.ReadFile("../../testing/fixtures/projections/France2154.json")
	if err != nil {
		t.Fatal(err)
	}
	var def tiles.TileMatrixSetDefinition
	if err = json.Unmarshal(data, &def); err != nil {
		t.Fatal(err)
	}
	if err = tiles.ReplaceCustomTileMatrixSets([]*tiles.TileMatrixSetDefinition{&def}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tiles.ReplaceCustomTileMatrixSets(nil) })
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{def.ID}
	ws.Settings.WMTS.TileMatrixLimitsEnabled = true
	svc, cov := ws.GetCoverage("elevation")
	src := &gridSource{}
	svc.CoverageSource = src
	cov.Projection = &projection.Plan{Native: 4326, Grids: []int{2154}, GridFingerprint: "verified"}
	cov.NativeExtent = &store.SpatialExtent{SRID: 2154, MinX: 664000, MinY: 6572000, MaxX: 728000, MaxY: 6636000}
	rec := httptest.NewRecorder()
	h.capabilities(rec, wmtsRequest(ws, "/?SERVICE=WMTS&REQUEST=GetCapabilities"))
	body := rec.Body.String()
	if strings.Contains(body, "<ows:Identifier>roads</ows:Identifier>") || !strings.Contains(body, "<TileMatrix>2</TileMatrix><MinTileRow>1</MinTileRow><MaxTileRow>1</MaxTileRow><MinTileCol>1</MinTileCol><MaxTileCol>1</MaxTileCol>") {
		t.Fatal(body)
	}
	router := chi.NewRouter()
	RegisterWorkspaceRoutes(router, WorkspaceDependencies{Config: h.cfg, Logger: h.logger, Engine: h.engine})
	for _, path := range []string{"/1.0.0/elevation/default/France2154/2/1/1.png", "/?SERVICE=WMTS&VERSION=1.0.0&REQUEST=GetTile&LAYER=elevation&STYLE=default&TILEMATRIXSET=France2154&TILEMATRIX=2&TILEROW=1&TILECOL=1&FORMAT=image/png"} {
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, wmtsRequest(ws, path))
		if rec.Code != 200 || src.last.TargetCRS != "EPSG:2154" || src.last.BBox != [4]float64{664000, 6572000, 728000, 6636000} {
			t.Fatal(rec.Code, src.last)
		}
	}
	rec = httptest.NewRecorder()
	h.getFeatureInfo(rec, wmtsRequest(ws, "/"), featureInfoRequest{tileRequest: tileRequest{Version: version, Layer: "elevation", Style: "default", MatrixSet: def.ID, Matrix: 2, Row: 1, Column: 1, AllowAnyFormat: true}, InfoFormat: "application/json"})
	if rec.Code != 200 || src.last.BBox != [4]float64{664000, 6635750, 664250, 6636000} {
		t.Fatal(rec.Code, src.last, rec.Body.String())
	}
}

func TestDisjointGridIsNotAnUnknownExtent(t *testing.T) {
	h, ws := testHandler()
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{tiles.TMSWebMercatorQuad}
	ws.Settings.WMTS.TileMatrixLimitsEnabled = true
	r := ws.GetResource("elevation")
	r.Coverage.NativeExtent = &store.SpatialExtent{SRID: 3857, MinX: 21000000, MaxX: 22000000, MinY: 0, MaxY: 100}
	req := tileRequest{Version: version, Layer: "elevation", Style: "default", MatrixSet: tiles.TMSWebMercatorQuad, Matrix: 0, Format: "image/png"}
	for _, stale := range []bool{false, true} {
		r.Coverage.NativeExtent.Stale = stale
		rec := httptest.NewRecorder()
		h.capabilities(rec, wmtsRequest(ws, "/?SERVICE=WMTS&REQUEST=GetCapabilities"))
		if strings.Contains(rec.Body.String(), "<ows:Identifier>elevation</ows:Identifier>") != stale {
			t.Fatal(rec.Body.String())
		}
		rec = httptest.NewRecorder()
		if _, _, _, ok := h.validateTileRequest(rec, wmtsRequest(ws, "/"), req); ok != stale {
			t.Fatal(stale, rec.Body.String())
		}
	}
}
