package tilejobs

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/tilecache"
	"github.com/tobilg/neoserver/internal/tilegrid"
	"github.com/tobilg/neoserver/internal/tiles"
)

func TestBuildChunksUsesMatrixDimensions(t *testing.T) {
	webChunks, webTotal, err := buildChunks(tiles.TMSWebMercatorQuad, 0, 1, [4]float64{-tiles.WebMercatorOriginY, -tiles.WebMercatorOriginY, tiles.WebMercatorOriginY, tiles.WebMercatorOriginY})
	if err != nil {
		t.Fatal(err)
	}
	if webTotal != 5 || len(webChunks) != 2 {
		t.Fatalf("WebMercator chunks=%d total=%d", len(webChunks), webTotal)
	}
	crs84Chunks, crs84Total, err := buildChunks(tiles.TMSWorldCRS84Quad, 0, 0, [4]float64{-180, -90, 180, 90})
	if err != nil {
		t.Fatal(err)
	}
	if crs84Total != 2 || len(crs84Chunks) != 1 || crs84Chunks[0].MaxCol != 1 {
		t.Fatalf("CRS84 chunks=%+v total=%d", crs84Chunks, crs84Total)
	}
}

func TestTransformBoundsRoundTrip(t *testing.T) {
	original := [4]float64{-12, -45, 33, 70}
	mercator, err := transformBounds(original, 4326, 3857)
	if err != nil {
		t.Fatal(err)
	}
	result, err := transformBounds(mercator, 3857, 4326)
	if err != nil {
		t.Fatal(err)
	}
	for index := range original {
		if math.Abs(original[index]-result[index]) > 1e-9 {
			t.Fatalf("coordinate %d: got %.12f want %.12f", index, result[index], original[index])
		}
	}
}

func TestTransformBoundsFromProjectedCRS(t *testing.T) {
	result, err := transformBounds([4]float64{500000, 5700000, 510000, 5710000}, 32632, 4326)
	if err != nil {
		t.Fatal(err)
	}
	if result[0] < 8 || result[2] > 10 || result[1] < 50 || result[3] > 53 || result[0] >= result[2] || result[1] >= result[3] {
		t.Fatalf("unexpected UTM envelope: %v", result)
	}
}

func TestParseSRID(t *testing.T) {
	for input, expected := range map[string]int{"EPSG:4326": 4326, "http://www.opengis.net/def/crs/EPSG/0/3857": 3857, "CRS84": 4326, "unknown": 0} {
		if got := parseSRID(input); got != expected {
			t.Fatalf("parseSRID(%q)=%d want %d", input, got, expected)
		}
	}
}

func buildChunks(matrixSet string, minZoom, maxZoom int, requested [4]float64) ([]tilecache.JobChunk, int64, error) {
	grid, _, _, err := tiles.GetTileGrid(matrixSet)
	if err != nil {
		return nil, 0, err
	}
	windows, total, err := grid.Plan(minZoom, maxZoom, requested, 0)
	if err != nil {
		return nil, 0, err
	}
	chunks, err := materializeChunks(context.Background(), windows)
	return chunks, total, err
}

func TestEstimateSparseJob(t *testing.T) {
	ctx := context.Background()
	env := newJobTestEnv(t, true)
	grid := &tiles.TileMatrixSetDefinition{ID: "Sparse", CRS: "EPSG:3857"}
	for _, z := range []int{2, 0} {
		n := 1 << z
		cell := float64(4) / float64(n)
		grid.TileMatrices = append(grid.TileMatrices, tiles.TileMatrix{ID: strconv.Itoa(z), MatrixWidth: n, MatrixHeight: n, TileWidth: 256, TileHeight: 256, PointOfOrigin: []float64{0, 1024}, CellSize: cell, ScaleDenominator: cell / 0.00028})
	}
	if err := tiles.ReplaceCustomTileMatrixSets([]*tiles.TileMatrixSetDefinition{grid}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tiles.ReplaceCustomTileMatrixSets(nil) })
	ws, _ := env.registry.GetByID(env.workspaceID)
	settings := ws.Settings.OGCTilesAPI
	settings.Settings.TileMatrixSets = []string{grid.ID}
	if err := env.registry.UpdateOGCTilesAPISettings(ctx, env.workspaceID, settings); err != nil {
		t.Fatal(err)
	}
	req := tilecache.JobRequest{Resource: "roads", Operation: tilecache.OperationTruncate, TileMatrixSet: grid.ID, GridDigest: "forged", Bounds: &tilecache.Bounds{CRS: "EPSG:3857", BBox: [4]float64{-1, 0, 512, 512}}}
	estimate, err := env.manager.Estimate(ctx, env.workspaceID, req)
	if err != nil || estimate.TotalTiles != 5 || estimate.Bounds != [4]float64{0, 0, 512, 512} || !slices.Equal(estimate.Levels, []LevelEstimate{{0, 1}, {2, 4}}) {
		t.Fatal(estimate, err)
	}
	if jobs, err := env.manager.List(ctx, env.workspaceID, 10); err != nil || len(jobs) != 0 {
		t.Fatal(jobs, err)
	}
	if _, err := env.manager.Create(ctx, env.workspaceID, "tester", req); err != errReplan {
		t.Fatalf("stale estimate: %v", err)
	}
	if len(estimate.TransformRevision) != 64 || len(estimate.GridDigest) != 64 {
		t.Fatal(estimate)
	}
	req.GridDigest, req.TransformRevision = estimate.GridDigest, estimate.TransformRevision
	job, err := env.manager.Create(ctx, env.workspaceID, "tester", req)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := env.manager.Get(ctx, job.ID)
	if err != nil || stored.TotalTiles != estimate.TotalTiles || len(stored.Request.GridDigest) != 64 || stored.Request.Bounds.BBox != estimate.Bounds {
		t.Fatal(stored, err)
	}
	req.MinZoom = intPointer(1)
	if _, err := env.manager.Estimate(ctx, env.workspaceID, req); err == nil {
		t.Fatal("missing explicit zoom accepted")
	}
}

func TestChunkPlanningBounded(t *testing.T) {
	if _, _, err := buildChunks(tiles.TMSWebMercatorQuad, 0, 24, [4]float64{-2e7, -2e7, 2e7, 2e7}); err == nil || !strings.Contains(err.Error(), "chunks") {
		t.Fatal(err)
	}
	windows := []tilegrid.Window{{MinCol: 1, MaxCol: 33, MinRow: 1, MaxRow: 33}}
	chunks, err := materializeChunks(context.Background(), windows)
	if err != nil || len(chunks) != 4 || chunks[3].MaxCol != 33 || chunks[3].MinRow != 33 {
		t.Fatal(chunks, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := materializeChunks(ctx, windows); err == nil {
		t.Fatal("cancelled chunk construction succeeded")
	}
}
