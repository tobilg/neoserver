package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobilg/neoserver/internal/identity"
	"github.com/tobilg/neoserver/internal/store"
)

func TestArchivePublication(t *testing.T) {
	f := newWorkspaceTestServer(t, false)
	ctx := t.Context()
	settings := store.OGCTilesAPISettings{Enabled: true, Public: true, Settings: store.OGCTilesAPIInnerSettings{
		TileMatrixSets: []string{"WebMercatorQuad", "WorldCRS84Quad"},
		VectorTiles:    store.OGCTilesAPIVectorSettings{Enabled: true, Formats: []string{"application/vnd.mapbox-vector-tile"}},
		MapTiles:       store.OGCTilesAPIMapSettings{Enabled: true, Formats: []string{"image/png", "image/jpeg"}},
	}}
	if err := f.srv.registry.UpdateOGCTilesAPISettings(ctx, f.one.ID, settings); err != nil {
		t.Fatal(err)
	}
	wmts := store.WMTSSettings{Enabled: true, Public: true, FeatureInfoEnabled: true, VectorTilesEnabled: true}
	if err := f.srv.registry.UpdateWMTSSettings(ctx, f.one.ID, wmts); err != nil {
		t.Fatal(err)
	}
	admin := &identity.Identity{Roles: map[string]string{"*": "super_admin"}}
	editor := &identity.Identity{Roles: map[string]string{f.one.ID: "editor"}}
	const api = "/base/api/v1/workspaces/one/services"
	const root = "/base/workspaces/one/"
	const collections = root + "ogc-tiles/collections"
	const capURL = root + "wmts?SERVICE=WMTS&REQUEST=GetCapabilities&VERSION=1.0.0"
	do := func(method, path, body string, principal *identity.Identity, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := f.request(method, path, body, principal, nil)
		if w.Code != status {
			t.Fatalf("%s %s => %d, want %d: %.500s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	fixture := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("../../testing/fixtures/tilearchives", name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var vector []byte
	for i, name := range []string{"sample.mbtiles", "sample.pmtiles", "raster.pmtiles"} {
		id := fmt.Sprintf("city-%d", i)
		svc := api + "/" + id
		pub := svc + "/tile-archive"
		file := filepath.Join(f.root, name)
		if err := os.WriteFile(file, fixture(name), 0600); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"name":%q,"type":%q,"connection_info":{"path":%q}}`, id, filepath.Ext(name)[1:], file)
		do("POST", api+"/test-connection", body, admin, 200)
		do("POST", api, body, admin, 201)
		do("POST", svc+"/discover-tiles", "", admin, 200)
		do("POST", pub, `{"public_id":"private"}`, admin, 400)
		policy := fmt.Sprintf(`{"public_id":%q,"public":false,"allowed_roles":["editor"]}`, id)
		do("POST", pub, policy, admin, 201)
		do("POST", pub, policy, admin, 409)
		do("POST", svc+"/discover", "", admin, 400)
		do("POST", svc+"/layers", `{"public_id":"unsupported","source_layer":"roads"}`, admin, 400)
		do("POST", svc+"/coverages", `{"public_id":"unsupported","source_coverage":"image"}`, admin, 400)
		do("PUT", pub, strings.TrimSuffix(policy, "}")+`,"default_style":"other"}`, admin, 400)
		do("GET", strings.Replace(pub, "/one/", "/two/", 1), "", admin, 404)
		do("GET", pub, "", admin, 200)
		coll := collections + "/" + id
		path, ext, format := "/tiles", "mvt", "application/vnd.mapbox-vector-tile"
		if i == 2 {
			path, ext, format = "/map/tiles", "png", "image/png"
		}
		base := coll + path + "/WebMercatorQuad"
		tile := base + "/4/5/8"
		do("GET", coll, "", editor, 200)
		do("GET", coll+path, "", editor, 200)
		do("GET", base, "", editor, 200)
		do("GET", coll+path+"/WorldCRS84Quad", "", editor, 404)
		tj := do("GET", coll+"/tilejson.json", "", editor, 200)
		if !strings.Contains(tj.Body.String(), base+"/{z}/{y}/{x}") || (i < 2 && !strings.Contains(tj.Body.String(), "roads")) {
			t.Fatal(tj.Body.String())
		}
		w := do("GET", tile, "", editor, 200)
		if w.Header().Get("Content-Type") != format || w.Header().Get("X-Cache") != "BYPASS" {
			t.Fatal(w.Header())
		}
		if i == 0 {
			vector = w.Body.Bytes()
		} else if i == 1 && !bytes.Equal(vector, w.Body.Bytes()) {
			t.Fatal("MVT mismatch")
		}
		do("GET", base+"/4/8/5", "", editor, 204)
		do("GET", base+"/5/5/8", "", editor, 400)
		do("GET", tile+"?f=jpeg", "", editor, 400)
		do("GET", tile+"?style=custom", "", editor, 400)
		do("GET", tile, "", nil, 404)
		do("GET", coll+"/tilejson.json", "", nil, 404)
		do("GET", root+"ogc/collections/"+id, "", editor, 404)
		for _, u := range []string{collections, capURL} {
			if strings.Contains(do("GET", u, "", nil, 200).Body.String(), id) || !strings.Contains(do("GET", u, "", editor, 200).Body.String(), id) {
				t.Fatal(u, " visibility mismatch")
			}
		}
		if !strings.Contains(do("GET", capURL, "", editor, 200).Body.String(), "/wmts/1.0.0/"+id+"/{Style}/") {
			t.Fatal("missing client-ready archive template")
		}
		rest := root + "wmts/1.0.0/" + id + "/default/WebMercatorQuad/4/5/8." + ext
		kvp := root + "wmts?SERVICE=WMTS&REQUEST=GetTile&VERSION=1.0.0&LAYER=" + id + "&STYLE=default&FORMAT=" + format + "&TILEMATRIXSET=WebMercatorQuad&TILEMATRIX=4&TILEROW=5&TILECOL=8"
		for _, u := range []string{rest, kvp} {
			got := do("GET", u, "", editor, 200)
			if !bytes.Equal(got.Body.Bytes(), w.Body.Bytes()) {
				t.Fatal("WMTS bytes mismatch")
			}
			do("GET", u, "", nil, 400)
		}
		empty := do("GET", strings.Replace(rest, "/4/5/8.", "/4/8/5.", 1), "", editor, 200)
		if empty.Header().Get("Content-Type") != format || (i == 2 && !bytes.HasPrefix(empty.Body.Bytes(), []byte("\x89PNG"))) {
			t.Fatal("invalid sparse WMTS response")
		}
		do("GET", strings.Replace(rest, "/4/5/8.", "/3/5/7.", 1), "", editor, 400)
		if i == 2 {
			if err := os.Rename(filepath.Join(f.root, "sample.pmtiles"), file); err != nil {
				t.Fatal(err)
			}
			do("POST", pub+"/refresh", "", admin, 409)
			do("GET", tile, "", editor, 200)
		} else {
			do("POST", pub+"/refresh", "", admin, 200)
		}
		do("PUT", pub, strings.Replace(policy, "editor", "viewer", 1), admin, 200)
		do("GET", tile, "", editor, 404)
		do("GET", rest, "", editor, 400)
		do("PUT", pub, strings.Replace(policy, `["editor"]`, `[]`, 1), admin, 200)
		do("GET", tile, "", nil, 200)
		do("PUT", pub, strings.Replace(policy, "false", "true", 1), admin, 200)
		do("GET", tile, "", nil, 200)
		do("PUT", pub, strings.TrimSuffix(policy, "}")+`,"enabled":false}`, admin, 200)
		do("GET", tile, "", editor, 404)
		plan := do("GET", svc+"/deletion-plan", "", admin, 200)
		if !json.Valid(plan.Body.Bytes()) || !strings.Contains(plan.Body.String(), "tile_archives") {
			t.Fatal(plan.Body.String())
		}
		do("DELETE", pub, "", admin, 204)
		do("GET", tile, "", editor, 404)
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	}
}
