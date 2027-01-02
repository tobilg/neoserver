package workspace

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sync/semaphore"

	"github.com/tobilg/neoserver/internal/store"
)

// A tile request can consult both its frozen workspace and the process grid
// directory. Drain only affected workspaces during the final swap, never
// while probing sources. The writer deadline bounds waits for slow clients.
const gridReaders int64 = 1 << 32

type gridGate struct {
	once    sync.Once
	permits *semaphore.Weighted
}

func (g *gridGate) semaphore() *semaphore.Weighted {
	g.once.Do(func() { g.permits = semaphore.NewWeighted(gridReaders) })
	return g.permits
}

func (r *Registry) guardGridRequest(w http.ResponseWriter, req *http.Request, name string) (func(), bool) {
	path := chi.RouteContext(req.Context()).RoutePath
	service, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if service != "ogc-tiles" && service != "wmts" {
		return nil, true
	}
	r.mu.RLock()
	ws := r.workspaces[name]
	r.mu.RUnlock()
	if ws == nil {
		http.NotFound(w, req)
		return nil, false
	}
	gate := ws.gridGate.semaphore()
	if err := gate.Acquire(req.Context(), 1); err != nil {
		http.Error(w, "Grid change interrupted request", http.StatusServiceUnavailable)
		return nil, false
	}
	return func() { gate.Release(1) }, true
}

type GridDependency struct {
	ID, Name               string
	Revision, TileRevision int64
}

func (r *Registry) GridDependencies(grid string) []GridDependency {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var refs []GridDependency
	for _, ws := range r.workspacesByID {
		if ws.Settings != nil && slices.Contains(ws.Settings.OGCTilesAPI.Settings.TileMatrixSets, grid) {
			refs = append(refs, GridDependency{ws.ID, ws.Name, ws.CapabilitiesRevision(), ws.TileRevision})
		}
	}
	slices.SortFunc(refs, func(a, b GridDependency) int { return strings.Compare(a.ID, b.ID) })
	return refs
}

// PublishGrid prepares each affected workspace with the candidate resolver.
// After the checked commit only infallible pointer swaps remain.
func (r *Registry) PublishGrid(ctx context.Context, grid string, srid int, refs []GridDependency, commit func() error, publish func()) error {
	resolver := &Registry{gridSRID: func(id string) int {
		if id == grid {
			return srid
		}
		if r.gridSRID == nil {
			return 0
		}
		return r.gridSRID(id)
	}}
	candidates := make(map[string]*Workspace, len(refs))
	for _, ref := range refs {
		next, release, ok := r.AcquireByID(ref.ID)
		if !ok || next.CapabilitiesRevision() != ref.Revision || next.TileRevision != ref.TileRevision {
			release()
			return store.ErrProjectionConflict
		}
		err := resolver.compiler(next, next.projectionSettings).compile(ctx, next)
		release()
		if err != nil {
			return err
		}
		candidates[ref.ID] = next
	}
	// Dependencies are sorted by ID. Never wait for active requests with
	// a registry lock held, since they may need to acquire a source lease.
	for _, ref := range refs {
		r.mu.RLock()
		active := r.workspacesByID[ref.ID]
		r.mu.RUnlock()
		if active == nil {
			return store.ErrProjectionConflict
		}
		gate := active.gridGate.semaphore()
		if err := gate.Acquire(ctx, gridReaders); err != nil {
			return err
		}
		defer gate.Release(gridReaders)
	}
	r.publicationMu.Lock()
	defer r.publicationMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ref := range refs {
		active := r.workspacesByID[ref.ID]
		if active == nil || active.CapabilitiesRevision() != ref.Revision || active.TileRevision != ref.TileRevision {
			return store.ErrProjectionConflict
		}
	}
	if err := commit(); err != nil {
		return err
	}
	publish()
	for id, next := range candidates {
		active := r.workspacesByID[id]
		active.publishPlans(next)
		if cell := active.capabilitiesRevision; cell != nil {
			cell.CompareAndSwap(next.CapabilitiesRevision(), next.CapabilitiesRevision()+1)
		}
		if r.cache != nil {
			r.cache.InvalidateWorkspace(id)
		}
	}
	r.notifyPublicationChange()
	return nil
}
