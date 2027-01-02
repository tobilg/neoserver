package tiles

import (
	"math"
	"sync"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

// A bounded cache of transformed publication extents avoids opening native
// transformation handles on tile hits. Keys include the verified operation.
type limitKey struct {
	extent      store.SpatialExtent
	target      int
	fingerprint string
}

var limitBounds = struct {
	sync.RWMutex
	entries map[limitKey][4]float64
}{entries: make(map[limitKey][4]float64)}

func gridExtent(resource *workspace.PublishedResource, e store.SpatialExtent, srid int) ([4]float64, error) {
	b := [4]float64{e.MinX, e.MinY, e.MaxX, e.MaxY}
	if e.SRID == srid {
		return b, nil
	}
	key := limitKey{extent: e, target: srid}
	if p := resource.ProjectionPlan(); p != nil {
		key.fingerprint = p.GridFingerprint
	}
	limitBounds.RLock()
	cached, ok := limitBounds.entries[key]
	limitBounds.RUnlock()
	if ok {
		return cached, nil
	}
	out, err := crs.TransformBounds(b, e.SRID, srid)
	if err == nil {
		limitBounds.Lock()
		if len(limitBounds.entries) >= 4096 {
			clear(limitBounds.entries)
		}
		limitBounds.entries[key] = out
		limitBounds.Unlock()
	}
	return out, err
}

// ResourceExtent returns the known publication envelope in this grid's XY
// coordinates. Unknown or stale extents cannot justify excluding any tile.
func (grid GridSnapshot) ResourceExtent(resource *workspace.PublishedResource) ([4]float64, bool) {
	if resource == nil || grid.definition == nil {
		return [4]float64{}, false
	}
	var extent *store.SpatialExtent
	switch {
	case resource.Archive != nil:
		b := resource.Archive.Metadata.Bounds
		if len(b) != 4 || b[0] >= b[2] || b[1] >= b[3] {
			return [4]float64{}, false
		}
		extent = &store.SpatialExtent{MinX: b[0], MinY: b[1], MaxX: b[2], MaxY: b[3], SRID: 4326}
	case resource.Layer != nil:
		extent = resource.Layer.NativeExtent
	case resource.Coverage != nil:
		extent = resource.Coverage.NativeExtent
	case resource.Group != nil:
		extent = resource.Group.NativeExtent
	}
	if extent == nil || extent.Stale || extent.SRID <= 0 {
		return [4]float64{}, false
	}
	bbox, err := gridExtent(resource, *extent, grid.SRID())
	if err != nil {
		return [4]float64{}, false
	}
	for i := range 2 {
		if math.IsNaN(bbox[i]) || math.IsNaN(bbox[i+2]) || math.IsInf(bbox[i], 0) || math.IsInf(bbox[i+2], 0) || bbox[i] > bbox[i+2] {
			return [4]float64{}, false
		}
		if bbox[i] == bbox[i+2] {
			bbox[i] = math.Nextafter(bbox[i], math.Inf(-1))
			bbox[i+2] = math.Nextafter(bbox[i+2], math.Inf(1))
		}
	}
	return bbox, true
}

// IntersectsResource compares the actual grid footprint, since two grids
// in the same CRS may cover entirely different regions.
func (g GridSnapshot) IntersectsResource(r *workspace.PublishedResource) bool {
	if g.definition == nil || r == nil {
		return false
	}
	if g.definition.grid == nil {
		return true // legacy definitions have no verified common footprint
	}
	b, known := g.ResourceExtent(r)
	if !known {
		return true
	}
	extent := g.definition.grid.Bounds()
	return b[0] < extent[2] && b[2] > extent[0] && b[1] < extent[3] && b[3] > extent[1]
}
