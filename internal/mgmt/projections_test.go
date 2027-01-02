package mgmt

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tobilg/neoserver/internal/identity"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tiles"
	"github.com/tobilg/neoserver/internal/workspace"
)

func TestTargetPatch(t *testing.T) {
	for _, input := range []string{`{"target_crs":""}`, `{"target_crs":"  "}`} {
		for _, v := range []any{&UpdateLayerRequest{}, &CreateLayerRequest{}, &UpdateCoverageRequest{}, &CreateCoverageRequest{}} {
			if json.Unmarshal([]byte(input), v) == nil {
				t.Fatalf("%T accepted blank override", v)
			}
		}
	}
	for _, input := range []string{"{}", `{"target_crs":null}`, `{"target_crs":"EPSG:7791"}`} {
		var l UpdateLayerRequest
		var c UpdateCoverageRequest
		if json.Unmarshal([]byte(input), &l) != nil || json.Unmarshal([]byte(input), &c) != nil {
			t.Fatal(input)
		}
		for _, p := range []*string{l.TargetCRS.value, c.TargetCRS.value} {
			if (p == nil) != (input == "{}") || p != nil && (*p == "") != strings.Contains(input, "null") {
				t.Fatal(input, p)
			}
		}
	}
}

func TestImportProjectionRequest(t *testing.T) {
	const input = `{"service_name":"files","layers":[
		{"source_layer":"points","source_srid":25832,"confirm_source_override":true,"target_srid":4326,"target_crs":"EPSG:7791"},
		{"source_layer":"lines","target_crs":null},
		{"source_layer":"areas"}]}`
	read := func(body string) (store.ImportPlan, error) {
		return readImportPlan(httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body)))
	}
	plan, err := read(input)
	if err != nil || len(plan.Layers) != 3 || plan.ServiceName != "files" {
		t.Fatal(plan, err)
	}
	l := plan.Layers[0]
	if l.SourceLayer != "points" || l.SourceSRID != 25832 || !l.ConfirmSourceOverride || l.TargetSRID != 4326 || l.TargetCRS != "EPSG:7791" {
		t.Fatal(l)
	}
	if plan.Layers[1].TargetCRS != "" || plan.Layers[2].TargetCRS != "" || plan.Layers[1].ConfirmSourceOverride {
		t.Fatal(plan.Layers)
	}
	if _, err := read(strings.Replace(input, "EPSG:7791", " ", 1)); err == nil {
		t.Fatal("accepted a blank import target")
	}
}

func TestProjectionManagement(t *testing.T) {
	db, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "projections.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ws, err := db.CreateWorkspace(t.Context(), store.CreateWorkspaceInput{Name: "regional"})
	if err != nil {
		t.Fatal(err)
	}
	reg := workspace.NewRegistry(db, nil)
	defer reg.Close()
	reg.SetGridResolver(tiles.GetTMSSRID)
	if err = reg.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := &handler{store: db, registry: reg}
	h.cfg.Tiles.MaxZoom = 22
	mux := chi.NewRouter()
	mux.Get("/search", h.searchProjections)
	mux.Get("/policy", h.getProjections)
	mux.Put("/policy", h.changeProjections)
	mux.Post("/preview", h.changeProjections)
	mux.Get("/tasks/{validation}", h.validationStatus)
	mux.Delete("/tasks/{validation}", h.validationStatus)
	mux.Post("/grid", h.validateTileMatrixSet)
	mux.Put("/grid/{tileMatrixSet}", h.putTileMatrixSet)
	mux.Get("/grid/{tileMatrixSet}", h.getTileMatrixSet)
	request := func(method, path, data, who string) *httptest.ResponseRecorder {
		ctx := workspace.WithWorkspace(t.Context(), &workspace.Workspace{ID: ws.ID})
		ctx = identity.WithIdentity(ctx, &identity.Identity{Subject: who})
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(data))
		if path == "/preview" {
			req.Header.Set("Prefer", "respond-async")
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	call := func(method, path, data string, status int) string {
		t.Helper()
		rr := request(method, path, data, "owner")
		if rr.Code != status {
			t.Fatalf("%s %s status %d: %s", method, path, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	if !strings.Contains(call("GET", "/search?q=7791", "", 200), "EPSG:7791") {
		t.Fatal("missing CRS")
	}
	var policy workspace.ProjectionReview
	if err = json.Unmarshal([]byte(call("GET", "/policy", "", 200)), &policy); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"revision":%d,"preferred_read_crs":"EPSG:7791"}`, policy.Revision)
	call("PUT", "/policy", strings.ReplaceAll(body, "7791", "99999999"), 422)
	for _, q := range []string{"limit=0", "offset=-1", "limit=x"} {
		call("PUT", "/policy?"+q, body, 400)
		call("POST", "/preview?"+q, body, 400)
		current, err := db.GetProjectionSettings(t.Context(), ws.ID)
		if err != nil || current.Revision != policy.Revision || current.PreferredReadCRS != "" {
			t.Fatal(current, err)
		}
	}
	var ticket map[string]any
	if err = json.Unmarshal([]byte(call("POST", "/preview", body, 202)), &ticket); err != nil {
		t.Fatal(err)
	}
	path := "/tasks/" + ticket["id"].(string)
	if request("GET", path, "", "other").Code != http.StatusNotFound {
		t.Fatal("cross-user disclosure")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response := request("GET", path, "", "owner")
		if response.Code == 200 {
			break
		}
		if response.Code != 202 || time.Now().After(deadline) {
			t.Fatal(response.Body.String())
		}
		time.Sleep(time.Millisecond)
	}
	call("PUT", "/policy", body, 200)
	call("GET", path, "", 409)
	call("DELETE", path, "", 204)
	call("GET", path, "", 404)
	call("PUT", "/policy", body, 409)
	data, err := os.ReadFile("../../testing/fixtures/projections/Italy7791.json")
	if err != nil {
		t.Fatal(err)
	}
	defer tiles.ReplaceCustomTileMatrixSets(nil)
	call("POST", "/grid", string(data), 200)
	if tiles.GetTMSSRID("Italy7791") != 0 {
		t.Fatal("grid published during preview")
	}
	call("PUT", "/grid/Italy7791?revision=0", string(data), 200)
	call("PUT", "/grid/Italy7791?revision=0", string(data), 409)
	for _, name := range []string{"WebMercatorQuad", "WorldCRS84Quad"} {
		var record store.TileMatrixSetRecord
		if err := json.Unmarshal([]byte(call("GET", "/grid/"+name, "", 200)), &record); err != nil || record.ID != name || !strings.Contains(string(record.Definition), "tileMatrices") {
			t.Fatal(name, err)
		}
	}
	changed := strings.Replace(string(data), "Synthetic Italy7791", "Changed", 1)
	preview := func() string {
		var review struct {
			Token string `json:"impact_token"`
		}
		if err := json.Unmarshal([]byte(call("POST", "/grid", changed, 200)), &review); err != nil || review.Token == "" {
			t.Fatal(err)
		}
		return review.Token
	}
	stale := preview()
	settings, err := db.GetOGCTilesAPISettings(t.Context(), ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	settings.Settings.TileMatrixSets = []string{"Italy7791"}
	if err = reg.UpdateOGCTilesAPISettings(t.Context(), ws.ID, *settings); err != nil {
		t.Fatal(err)
	}
	base := "/grid/Italy7791?revision=1&confirm_in_use=true&impact_token="
	call("PUT", base+stale, changed, 409)
	token := preview()
	call("PUT", base+token, string(data), 409)
	call("PUT", base+token, changed, 200)
	if grid, err := tiles.GetTileMatrixSetDefinition("Italy7791"); err != nil || grid.Title != "Changed" {
		t.Fatal(grid, err)
	}
	current, _ := reg.GetByID(ws.ID)
	if durable, err := db.GetCapabilitiesRevision(t.Context(), ws.ID); err != nil || current.CapabilitiesRevision() != durable {
		t.Fatal(durable, current.CapabilitiesRevision(), err)
	}
	h.cfg.Tiles.MaxZoom = 1
	call("POST", "/grid", string(data), 422)
}

func BenchmarkProjectionSearch(b *testing.B) {
	h := &handler{}
	for _, q := range []string{"7791", "Lambert", "EPSG:99999999"} {
		b.Run(q, func(b *testing.B) {
			req := httptest.NewRequest("GET", "/projections?q="+q, nil)
			h.searchProjections(httptest.NewRecorder(), req)
			b.ReportAllocs()
			for b.Loop() {
				rr := httptest.NewRecorder()
				h.searchProjections(rr, req)
				if rr.Code != 200 {
					b.Fatal(rr.Code)
				}
			}
		})
	}
}
