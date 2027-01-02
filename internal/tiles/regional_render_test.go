package tiles

import (
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tilecache"
)

func TestGridAwareRenderingAndIdentity(t *testing.T) {
	d := regionalGrid(t, "Italy7791")
	if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{d}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ReplaceCustomTileMatrixSets(nil) })
	cfg := newTestConfig()
	cfg.Tiles.MaxMetatileFactor, cfg.Tiles.MaxGutterPixels = 2, 8
	ws := newTestWorkspace()
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{d.ID}
	ds := &fakeDataSource{queryResult: []json.RawMessage{pointFeature(1, 500000, 4982950.400106853),
		json.RawMessage(`{"type":"Feature","properties":{},"geometry":{"type":"Polygon","coordinates":[[[460000,4980000],[490000,4980000],[490000,5000000],[460000,5000000],[460000,4980000]]]}}`)}}
	l := addTestLayer(ws, "roads", ds)
	engine := NewEngine(cfg, newTestLogger(), nil, nil)
	req := EngineRequest{Workspace: ws, Resource: ws.GetResource("roads"), MatrixSet: d.ID, Zoom: 2, Row: 1, Column: 1, TileType: "vector", Format: MediaTypeMVT}
	if _, err := engine.Fetch(t.Context(), req); err == nil || ds.queryCalls != 0 {
		t.Fatal("unverified transform reached source")
	}
	l.Projection = &projection.Plan{Grids: []int{7791}, GridFingerprint: "verified"}
	result, err := engine.Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	p := ds.params()
	if p.BBoxSRID != 7791 || p.OutputSRID != 7791 || p.BBox.MinX >= 464000 || p.BBox.MaxX <= 528000 {
		t.Fatal(p)
	}
	layers, err := mvt.Unmarshal(result.Data)
	if err != nil || len(layers) != 1 || len(layers[0].Features) != 2 {
		t.Fatal(layers, err)
	}
	point := layers[0].Features[0].Geometry.(orb.Point)
	if point[0] != 2304 || math.Abs(point[1]-(5036000-4982950.400106853)*4096/64000) > 1 {
		t.Fatal(point)
	}
	polygon := layers[0].Features[1].Geometry.(orb.Polygon)
	if polygon[0].Orientation() != orb.CCW || polygon.Bound().Min[0] < -256 {
		t.Fatal(polygon)
	}
	l.Projection.Fingerprint = "target-only"
	same, err := engine.ResolveIdentity(req)
	if err != nil || same != result.Identity {
		t.Fatal(same, err)
	}
	l.Projection.GridFingerprint = "changed"
	changed, err := engine.ResolveIdentity(req)
	if err != nil || changed == same {
		t.Fatal(changed, err)
	}
	req.Grid = Snapshot(d.ID)
	d.TileMatrices[0].PointOfOrigin[0] += 100
	d.TileMatrices[1].PointOfOrigin[0] += 100
	if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{d}); err != nil {
		t.Fatal(err)
	}
	req.TileType, req.Format = "map", MediaTypePNG
	l.TileCacheParameters = &store.TileCacheParameterPolicy{MetatileFactor: 2, GutterPixels: 8}
	if _, err := engine.Fetch(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	p = ds.params()
	if p.BBoxSRID != 7791 || p.OutputSRID != 7791 || p.BBox.MinX != 398000 || p.BBox.MaxX != 530000 || p.BBox.MinY != 4970000 || p.BBox.MaxY != 5102000 {
		t.Fatal(p.BBox)
	}
}

func TestRegionalDiscovery(t *testing.T) {
	d := regionalGrid(t, "France2154")
	if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{d}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ReplaceCustomTileMatrixSets(nil) })
	h, ws := newTestHandler(newTestConfig()), newTestWorkspace()
	ds := &fakeDataSource{}
	l := addTestLayer(ws, "roads", ds)
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{d.ID}
	params := vectorTileParams("roads", d.ID, "2", "1", "1")
	rec := httptest.NewRecorder()
	h.getVectorTile(rec, tileRequest(ws, "/", params))
	if rec.Code != 404 || ds.queryCalls != 0 {
		t.Fatal(rec.Code)
	}
	l.Projection = &projection.Plan{Native: 4326, Grids: []int{2154}}
	rec = httptest.NewRecorder()
	h.collectionTilesets(rec, tileRequest(ws, "/", params))
	var sets TileSetList
	if err := json.Unmarshal(rec.Body.Bytes(), &sets); err != nil || len(sets.TileSets) != 1 || len(sets.TileSets[0].TileMatrixSetLimits) != 2 || sets.TileSets[0].TileMatrixSetLimits[1].TileMatrixID != "2" || !strings.Contains(rec.Body.String(), "tiling-scheme") {
		t.Fatal(rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	h.tileJSON(rec, tileRequest(ws, "/", params))
	if rec.Code != 404 {
		t.Fatal(rec.Body.String())
	}
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = append(ws.Settings.OGCTilesAPI.Settings.TileMatrixSets, TMSWebMercatorQuad)
	rec = httptest.NewRecorder()
	h.tileJSON(rec, tileRequest(ws, "/", params))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), TMSWebMercatorQuad) || strings.Contains(rec.Body.String(), d.ID) {
		t.Fatal(rec.Body.String())
	}
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{TMSWebMercatorQuad}
	rec = httptest.NewRecorder()
	h.getVectorTile(rec, tileRequest(ws, "/", params))
	if rec.Code != 404 || ds.queryCalls != 0 {
		t.Fatal(rec.Code)
	}
}

func TestForcedWriteReportsQuotaEvenWithExistingKey(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	backend, err := tilecache.NewFilesystemStore(filepath.Join(root, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	persistent, err := tilecache.NewManager(ctx, tilecache.Config{DatabasePath: filepath.Join(root, "cache.db"), EncryptionKey: "abc123", MaxBytes: 1 << 20}, backend)
	if err != nil {
		t.Fatal(err)
	}
	defer persistent.Close()
	ws := newTestWorkspace()
	l := addTestLayer(ws, "roads", &fakeDataSource{})
	l.TileCacheQuotaBytes = 2
	engine := NewEngine(newTestConfig(), newTestLogger(), nil, persistent)
	req := EngineRequest{Workspace: ws, Resource: ws.GetResource("roads"), MatrixSet: TMSWebMercatorQuad, TileType: "map", Format: MediaTypePNG, Force: true, UseCache: true}
	id, err := engine.ResolveIdentity(req)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := persistent.Put(ctx, id, []byte("ok"), tilecache.Policy{}); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := engine.Fetch(ctx, req); !errors.Is(err, ErrTileQuota) {
		t.Fatal(err)
	}
	if data, _, found, err := persistent.Get(ctx, id); err != nil || !found || string(data) != "ok" {
		t.Fatal(found, err)
	}
}

func TestRegionalGridFootprints(t *testing.T) {
	west, east := regionalGrid(t, "France2154"), regionalGrid(t, "France2154")
	east.ID = "East"
	for i := range east.TileMatrices {
		east.TileMatrices[i].PointOfOrigin[0] += 300000
	}
	if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{west, east}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ReplaceCustomTileMatrixSets(nil) })
	h, ws := newTestHandler(newTestConfig()), newTestWorkspace()
	ds := &fakeDataSource{}
	l := addTestLayer(ws, "roads", ds)
	l.Projection = &projection.Plan{Grids: []int{2154}}
	l.NativeExtent = &store.SpatialExtent{SRID: 2154, MinX: 660000, MinY: 6550000, MaxX: 670000, MaxY: 6570000}
	ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{west.ID, east.ID}
	params := vectorTileParams("roads", east.ID, "2", "1", "1")
	rec := httptest.NewRecorder()
	h.collectionTilesets(rec, tileRequest(ws, "/", params))
	var sets TileSetList
	if err := json.Unmarshal(rec.Body.Bytes(), &sets); err != nil || len(sets.TileSets) != 1 || sets.TileSets[0].TileMatrixSetID != west.ID {
		t.Fatal(rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	h.getVectorTile(rec, tileRequest(ws, "/", params))
	if rec.Code != 404 || ds.queryCalls != 0 {
		t.Fatal(rec.Code)
	}
	l.NativeExtent.Stale = true
	if !Snapshot(east.ID).Allows(ws.GetResource("roads")) {
		t.Fatal("stale extent excluded a grid")
	}
}

func BenchmarkGridExtentHit(b *testing.B) {
	ws := newTestWorkspace()
	l := addTestLayer(ws, "roads", &fakeDataSource{})
	l.NativeExtent = &store.SpatialExtent{SRID: 4326, MinX: 1, MinY: 45, MaxX: 2, MaxY: 46}
	r := ws.GetResource("roads")
	grid := Snapshot(TMSWebMercatorQuad)
	if !grid.IntersectsResource(r) {
		b.Fatal("unexpected disjoint grid")
	}
	b.ReportAllocs()
	for b.Loop() {
		if !grid.IntersectsResource(r) {
			b.Fatal("unexpected disjoint grid")
		}
	}
}
