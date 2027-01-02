package workspace

import (
	"context"
	"reflect"
	"time"

	"github.com/tobilg/neoserver/internal/store"
)

// ServiceAvailable reports runtime presence without making a network request.
func (r *Registry) ServiceAvailable(workspaceID, serviceID string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ws := r.workspacesByID[workspaceID]
	if ws == nil {
		return false
	}
	svc := ws.Services[serviceID]
	return svc != nil && svc.Enabled && svc.backend() != nil && !r.quiescedServices[serviceID]
}

// RecoverUnavailable retries startup failures sequentially. Once all sources
// have opened there is no further polling or background database traffic.
func (r *Registry) RecoverUnavailable(ctx context.Context, interval time.Duration) {
	if r.dataSourceFactory == nil {
		return
	}
	type target struct{ workspace, service string }
	for ctx.Err() == nil {
		var pending []target
		r.mu.RLock()
		for _, ws := range r.workspaces {
			for _, svc := range ws.Services {
				if svc.Enabled && svc.backend() == nil && !r.quiescedServices[svc.ID] {
					pending = append(pending, target{ws.ID, svc.ID})
				}
			}
		}
		r.mu.RUnlock()
		if len(pending) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		for _, item := range pending {
			if ctx.Err() != nil {
				return
			}
			r.reopen(ctx, item.workspace, item.service)
		}
	}
}

func (r *Registry) reopen(ctx context.Context, workspaceID, id string) {
	lock := r.serviceUpdateLock(id)
	if !lock.TryLock() {
		return
	}
	defer lock.Unlock()
	r.mu.RLock()
	ws := r.workspacesByID[workspaceID]
	if ws == nil || r.quiescedServices[id] {
		r.mu.RUnlock()
		return
	}
	svc := ws.Services[id]
	if svc == nil || !svc.Enabled || svc.backend() != nil {
		r.mu.RUnlock()
		return
	}
	candidate := snapshotService(svc)
	revision := ws.CapabilitiesRevision()
	checks := r.compiler(ws, cloneMetadata(ws.projectionSettings))
	r.mu.RUnlock()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ds, err := r.PrepareSource(ctx, &store.Service{ID: id, WorkspaceID: workspaceID, Name: candidate.Name, Enabled: true, Type: candidate.Type, ConnectionInfo: candidate.ConnectionInfo, CacheSettings: candidate.CacheSettings})
	if err != nil {
		return
	}
	candidate.install(ds)
	original := cloneMetadata(candidate.Layers)
	quarantineInvalidSQLViews(ctx, candidate)
	if err := checks.service(ctx, candidate); err != nil {
		_ = ds.Close()
		return
	}
	r.mu.Lock()
	// Deletion, quiescing, and layer edits can proceed during preparation.
	if ctx.Err() != nil || r.workspacesByID[workspaceID] != ws || ws.Services[id] != svc || ws.CapabilitiesRevision() != revision || r.quiescedServices[id] || svc.backend() != nil || !svc.Enabled || !reflect.DeepEqual(original, svc.Layers) {
		r.mu.Unlock()
		_ = ds.Close()
		return
	}
	svc.Layers = candidate.Layers
	if err := r.reconcileArchive(ctx, svc, ds); err != nil {
		r.mu.Unlock()
		ds.Close()
		return
	}
	svc.install(ds)
	svc.publishPlans(candidate)
	r.rebuildGroups(ws)
	ws.TileRevision++
	r.mu.Unlock()
	r.invalidateWorkspaceCache(workspaceID)
	r.logger.Info("data source recovered", "workspace", workspaceID, "service", id)
}
