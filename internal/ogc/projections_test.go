package ogc

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

func TestManagedCollectionCRSs(t *testing.T) {
	h, ws := newTestHandler(), newTestWorkspace("review", true)
	ds := &mockDataSource{features: []json.RawMessage{json.RawMessage(`{"type":"Feature","id":1,"geometry":null,"properties":{"name":"x"}}`)}}
	addTestLayer(ws, "svc", "parcels", ds)
	layer, _ := ws.GetLayer("parcels")
	layer.Projection = &projection.Plan{Native: 25832, TargetCode: "EPSG:7791", Target: 7791, Read: []int{7791, 3035}}
	if storageCRS(layer) != crs.ToHTTPURI(25832) || !slices.Contains(advertisedCRSs(layer), crs.ToHTTPURI(7791)) {
		t.Fatal(advertisedCRSs(layer))
	}
	links := collectionLinks("http://example.test", layer)
	if !strings.Contains(links[len(links)-1].Href, "crs="+url.QueryEscape(crs.ToHTTPURI(7791))) {
		t.Fatalf("%v", links)
	}
	run := func(q string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/collections/parcels/items?"+q, nil)
		ctx := withChiContext(withWorkspace(req.Context(), ws), map[string]string{"collectionId": "parcels"})
		w := httptest.NewRecorder()
		h.items(w, req.WithContext(ctx))
		return w
	}
	w := run("")
	if w.Code != 200 || ds.lastParams.OutputSRID != 4326 || w.Header().Get("Content-Crs") != "<"+crs.CRS84URI+">" {
		t.Fatalf("default %d %v", w.Code, w.Header())
	}
	w = run("crs=EPSG:7791&bbox-crs=" + crs.ToHTTPURI(3035) + "&bbox=1,2,3,4&filter-crs=EPSG:25832")
	p := ds.lastParams
	if w.Code != 200 || p.BBox == nil || p.BBox.MinX != 2 || p.BBoxSRID != 3035 || p.FilterSRID != 25832 || p.OutputSRID != 7791 || ds.lastCountParams.OutputSRID != 0 || w.Header().Get("Content-Crs") != "<"+crs.ToHTTPURI(7791)+">" {
		t.Fatalf("%d %v %+v %s", w.Code, w.Header(), p, w.Body)
	}
	for _, name := range []string{"crs", "filter-crs", "bbox-crs"} {
		if w := run(name + "=EPSG:2154"); w.Code != 400 {
			t.Fatalf("%s %d", name, w.Code)
		}
	}
}

func TestStorageCRSUsesSourceExtent(t *testing.T) {
	l := &workspace.Layer{CRSDefault: 4326, NativeExtent: &store.SpatialExtent{SRID: 25832}}
	if storageCRS(l) != crs.ToHTTPURI(25832) || !slices.Contains(advertisedCRSs(l), storageCRS(l)) {
		t.Fatal(advertisedCRSs(l))
	}
	if n, err := parseAdvertisedCRS(storageCRS(l), l); err != nil || n != 25832 {
		t.Fatal(n, err)
	}
	l.NativeExtent = nil
	if storageCRS(l) != "" || slices.Contains(advertisedCRSs(l), "") {
		t.Fatal("invented storage CRS")
	}
}
