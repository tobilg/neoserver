package tiles

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// Exercise the existing dynamic handler on workspaces without archives. This
// makes the cost of the new collection lookup measurable on the common path.
func BenchmarkDynamicVectorTile(b *testing.B) {
	h := newTestHandler(newTestConfig())
	ws := newTestWorkspace()
	addTestLayer(ws, "roads", &fakeDataSource{queryResult: []json.RawMessage{pointFeature(1, 0, 0)}})
	params := vectorTileParams("roads", TMSWebMercatorQuad, "0", "0", "0")
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		h.getVectorTile(rec, tileRequest(ws, "/tiles", params))
		if rec.Code != 200 {
			b.Fatal(rec.Code)
		}
	}
}
