package workspace

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/datasource/tilearchive"
	"github.com/tobilg/neoserver/internal/store"
)

var ErrArchiveIncompatible = errors.New("incompatible archive service or replacement")

func (r *Registry) SetArchiveFactory(f *tilearchive.Factory) { r.archives = f }

func (s *Service) backend() datasource.Backend {
	if s.ArchiveSource != nil {
		return s.ArchiveSource
	}
	return s.DataSource
}

func (s *Service) install(b datasource.Backend) {
	s.DataSource, _ = b.(datasource.DataSource)
	s.CoverageSource, _ = b.(datasource.CoverageDataSource)
	s.ArchiveSource, _ = b.(*tilearchive.Reader)
}

// Reconcile startup and recovery with the accepted publication. Never silently
// switch a live public URL from vector to raster or to another image format.
func (r *Registry) reconcileArchive(ctx context.Context, svc *Service, b datasource.Backend) error {
	if svc.Archive == nil {
		return nil
	}
	reader, ok := b.(*tilearchive.Reader)
	if !ok || svc.Archive.Metadata.Format != reader.Metadata().Format {
		return ErrArchiveIncompatible
	}
	if reflect.DeepEqual(svc.Archive.Metadata, reader.Metadata()) {
		return nil
	}
	a := cloneMetadata(svc.Archive)
	a.Metadata = reader.Metadata()
	a.Generation++
	if err := r.store.(store.ArchiveStore).SaveTileArchive(ctx, a, false); err != nil {
		return err
	}
	svc.Archive = a
	r.refreshCapabilitiesRevision(ctx, a.WorkspaceID)
	return nil
}

// TileResource and VisibleArchives are intentionally separate from WMS, groups
// and cache jobs. A publication's internal MVT layers share its audience.
func (w *Workspace) TileResource(id string) *PublishedResource {
	if res := w.GetResource(id); res != nil {
		return res
	}
	return w.ArchiveResource(id)
}

func (w *Workspace) ArchiveResource(id string) *PublishedResource {
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, s := range w.Services {
		if s.Enabled && s.Archive != nil && s.Archive.Enabled && s.Archive.PublicID == id {
			return &PublishedResource{Kind: ResourceArchive, Archive: s.Archive, Service: s}
		}
	}
	return nil
}

func (r *PublishedResource) ArchiveVisible(role string) bool {
	a := r.Archive
	return a != nil && a.Enabled && r.Service != nil && r.Service.Enabled && (a.Public || role == "super_admin" || len(a.AllowedRoles) == 0 || slices.Contains(a.AllowedRoles, role))
}

func (w *Workspace) VisibleArchives(role string) []*PublishedResource {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out []*PublishedResource
	for _, s := range w.Services {
		if s.Archive == nil {
			continue
		}
		res := &PublishedResource{Kind: ResourceArchive, Archive: s.Archive, Service: s}
		if res.ArchiveVisible(role) && s.ArchiveSource != nil {
			out = append(out, res)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PublicID() < out[j].PublicID() })
	return out
}

// ChangeArchive serializes publication, refresh and service updates. Potentially
// slow file and network preparation occurs before locking the live workspace.
func (r *Registry) ChangeArchive(ctx context.Context, wsID, serviceID string, a *store.TileArchive, create, refresh bool) (*store.TileArchive, error) {
	lock := r.serviceUpdateLock(serviceID)
	lock.Lock()
	defer lock.Unlock()
	persistence, ok := r.store.(store.ArchiveStore)
	if !ok {
		return nil, tilearchive.ErrUnavailable
	}
	var candidate *tilearchive.Reader
	if refresh || create {
		svc, err := r.store.GetService(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if svc.WorkspaceID != wsID || !svc.Type.IsTileArchive() {
			return nil, store.ErrNotFound
		}
		if !svc.Enabled {
			return nil, tilearchive.ErrUnavailable
		}
		candidate, err = r.archives.Open(ctx, svc)
		if err != nil {
			return nil, err
		}
		defer func() {
			if candidate != nil {
				candidate.Close()
			}
		}()
	}
	r.publicationMu.Lock()
	defer r.publicationMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	ws := r.workspacesByID[wsID]
	if ws == nil {
		return nil, store.ErrNotFound
	}
	svc := ws.GetService(serviceID)
	if svc == nil || !svc.Type.IsTileArchive() || r.quiescedServices[serviceID] {
		return nil, store.ErrNotFound
	}
	old := svc.Archive
	if create && old != nil {
		return nil, store.ErrDuplicateKey
	}
	if !create && old == nil {
		return nil, store.ErrNotFound
	}
	if refresh {
		a = cloneMetadata(old)
	}
	if a == nil {
		if err := persistence.DeleteTileArchive(ctx, wsID, serviceID); err != nil {
			return nil, err
		}
		svc.Archive = nil
	} else {
		a.ServiceID, a.WorkspaceID = serviceID, wsID
		if old != nil {
			a.ID, a.Generation, a.Metadata = old.ID, old.Generation+1, old.Metadata
		}
		if candidate != nil {
			a.Metadata = candidate.Metadata()
			if old != nil && old.Metadata.Format != a.Metadata.Format {
				return nil, ErrArchiveIncompatible
			}
		}
		if err := persistence.SaveTileArchive(ctx, a, create); err != nil {
			return nil, err
		}
		if candidate != nil {
			previous := svc.backend()
			svc.install(candidate)
			candidate = nil
			r.retireSource(previous)
		}
		svc.Archive = cloneMetadata(a)
	}
	r.invalidateCapabilitiesCache(wsID)
	return cloneMetadata(a), nil
}
