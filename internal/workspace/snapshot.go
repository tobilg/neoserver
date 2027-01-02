package workspace

import (
	"reflect"
	"sync"

	"github.com/tobilg/neoserver/internal/datasource"
)

// cloneMetadata copies mutable configuration trees. Runtime handles and compiled
// style documents are deliberately managed separately, never reflected/cloned.
func cloneMetadata[T any](input T) T {
	value := reflect.ValueOf(input)
	if !value.IsValid() {
		return input
	}
	return cloneValue(value).Interface().(T)
}

func cloneValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(cloneValue(v.Elem()))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(cloneValue(v.Elem()))
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneValue(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneValue(iter.Value()))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath == "" {
				out.Field(i).Set(cloneValue(v.Field(i)))
			}
		}
		return out
	default:
		return v
	}
}

func snapshotService(service *Service) *Service {
	if service == nil {
		return nil
	}
	out := *service
	out.ConnectionInfo = cloneMetadata(service.ConnectionInfo)
	out.CacheSettings = cloneMetadata(service.CacheSettings)
	out.Layers = cloneMetadata(service.Layers)
	out.Archive = cloneMetadata(service.Archive)
	out.Coverages = cloneMetadata(service.Coverages)
	return &out
}

func snapshotWorkspace(ws *Workspace) *Workspace {
	if ws == nil {
		return nil
	}
	out := &Workspace{projectionSettings: cloneMetadata(ws.projectionSettings), ID: ws.ID, Name: ws.Name, Description: ws.Description, TileRevision: ws.TileRevision, capabilitiesRevision: revisionCell(ws.CapabilitiesRevision()), StyleAssetDigest: ws.StyleAssetDigest,
		StyleAssets: cloneMetadata(ws.StyleAssets),
		Settings:    cloneMetadata(ws.Settings), Groups: cloneMetadata(ws.Groups), dataState: ws.dataState,
		Services: make(map[string]*Service, len(ws.Services)), Styles: make(map[string]*Style, len(ws.Styles))}
	for id, service := range ws.Services {
		out.Services[id] = snapshotService(service)
	}
	for name, style := range ws.Styles {
		copy := *style
		copy.Diagnostics = cloneMetadata(style.Diagnostics)
		copy.ValidationErrors = cloneMetadata(style.ValidationErrors)
		out.Styles[name] = &copy // Document is immutable after compilation.
	}
	return out
}

// Every registry write can replace handles or mutate nested metadata. Drop
// cached read views before releasing the writer lock, never after. Existing
// readers keep their frozen generation and leases until they finish.
type registryMutex struct {
	sync.RWMutex
	views sync.Map // *Workspace -> *readView
}

func (m *registryMutex) Unlock() { m.views.Clear(); m.RWMutex.Unlock() }

type readView struct {
	mu sync.Mutex
	ws *Workspace
}

type sourceReference struct {
	readers int
	retired bool
}

// acquireLocked snapshots under the registry lock, then leases every handle.
// No registry lock survives this call; slow requests/jobs cannot block writers.
func (r *Registry) acquireLocked(ws *Workspace) (*Workspace, func(), bool) {
	if ws == nil {
		return nil, func() {}, false
	}
	return r.leaseLocked(snapshotWorkspace(ws))
}

func (r *Registry) leaseLocked(ws *Workspace) (*Workspace, func(), bool) {
	sources := make([]datasource.Backend, 0, len(ws.Services))
	r.sourcesMu.Lock()
	if r.sources == nil {
		r.sources = make(map[datasource.Backend]*sourceReference)
	}
	for _, service := range ws.Services {
		if source := service.backend(); source != nil {
			ref := r.sources[source]
			if ref == nil {
				ref = &sourceReference{}
				r.sources[source] = ref
			}
			ref.readers++
			sources = append(sources, source)
		}
	}
	r.sourcesMu.Unlock()
	var once sync.Once
	return ws, func() {
		once.Do(func() {
			// Release the snapshot's leases together, as on acquisition.
			// Closing native backends must happen outside the registry lock.
			retired := sources[:0]
			r.sourcesMu.Lock()
			for _, source := range sources {
				ref := r.sources[source]
				ref.readers--
				if ref.readers == 0 && ref.retired {
					delete(r.sources, source)
					retired = append(retired, source)
				}
			}
			r.sourcesMu.Unlock()
			for _, source := range retired {
				_ = source.Close()
			}
		})
	}, true
}

// retireSource is called after removing a handle from the live graph. Existing
// snapshots retain it until their last reader releases; new readers cannot get it.
func (r *Registry) retireSource(source datasource.Backend) {
	if source == nil {
		return
	}
	r.sourcesMu.Lock()
	ref := r.sources[source]
	closeNow := ref == nil || ref.readers == 0
	if closeNow {
		delete(r.sources, source)
	} else {
		ref.retired = true
	}
	r.sourcesMu.Unlock()
	if closeNow {
		_ = source.Close()
	}
}

func (r *Registry) AcquireByID(id string) (*Workspace, func(), bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.acquireLocked(r.workspacesByID[id])
}

func (r *Registry) serviceUpdateLock(id string) *sync.Mutex {
	value, _ := r.serviceUpdates.LoadOrStore(id, &sync.Mutex{})
	return value.(*sync.Mutex)
}

func (r *Registry) removeServiceLocked(ws *Workspace, id string) {
	if r.quiescedServices == nil {
		r.quiescedServices = make(map[string]bool)
	}
	r.quiescedServices[id] = true
	if service := ws.Services[id]; service != nil {
		for _, l := range service.Layers {
			ws.forgetProjection("layer", l.ID)
		}
		for _, cov := range service.Coverages {
			ws.forgetProjection("coverage", cov.ID)
		}
		delete(ws.Services, id)
		r.retireSource(service.backend())
	}
}
