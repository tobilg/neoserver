package wfs

import (
	"context"
	"encoding/xml"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/workspace"
)

func TestReadProjectionPolicy(t *testing.T) {
	h, ws, ds := pagingFixture()
	layer, _ := ws.GetLayer("roads")
	layer.Projection = &projection.Plan{Native: 4326, Target: 3035, TargetCode: "EPSG:3035", Read: []int{3035, 7791}}
	w := httptest.NewRecorder()
	h.handleGetCapabilities(w, httptest.NewRequest("GET", "/wfs", nil), ws)
	for _, value := range []string{"<wfs:DefaultCRS>" + crs.ToURN(3035), "<wfs:OtherCRS>" + crs.ToURN(4326), "<wfs:OtherCRS>" + crs.ToURN(7791)} {
		if !strings.Contains(w.Body.String(), value) {
			t.Error("missing", value)
		}
	}
	run := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/wfs?TYPENAMES=roads"+query, nil)
		w := httptest.NewRecorder()
		h.handleGetFeature(w, r, ws)
		return w
	}
	w = run("&BBOX=6,50,8,52")
	if w.Code != 200 || len(ds.queries) != 1 || ds.queries[0].OutputSRID != 3035 || ds.queries[0].BBoxSRID != 4326 || !strings.Contains(w.Body.String(), "<gml:pos>51 7</gml:pos>") {
		t.Fatalf("default: %d %s %+v", w.Code, w.Body, ds.queries)
	}
	for _, q := range []string{"&SRSNAME=EPSG:2154", "&BBOX=6,50,8,52,EPSG:2154"} {
		if w := run(q); w.Code == 200 || len(ds.queries) != 1 {
			t.Fatalf("unverified: %s %d", q, w.Code)
		}
	}
	w = run("&SRSNAME=EPSG:7791&OUTPUTFORMAT=application/json")
	if w.Code != 200 || ds.queries[1].OutputSRID != 7791 || w.Header().Get("Content-Crs") != "<"+crs.ToHTTPURI(7791)+">" {
		t.Fatalf("explicit: %v %s", w.Header(), w.Body)
	}
	w = run("&OUTPUTFORMAT=application/geo%2Bjson")
	if w.Code != 200 || ds.queries[2].OutputSRID != 4326 || w.Header().Get("Content-Crs") != "<"+crs.CRS84URI+">" {
		t.Fatalf("geojson: %v %s", w.Header(), w.Body)
	}
	w = run("&SRSNAME=CRS:84")
	if !strings.Contains(w.Body.String(), crs84URN) || !strings.Contains(w.Body.String(), "<gml:pos>7 51</gml:pos>") {
		t.Fatal(w.Body.String())
	}
	layer.Projection.Read = nil
	if w := run(""); w.Code == 200 {
		t.Fatal("unavailable target silently replaced")
	}
	if w := run("&SRSNAME=EPSG:3857"); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}

func TestIndependentQueryDefaults(t *testing.T) {
	h, ws, ds := pagingFixture()
	layer, svc := ws.GetLayer("roads")
	layer.Projection = &projection.Plan{Native: 4326, Target: 3035, TargetCode: "EPSG:3035", Read: []int{3035}}
	svc.AddLayer(&workspace.Layer{ID: "parcels", PublicID: "parcels", SourceLayer: "parcels", Public: true, Enabled: true, Projection: &projection.Plan{Native: 4326, Target: 7791, TargetCode: "EPSG:7791", Read: []int{7791}}})
	run := func(format, first, second string) *httptest.ResponseRecorder {
		body := `<GetFeature version="2.0.0" outputFormat="` + format + `"><Query typeNames="roads" srsName="` + first + `"/><Query typeNames="parcels" srsName="` + second + `"/></GetFeature>`
		r := httptest.NewRequest("POST", "/wfs", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.handleGetFeature(w, r, ws)
		return w
	}
	w := run(FormatGML32, "", "")
	var parsed struct {
		Members []struct{} `xml:"member"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &parsed); err != nil || w.Code != 200 || len(parsed.Members) != 2 || len(ds.queries) != 2 || ds.queries[0].OutputSRID != 3035 || ds.queries[1].OutputSRID != 7791 || !strings.Contains(w.Body.String(), crs.ToURN(7791)) || !strings.Contains(w.Body.String(), crs.ToURN(3035)) {
		t.Fatalf("mixed GML: %s %v %+v", w.Body, err, ds.queries)
	}
	if w := run("application/json", "", ""); w.Code == 200 || len(ds.queries) != 2 {
		t.Fatalf("mixed JSON: %s", w.Body)
	}
	if w := run("application/json", "EPSG:3857", "EPSG:3857"); w.Code != 200 || len(ds.queries) != 4 || ds.queries[2].OutputSRID != 3857 || ds.queries[3].OutputSRID != 3857 {
		t.Fatalf("explicit JSON: %s", w.Body)
	}
}

func TestProjectionPropertyValueAndSelection(t *testing.T) {
	h, ws, ds := pagingFixture()
	layer, _ := ws.GetLayer("roads")
	layer.Projection = &projection.Plan{Native: 4326, Target: 3035, TargetCode: "EPSG:3035", Read: []int{3035}}
	w := httptest.NewRecorder()
	h.handleGetPropertyValue(w, httptest.NewRequest("GET", "/wfs?TYPENAMES=roads&VALUEREFERENCE=geom", nil), ws)
	if w.Code != 200 || len(ds.queries) != 1 || ds.queries[0].OutputSRID != 3035 || !strings.Contains(w.Body.String(), "<gml:pos>51 7</gml:pos>") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	body := `<GetFeature><Query typeNames="roads"><Filter><Intersects><ValueReference>geom</ValueReference><Point srsName="EPSG:2154"><pos>3 46</pos></Point></Intersects></Filter></Query></GetFeature>`
	h.handleGetFeature(w, httptest.NewRequest("POST", "/wfs", strings.NewReader(body)), ws)
	if w.Code == 200 || len(ds.queries) != 1 {
		t.Fatalf("unverified filter: %d %s", w.Code, w.Body)
	}
}

func TestIndependentReadInputs(t *testing.T) {
	h, ws, ds := pagingFixture()
	l, _ := ws.GetLayer("roads")
	for _, p := range []*projection.Plan{nil, {Native: 4326, Grids: []int{7791}}, {Native: 4326, Read: []int{7791}}, {Native: 4326, TargetCode: "EPSG:7791", Target: 7791, Read: []int{7791}}} {
		l.Projection = p
		w := httptest.NewRecorder()
		h.handleGetFeature(w, httptest.NewRequest("GET", "/wfs?TYPENAMES=roads&SRSNAME=EPSG:3857&FILTER=S_INTERSECTS(geom,POINT(1000%202000))", nil), ws)
		if w.Code != 200 || len(ds.queries) == 0 || ds.queries[len(ds.queries)-1].FilterSRID != 3857 {
			t.Fatalf("%v %s %+v", p, w.Body, ds.queries)
		}
		if _, err := resolveRead(&GetFeatureRequest{SRID: 3857}, l, 0); err == nil {
			t.Fatal("unknown native CRS was relabeled")
		}
		if p == nil || p.Target == 0 {
			got, err := resolveRead(&GetFeatureRequest{OutputFormat: "application/geo+json"}, l, 25832)
			if err != nil || got.SRID != 25832 {
				t.Fatal(got, err)
			}
		}
	}
}

func TestCRS84InputsAreLongitudeFirst(t *testing.T) {
	for _, name := range []string{"CRS84", "CRS:84", "OGC:CRS84", crs.CRS84URI, crs84URN} {
		b, id, err := parseBBox("7,51,8,52," + name)
		if err != nil || id != 4326 || b.MinX != 7 || b.MinY != 51 {
			t.Fatal(name, b, id, err)
		}
		c := fesCompiler{sourceSRID: 3857}
		wkt, srid, err := c.buildGeometry(&FESSpatial{Point: &FESPoint{SrsName: name, Pos: "7 51"}})
		if err != nil || srid != 4326 || !strings.Contains(wkt, "7 51") {
			t.Fatal(name, wkt, srid, err)
		}
		geom, err := integrityHandler().transactionGeometry(`<gml:Point><gml:pos>7 51</gml:pos></gml:Point>`, name, nil)
		if err != nil || !strings.Contains(geom.GML, "EPSG:4326") || !strings.Contains(geom.GML, "7 51") {
			t.Fatal(name, geom, err)
		}
	}
}

type unknownCRSSource struct{ *pagingContractSource }

func (s unknownCRSSource) GetLayerInfo(ctx context.Context, name string) (*datasource.LayerInfo, error) {
	info, err := s.pagingContractSource.GetLayerInfo(ctx, name)
	info.SRID = 0
	return info, err
}

func TestUnknownSourceCRSRejectsWFSOutput(t *testing.T) {
	h, ws, ds := pagingFixture()
	l, svc := ws.GetLayer("roads")
	svc.DataSource = unknownCRSSource{ds}
	for _, p := range []*projection.Plan{nil, {Grids: []int{7791}}, {Native: 4326, Read: []int{7791}}} {
		l.Projection = p
		for _, q := range []string{"", "&SRSNAME=EPSG:3857", "&SRSNAME=EPSG:3857&OUTPUTFORMAT=application/json"} {
			w := httptest.NewRecorder()
			h.handleGetFeature(w, httptest.NewRequest("GET", "/wfs?TYPENAMES=roads"+q, nil), ws)
			if w.Code == 200 || len(ds.queries) != 0 || w.Header().Get("Content-Crs") != "" {
				t.Fatal(p, q, w.Code, w.Body)
			}
		}
	}
}
