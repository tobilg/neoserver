package gridcatalog

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tiles"
)

type fixture struct {
	store.TileMatrixSetStore
	rows []*store.TileMatrixSetRecord
}

func (f fixture) ListTileMatrixSets(context.Context) ([]*store.TileMatrixSetRecord, error) {
	return f.rows, nil
}

func TestUnavailableGridIsIsolated(t *testing.T) {
	data, err := os.ReadFile("../../testing/fixtures/projections/Italy7791.json")
	if err != nil {
		t.Fatal(err)
	}
	defer tiles.ReplaceCustomTileMatrixSets(nil)
	missing := strings.ReplaceAll(strings.ReplaceAll(string(data), "Italy7791", "Missing"), "/7791", "/999999")
	f := fixture{rows: []*store.TileMatrixSetRecord{{ID: "Missing", Definition: []byte(missing)}, {ID: "Italy7791", Definition: data}}}
	if err = Reload(t.Context(), f, nil); err != nil {
		t.Fatal(err)
	}
	if tiles.GetTMSSRID("Italy7791") != 7791 || tiles.GetTMSSRID("Missing") != 0 {
		t.Fatal("unavailable grid changed usable catalog")
	}
	f.rows[1].Definition = []byte("{")
	if err = Reload(t.Context(), f, nil); err == nil || tiles.GetTMSSRID("Italy7791") != 7791 {
		t.Fatal("failed reload damaged live catalog")
	}
}
