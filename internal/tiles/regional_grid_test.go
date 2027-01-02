package tiles

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func regionalGrid(t *testing.T, id string) *TileMatrixSetDefinition {
	t.Helper()
	data, err := os.ReadFile("../../testing/fixtures/projections/" + id + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var d TileMatrixSetDefinition
	if err = json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	return &d
}

func TestRegionalGridNormalization(t *testing.T) {
	for id, srid := range map[string]int{"Italy7791": 7791, "France2154": 2154} {
		d := regionalGrid(t, id)
		if err := NormalizeTileMatrixSet(d); err != nil {
			t.Fatal(err)
		}
		if d.BoundingBox == nil || d.BoundingBox.CRS != d.CRS || d.srid != srid {
			t.Fatal(d)
		}
		slices.Reverse(d.TileMatrices)
		d.OrderedAxes = nil
		if id == "Italy7791" {
			d.CRS = "EPSG:7791"
		}
		if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{d}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ReplaceCustomTileMatrixSets(nil) })
		g, code, digest, err := GetTileGrid(id)
		if err != nil || code != srid || GetTMSSRID(id) != code || digest != d.cacheDigest || !slices.Equal(g.Levels(), []int{0, 2}) {
			t.Fatal(code, digest, err)
		}
		d.TileMatrices[0].PointOfOrigin[0] = 0
		b, err := TileBBox(id, 2, 1, 2)
		if err != nil || b.MinX != g.Bounds()[0]+64000 || b.MaxY != g.Bounds()[3]-128000 {
			t.Fatal(b, err)
		}
		replacement := regionalGrid(t, id)
		replacement.TileMatrices[0].PointOfOrigin[0] += 100
		replacement.TileMatrices[1].PointOfOrigin[0] += 100
		if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{replacement}); err != nil {
			t.Fatal(err)
		}
		next, _, newDigest, err := GetTileGrid(id)
		if err != nil || next.Bounds()[0] != g.Bounds()[0]+100 || digest == newDigest {
			t.Fatal(next, newDigest, err)
		}
	}
}

func TestRejectInvalidGrid(t *testing.T) {
	for _, modify := range []func(d *TileMatrixSetDefinition){
		func(d *TileMatrixSetDefinition) { d.CRS = "EPSG:3035" },
		func(d *TileMatrixSetDefinition) { d.CRS = "EPSG:2263" },
		func(d *TileMatrixSetDefinition) { d.CRS = "EPSG:4326" },
		func(d *TileMatrixSetDefinition) { d.CRS = "EPSG:99999999" },
		func(d *TileMatrixSetDefinition) { d.OrderedAxes = []string{"N", "E"} },
		func(d *TileMatrixSetDefinition) { d.BoundingBox = &BoundingBox{} },
		func(d *TileMatrixSetDefinition) {
			d.BoundingBox = &BoundingBox{CRS: "EPSG:2154", LowerCorner: []float64{400000, 5000000}, UpperCorner: []float64{450000, 5100000}}
		},
		func(d *TileMatrixSetDefinition) { d.ID = TMSWebMercatorQuad },
	} {
		d := regionalGrid(t, "Italy7791")
		modify(d)
		if err := NormalizeTileMatrixSet(d); err == nil {
			t.Fatal(d)
		}
	}
}

func TestLegacyGridReadWithoutSeed(t *testing.T) {
	d := getWorldCRS84Quad()
	d.ID = "Legacy"
	d.TileMatrices[0].TileWidth = 10
	if err := ReplaceCustomTileMatrixSets([]*TileMatrixSetDefinition{d}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ReplaceCustomTileMatrixSets(nil) })
	if _, err := TileBBox(d.ID, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := GetTileGrid(d.ID); err == nil {
		t.Fatal("seed accepted unsafe grid")
	}
}
