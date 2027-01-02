package workspace

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash/maphash"
	"slices"
	"time"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
)

// Sources share a bounded set of locks. Hash collisions only serialize
// unrelated validations, and deleted services leave no entries behind.
var validationSlots = make(chan struct{}, 4)
var sourceSeed = maphash.MakeSeed()
var sourceSlots = func() (out [128]chan struct{}) {
	for i := range out {
		out[i] = make(chan struct{}, 1)
	}
	return
}()

func validationSlot(ctx context.Context, id string) (func(), error) {
	defer observeProjection(ctx, time.Now(), "queue")
	source := sourceSlots[maphash.String(sourceSeed, id)%uint64(len(sourceSlots))]
	select {
	case source <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case validationSlots <- struct{}{}:
	case <-ctx.Done():
		<-source
		return nil, ctx.Err()
	}
	return func() { <-validationSlots; <-source }, nil
}

type checkResult struct{ fingerprint, reason string }

// A projectionCompiler belongs to a single validation pass. Only immutable plans
// survive publication. Each data source gets its own memoized checks.
type projectionCompiler struct {
	advance              func()
	wcsSubset, wcsOutput []string
	settings             projection.Settings
	overrides            map[string]projection.Override
	grids                []int
	sources              map[string]sourceMetadata
	results              map[projection.Probe]checkResult // reset at each service boundary
}

func (r *Registry) compiler(ws *Workspace, s projection.Settings) *projectionCompiler {
	c := &projectionCompiler{settings: s, overrides: make(map[string]projection.Override, len(s.ResourceOverrides))}
	for _, o := range s.ResourceOverrides {
		c.overrides[o.Kind+"/"+o.ID] = o
	}
	if ws.Settings != nil && slices.Contains(ws.Settings.WCS.Extensions, "crs") {
		c.wcsSubset, c.wcsOutput = ws.Settings.WCS.AllowedSubsettingCRS, ws.Settings.WCS.AllowedOutputCRS
	}
	if ws.Settings != nil && r.gridSRID != nil {
		for _, id := range ws.Settings.OGCTilesAPI.Settings.TileMatrixSets {
			if code := r.gridSRID(id); code > 0 && code != 3857 && code != 4326 && !slices.Contains(c.grids, code) {
				c.grids = append(c.grids, code)
			}
		}
	}
	slices.Sort(c.grids)
	return c
}

func (c *projectionCompiler) verify(ctx context.Context, svc *Service, p projection.Probe) checkResult {
	if prev, ok := c.results[p]; ok {
		countProjection(ctx, prev.reason, true)
		return prev
	}
	v := checkResult{reason: "Check source availability and source CRS metadata."}
	if p.Source > 0 && svc.backend() != nil {
		start := time.Now()
		fp, err := datasource.VerifyProjection(ctx, svc.backend(), p)
		observeProjection(ctx, start, "verify")
		if err == nil {
			v = checkResult{fingerprint: fp}
		} else {
			v.reason = datasource.ProjectionReason(err)
		}
	}
	if c.results == nil {
		c.results = make(map[projection.Probe]checkResult)
	}
	countProjection(ctx, v.reason, false)
	c.results[p] = v
	return v
}

type sourceMetadata struct {
	probe projection.Probe
	info  *publishedCoverageInfo
}

func nativeProbe(ctx context.Context, r *PublishedResource) sourceMetadata {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var p projection.Probe
	var metadata *publishedCoverageInfo
	if l := r.Layer; l != nil && r.Service.DataSource != nil {
		info, err := l.FeatureInfo(ctx, r.Service.DataSource)
		if err == nil && info != nil {
			p.Source = info.SRID
			if e := info.Extent; e != nil && e.SRID == p.Source {
				p.Bounds = [4]float64{e.MinX, e.MinY, e.MaxX, e.MaxY}
			}
		}
	} else if cov := r.Coverage; cov != nil && r.Service.CoverageSource != nil {
		p.Coverage = true
		info, err := r.Service.CoverageSource.GetCoverageInfo(ctx, cov.SourceCoverage)
		if err == nil && info != nil {
			metadata = &publishedCoverageInfo{CoverageInfo: cloneMetadata(info), descriptor: cov.sourceDescriptor(ctx, r.Service.CoverageSource, info)}
			p.Source, p.Bounds = info.SRID, info.Envelope
			if p.Source == 0 {
				p.Source, _ = crs.Parse(info.CRS)
			}
		}
	}
	return sourceMetadata{probe: p, info: metadata}
}

// For regional tiles only the part of a global layer inside the target
// area is relevant. Retain the stricter whole-layer test for downloads.
func regionalProbe(p projection.Probe) (projection.Probe, bool) {
	if p.Source == p.Target || p.Bounds == [4]float64{} || p.Source == 0 {
		return p, true
	}
	d, err := crs.Resolve(crs.ToEPSG(p.Target))
	if err != nil {
		return p, false
	}
	b, err := crs.TransformBounds(d.Bounds, 4326, p.Source)
	if err != nil {
		return p, true
	}
	for i := range 2 {
		p.Bounds[i] = max(p.Bounds[i], b[i])
		p.Bounds[i+2] = min(p.Bounds[i+2], b[i+2])
		if p.Bounds[i] > p.Bounds[i+2] {
			return p, false
		}
	}
	return p, true
}

func (c *projectionCompiler) plan(ctx context.Context, r *PublishedResource) (plan *projection.Plan) {
	var kind, id, target string
	if r.Layer != nil {
		kind, id, target = "layer", r.Layer.ID, r.Layer.TargetCRS
	} else {
		kind, id, target = "coverage", r.Coverage.ID, r.Coverage.TargetCRS
	}
	o := c.overrides[kind+"/"+id]
	preferred := c.settings.PreferredReadCRS
	allowed := func(code string) bool {
		return o.AdditionalReadCRS == nil || slices.Contains(*o.AdditionalReadCRS, code)
	}
	if target == "" && allowed(preferred) {
		target = preferred
		kind = "workspace"
	}
	reads := slices.Clone(c.settings.AdditionalReadCRS)
	if preferred != "" && !slices.Contains(reads, preferred) {
		reads = append(reads, preferred)
	}
	if target != "" && !slices.Contains(reads, target) {
		reads = append(reads, target)
	}
	managed := len(reads)+len(o.AdditionalWriteCRS)+len(c.grids) > 0
	if r.Layer != nil {
		defer func() { r.Layer.mapMetadata = compileMapMetadata(plan, r.Layer.NativeExtent) }()
	}
	if !managed && r.Layer != nil {
		return nil
	}
	var key string
	if r.Layer != nil && !r.Layer.IsSQLView {
		key = "layer/" + r.Layer.SourceLayer
	}
	if r.Coverage != nil {
		key = "coverage/" + r.Coverage.SourceCoverage
	}
	source, found := c.sources[key]
	if !found {
		source = nativeProbe(ctx, r)
		if key != "" {
			if c.sources == nil {
				c.sources = map[string]sourceMetadata{}
			}
			c.sources[key] = source
		}
	}
	native := source.probe
	if cov := r.Coverage; cov != nil {
		cov.coverageInfo = source.info
		defer func() { cov.mapMetadata = compileMapMetadata(plan, coverageExtent(cov.coverageInfo, native.Source)) }()
		if !managed && len(c.wcsSubset)+len(c.wcsOutput) == 0 {
			return nil
		}
	}
	// Distinct publications of the same table can have different, independently
	// stale envelopes. Only the source lookup can be reused across them.
	if r.Layer != nil {
		if e := r.Layer.NativeExtent; e != nil && !e.Stale && e.SRID == native.Source {
			native.Bounds = [4]float64{e.MinX, e.MinY, e.MaxX, e.MaxY}
		}
	}
	plan = &projection.Plan{Native: native.Source}
	if target != "" {
		plan.TargetCode, plan.Origin = target, kind
		plan.Target, _ = crs.Parse(target)
	}
	issue := func(code, op, reason string) {
		plan.Issues = append(plan.Issues, projection.Issue{Code: "unavailable", CRS: code, Operation: op, Message: reason})
	}
	if r.Coverage != nil && len(c.wcsSubset)+len(c.wcsOutput) > 0 {
		verify := func(op string, values []string) []int {
			var ids []int
			for _, value := range values {
				p := native
				var err error
				p.Target, err = crs.Parse(value)
				if err != nil {
					issue(value, op, "Unsupported WCS projection.")
					continue
				}
				if p.Target == p.Source || slices.Contains(ids, p.Target) {
					continue
				}
				v := c.verify(ctx, r.Service, p)
				if v.reason != "" {
					issue(value, op, v.reason)
					continue
				}
				ids = append(ids, p.Target)
			}
			return ids
		}
		plan.WCS = &projection.WCSOperations{Subsetting: verify("wcs-subset", c.wcsSubset), Output: verify("wcs-output", c.wcsOutput)}
	}
	hash := sha256.New()
	for _, code := range reads {
		if !allowed(code) {
			if code == target {
				issue(code, "target", "Include the target in this resource's allowed read projections or clear it.")
			}
			continue
		}
		p := native
		p.Target, _ = crs.Parse(code)
		v := c.verify(ctx, r.Service, p)
		if v.reason != "" {
			issue(code, "read", v.reason)
			continue
		}
		if !slices.Contains(plan.Read, p.Target) {
			plan.Read = append(plan.Read, p.Target)
		}
		fmt.Fprint(hash, "read/", code, v.fingerprint)
	}
	if kind == "workspace" && !plan.AllowsRead(plan.Target) {
		plan.Target, plan.TargetCode, plan.Origin = 0, "", ""
	}
	for _, code := range o.AdditionalWriteCRS {
		p := native
		p.Target, _ = crs.Parse(code)
		p.Write = true
		v := c.verify(ctx, r.Service, p)
		if v.reason != "" {
			issue(code, "write", v.reason)
			continue
		}
		plan.Write = append(plan.Write, p.Target)
		fmt.Fprint(hash, "write/", code, v.fingerprint)
	}
	gridHash := sha256.New()
	for _, srid := range c.grids {
		p := native
		p.Target = srid
		p, ok := regionalProbe(p)
		if !ok {
			issue(crs.ToEPSG(srid), "grid", "No overlap with the projection area of use.")
			continue
		}
		v := c.verify(ctx, r.Service, p)
		if v.reason != "" {
			issue(crs.ToEPSG(srid), "grid", v.reason)
			continue
		}
		plan.Grids = append(plan.Grids, srid)
		fmt.Fprint(gridHash, v.fingerprint)
	}
	if len(plan.Grids) > 0 {
		plan.GridFingerprint = fmt.Sprintf("%x", gridHash.Sum(nil))
	}
	fmt.Fprint(hash, plan.TargetCode, plan.GridFingerprint)
	plan.Fingerprint = fmt.Sprintf("%x", hash.Sum(nil))
	return plan
}

func (c *projectionCompiler) groups(ws *Workspace) {
	if len(ws.Groups) == 0 {
		return
	}
	// Index once. Walking all services per member would be quadratic.
	plans := make(map[string]*projection.Plan)
	for _, svc := range ws.Services {
		if !svc.Enabled {
			continue
		}
		for id, l := range svc.Layers {
			if l.Enabled {
				plans[id] = l.Projection
			}
		}
		for id, cov := range svc.Coverages {
			if cov.Enabled {
				plans[id] = cov.Projection
			}
		}
	}
	var visit func(string) *projection.Plan
	visit = func(id string) *projection.Plan {
		if p, done := plans[id]; done {
			return p
		}
		g := ws.Groups[id]
		if g == nil || !g.Enabled {
			return nil
		}
		plans[id] = nil
		var p *projection.Plan
		h, gh := sha256.New(), sha256.New()
		for i, m := range g.Members {
			child := visit(m.Resource)
			if child == nil {
				p = nil
				break
			}
			fmt.Fprint(h, child.Fingerprint)
			fmt.Fprint(gh, child.GridFingerprint)
			if i == 0 {
				p = &projection.Plan{TargetCode: child.TargetCode, Target: child.Target, Read: slices.Clone(child.Read), Grids: slices.Clone(child.Grids)}
			} else {
				if p.TargetCode != child.TargetCode {
					p.Target, p.TargetCode = 0, ""
				}
				p.Read = slices.DeleteFunc(p.Read, func(n int) bool { return !child.AllowsRead(n) })
				p.Grids = slices.DeleteFunc(p.Grids, func(n int) bool { return !child.AllowsGrid(n) })
			}
		}
		if p != nil {
			if list := c.overrides["group/"+g.ID].AdditionalReadCRS; list != nil {
				p.Read = slices.DeleteFunc(p.Read, func(n int) bool { return !slices.Contains(*list, crs.ToEPSG(n)) })
			}
			if !p.AllowsRead(p.Target) {
				p.Target, p.TargetCode = 0, ""
			} else {
				p.Origin = "group"
			}
			if len(p.Grids) > 0 {
				p.GridFingerprint = fmt.Sprintf("%x", gh.Sum(nil))
			}
			fmt.Fprint(h, p.Read, p.Grids)
			p.Fingerprint = fmt.Sprintf("%x", h.Sum(nil))
		}
		plans[id], g.Projection = p, p
		return p
	}
	for id, g := range ws.Groups {
		g.Projection = visit(id)
		g.mapMetadata = compileMapMetadata(g.Projection, g.NativeExtent)
		if c.advance != nil {
			c.advance()
		}
	}
}

func (c *projectionCompiler) service(ctx context.Context, s *Service) error {
	if s == nil || s.Type.IsTileArchive() {
		return nil
	}
	release, err := validationSlot(ctx, s.ID)
	if err != nil {
		return err
	}
	defer release()
	c.results = nil
	c.sources = nil

	for _, l := range s.Layers {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.Projection = c.plan(ctx, &PublishedResource{Layer: l, Service: s})
		if c.advance != nil {
			c.advance()
		}
	}
	for _, cov := range s.Coverages {
		if err := ctx.Err(); err != nil {
			return err
		}
		cov.Projection = c.plan(ctx, &PublishedResource{Coverage: cov, Service: s})
		if c.advance != nil {
			c.advance()
		}
	}
	return ctx.Err()
}

func (c *projectionCompiler) compile(ctx context.Context, ws *Workspace) error {
	defer observeProjection(ctx, time.Now(), "refresh")
	for _, s := range ws.Services {
		if err := c.service(ctx, s); err != nil {
			return err
		}
	}
	c.groups(ws)
	ws.projectionSettings = c.settings
	return nil
}
