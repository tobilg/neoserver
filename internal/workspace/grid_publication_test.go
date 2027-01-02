package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tobilg/neoserver/internal/store"
)

func TestGridPublicationWaitsOnlyForAffectedTileRequests(t *testing.T) {
	r := NewRegistry(nil, nil)
	for _, name := range []string{"a", "b"} {
		ws := &Workspace{ID: name, Name: name, Settings: &store.WorkspaceSettings{}, capabilitiesRevision: revisionCell(3)}
		ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{name}
		r.workspacesByID[name] = ws
		r.workspaces[name] = ws
	}
	mux := chi.NewRouter()
	mux.Route("/workspaces/{workspaceId}", func(c chi.Router) {
		c.Use(Middleware(r))
		c.Get("/*", func(w http.ResponseWriter, req *http.Request) {
			ref := MustFromContext(req.Context())
			gate := r.workspacesByID[ref.ID].gridGate.semaphore()
			if gate.TryAcquire(gridReaders) {
				gate.Release(gridReaders)
				if req.URL.Path != "/workspaces/a/wfs" {
					t.Error("tile request failed to pin its generation")
				}
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			if err := r.PublishGrid(ctx, "a", 7791, r.GridDependencies("a"), func() error { t.Fatal("commit under old request"); return nil }, func() {}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			if err := r.PublishGrid(t.Context(), "b", 7791, r.GridDependencies("b"), func() error { return nil }, func() {}); err != nil {
				t.Fatal(err)
			}
		})
	})
	for _, path := range []string{"/workspaces/a/ogc-tiles/collections", "/workspaces/a/wmts", "/workspaces/a/wfs"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != 200 {
			t.Fatal(path, rr.Code)
		}
	}
}
