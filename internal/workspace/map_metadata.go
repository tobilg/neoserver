package workspace

import (
	"context"
	"errors"
	"slices"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
)

// MapMetadata stores immutable publication-time bounds in traditional XY.
// Authority order is applied by the protocol serializer.
type MapMetadata struct {
	Geographic          [4]float64
	HasGeographicExtent bool
	Boxes               []MapBounds
}
type MapBounds struct {
	Code          string
	SwapXY, Valid bool
	Bounds        [4]float64
}

type publishedCoverageInfo struct {
	*datasource.CoverageInfo
	descriptor *datasource.CoverageDescriptor
}

// Descriptor supplies read-only spatial and nonspatial axes from this publication.
func (c *Coverage) Descriptor(ctx context.Context, source datasource.CoverageDataSource, info *datasource.CoverageInfo) *datasource.CoverageDescriptor {
	if c.coverageInfo != nil {
		return c.coverageInfo.descriptor
	}
	return c.sourceDescriptor(ctx, source, info)
}

func (c *Coverage) sourceDescriptor(ctx context.Context, source datasource.CoverageDataSource, info *datasource.CoverageInfo) *datasource.CoverageDescriptor {
	if generalized, ok := source.(datasource.CoverageQueryDataSource); ok {
		if d, err := generalized.DescribeCoverage(ctx, c.SourceCoverage); err == nil && d != nil {
			return d
		}
	}
	return datasource.DescriptorFromInfo(c.SourceCoverage, info)
}

func coverageExtent(info *publishedCoverageInfo, srid int) *store.SpatialExtent {
	if info == nil {
		return nil
	}
	return &store.SpatialExtent{SRID: srid, MinX: info.Envelope[0], MinY: info.Envelope[1], MaxX: info.Envelope[2], MaxY: info.Envelope[3]}
}

// Info returns the read-only snapshot for this publication. Hand-built
// resources without publication metadata can still consult their source.
func (c *Coverage) Info(ctx context.Context, source datasource.CoverageDataSource) (*datasource.CoverageInfo, error) {
	if c.coverageInfo != nil {
		return c.coverageInfo.CoverageInfo, nil
	}
	if c.mapMetadata != nil || source == nil {
		return nil, errors.New("coverage metadata unavailable")
	}
	return source.GetCoverageInfo(ctx, c.SourceCoverage)
}

func (l *Layer) MapMetadata() *MapMetadata {
	if l.mapMetadata != nil {
		return l.mapMetadata
	}
	return compileMapMetadata(l.Projection, l.NativeExtent)
}
func (g *LayerGroup) MapMetadata() *MapMetadata {
	if g.mapMetadata != nil {
		return g.mapMetadata
	}
	return compileMapMetadata(g.Projection, g.NativeExtent)
}
func (c *Coverage) MapMetadata(info *datasource.CoverageInfo) *MapMetadata {
	if c.mapMetadata != nil {
		return c.mapMetadata
	}
	return compileMapMetadata(c.Projection, coverageExtent(&publishedCoverageInfo{CoverageInfo: info}, info.SRID))
}

func compileMapMetadata(p *projection.Plan, extent *store.SpatialExtent) *MapMetadata {
	ids := []int{4326, 3857}
	var source int
	var bbox [4]float64
	if extent != nil && !extent.Stale {
		source = extent.SRID
		bbox = [4]float64{extent.MinX, extent.MinY, extent.MaxX, extent.MaxY}
	}
	if p != nil && p.Native > 0 {
		ids = append(ids, p.Native)
	} else if source > 0 {
		ids = append(ids, source)
	}
	if p != nil {
		ids = append(ids, p.Read...)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	result := &MapMetadata{Geographic: [4]float64{-180, -90, 180, 90}, Boxes: make([]MapBounds, 0, len(ids))}
	for _, id := range ids {
		d, err := crs.Resolve(crs.ToEPSG(id))
		if err != nil {
			continue
		}
		box := MapBounds{Code: d.Code, SwapXY: d.SwapXY}
		if source > 0 {
			box.Bounds, err = crs.TransformBounds(bbox, source, id)
		} else {
			box.Bounds, err = crs.TransformBounds(d.Bounds, 4326, id)
		}
		if id == 4326 {
			if err == nil {
				result.Geographic = box.Bounds
				result.HasGeographicExtent = source > 0
			}
			box.Bounds = result.Geographic
		}
		box.Valid = err == nil || id == 4326
		result.Boxes = append(result.Boxes, box)
	}
	return result
}

// ManagesMapCRS distinguishes configured additions from legacy WMS requests.
// A workspace-level addition can be denied on an individual member.
func (w *Workspace) ManagesMapCRS(layers []string, srid int) bool {
	code := crs.ToEPSG(srid)
	if w.projectionSettings.PreferredReadCRS == code || slices.Contains(w.projectionSettings.AdditionalReadCRS, code) {
		return true
	}
	for _, name := range layers {
		p := w.GetResource(name).ProjectionPlan()
		if p != nil && (p.Target == srid || p.AllowsRead(srid)) {
			return true
		}
	}
	return false
}
