package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
)

var ErrInvalidProjection = errors.New("invalid projection settings")

// SetGridResolver installs the live grid lookup before Load. The registry
// does not depend on protocol packages or store native grid handles.
func (r *Registry) SetGridResolver(resolve func(string) int) { r.gridSRID = resolve }

func (r *PublishedResource) ProjectionPlan() *projection.Plan {
	switch {
	case r == nil:
		return nil
	case r.Layer != nil:
		return r.Layer.Projection
	case r.Coverage != nil:
		return r.Coverage.Projection
	case r.Group != nil:
		return r.Group.Projection
	}
	return nil
}

// ProjectionResource pairs the effective publication with its dry-run comparison.
type ProjectionResource struct {
	Kind     string           `json:"kind"`
	ID       string           `json:"id"`
	PublicID string           `json:"public_id"`
	Plan     *projection.Plan `json:"plan,omitempty"`
	Previous *projection.Plan `json:"previous,omitempty"`
}

// ProjectionReview is scoped to one workspace and its catalog revision.
type ProjectionReview struct {
	projection.Settings
	Resources      []ProjectionResource `json:"resources"`
	Issues         int                  `json:"issues"`
	BlockingIssues int                  `json:"blocking_issues"`
}

func normalizeList(in []string) ([]string, error) {
	if len(in) > 32 {
		return nil, fmt.Errorf("%w: choose up to 32 entries per list", ErrInvalidProjection)
	}
	out := make([]string, 0, len(in))
	for _, code := range in {
		d, err := crs.Resolve(code)
		if err != nil {
			return nil, fmt.Errorf("%w: select a supported horizontal CRS", ErrInvalidProjection)
		}
		if !slices.Contains(out, d.Code) {
			out = append(out, d.Code)
		}
	}
	slices.Sort(out)
	return out, nil
}

func normalizeSettings(in projection.Settings, ws *Workspace) (projection.Settings, error) {
	s := cloneMetadata(in)
	if s.PreferredReadCRS != "" {
		d, err := crs.Resolve(s.PreferredReadCRS)
		if err != nil {
			return s, fmt.Errorf("%w: unsupported preferred_read_crs", ErrInvalidProjection)
		}
		s.PreferredReadCRS = d.Code
	}
	var err error
	s.AdditionalReadCRS, err = normalizeList(s.AdditionalReadCRS)
	if err != nil {
		return s, err
	}
	available := map[string]bool{}
	for _, svc := range ws.Services {
		for _, l := range svc.Layers {
			available["layer/"+l.ID] = svc.Type == store.ServiceTypePostGIS && !l.IsSQLView
		}
		for _, c := range svc.Coverages {
			available["coverage/"+c.ID] = false
		}
	}
	for _, g := range ws.Groups {
		available["group/"+g.ID] = false
	}
	for i := range s.ResourceOverrides {
		o := &s.ResourceOverrides[i]
		key := o.Kind + "/" + o.ID
		writes, ok := available[key]
		if !ok {
			return s, fmt.Errorf("%w: unknown or duplicate resource at override %d", ErrInvalidProjection, i)
		}
		delete(available, key)
		if o.AdditionalReadCRS != nil {
			list, err := normalizeList(*o.AdditionalReadCRS)
			if err != nil {
				return s, err
			}
			o.AdditionalReadCRS = &list
		}
		if len(o.AdditionalWriteCRS) > 0 && !writes {
			return s, fmt.Errorf("%w: transaction inputs require a physical PostGIS layer", ErrInvalidProjection)
		}
		o.AdditionalWriteCRS, err = normalizeList(o.AdditionalWriteCRS)
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

func (r *Registry) loadProjections(ctx context.Context, ws *Workspace) error {
	var settings projection.Settings
	if db, ok := r.store.(store.ProjectionStore); ok {
		var err error
		settings, err = db.GetProjectionSettings(ctx, ws.ID)
		if err != nil {
			return err
		}
	}
	return r.compiler(ws, settings).compile(ctx, ws)
}

func review(ws *Workspace, old *Workspace) ProjectionReview {
	out := ProjectionReview{Settings: ws.projectionSettings, Resources: []ProjectionResource{}}
	out.Revision = ws.CapabilitiesRevision()
	previous := map[string]*projection.Plan{}
	if old != nil {
		for _, svc := range old.Services {
			for _, l := range svc.Layers {
				previous["layer/"+l.ID] = l.Projection
			}
			for _, cov := range svc.Coverages {
				previous["coverage/"+cov.ID] = cov.Projection
			}
		}
		for _, g := range old.Groups {
			previous["group/"+g.ID] = g.Projection
		}
	}
	add := func(kind, id, public string, plan *projection.Plan) {
		entry := ProjectionResource{Kind: kind, ID: id, PublicID: public, Plan: plan}
		if old != nil {
			entry.Previous = previous[kind+"/"+id]
		}
		if plan != nil {
			out.Issues += len(plan.Issues)
			for _, issue := range plan.Issues {
				if issue.Operation == "target" || issue.Operation == "write" {
					out.BlockingIssues++
				}
			}
		}
		out.Resources = append(out.Resources, entry)
	}
	for _, s := range ws.Services {
		for _, l := range s.Layers {
			add("layer", l.ID, l.PublicID, l.Projection)
		}
		for _, cov := range s.Coverages {
			add("coverage", cov.ID, cov.PublicID, cov.Projection)
		}
	}
	for _, g := range ws.Groups {
		add("group", g.ID, g.PublicID, g.Projection)
	}
	slices.SortFunc(out.Resources, func(a, b ProjectionResource) int { return strings.Compare(a.PublicID, b.PublicID) })
	return out
}

// Projections returns already-verified plans without opening any data source.
func (r *Registry) Projections(id string) (ProjectionReview, error) {
	ws, ok := r.GetByID(id)
	if !ok {
		return ProjectionReview{}, ErrWorkspaceNotFound
	}
	return review(ws, nil), nil
}

// EvaluateProjections never probes a backend under the registry write lock.
// Commit only to the same catalog revision and runtime source generation.
func (r *Registry) EvaluateProjections(ctx context.Context, id string, in projection.Settings, apply bool, progress ...func()) (ProjectionReview, error) {
	var empty ProjectionReview
	old, release, ok := r.AcquireByID(id)
	if !ok {
		return empty, ErrWorkspaceNotFound
	}
	defer release()
	if in.Revision != old.CapabilitiesRevision() {
		return empty, store.ErrProjectionConflict
	}
	settings, err := normalizeSettings(in, old)
	if err != nil {
		return empty, err
	}
	next := snapshotWorkspace(old)
	c := r.compiler(next, settings)
	if len(progress) > 0 {
		c.advance = progress[0]
	}
	if err = c.compile(ctx, next); err != nil {
		return empty, err
	}
	result := review(next, old)
	if !apply {
		return result, nil
	}
	for _, res := range result.Resources {
		p := res.Plan
		if p == nil {
			continue
		}
		for _, issue := range p.Issues {
			if issue.Operation == "target" || issue.Operation == "write" {
				return result, fmt.Errorf("%w: %s: %s", ErrInvalidProjection, res.PublicID, issue.Message)
			}
		}
	}
	db, ok := r.store.(store.ProjectionStore)
	if !ok {
		return empty, errors.New("projection persistence unavailable")
	}
	r.publicationMu.Lock()
	defer r.publicationMu.Unlock()
	r.mu.RLock()
	active := r.workspacesByID[id]
	valid := active != nil && active.CapabilitiesRevision() == in.Revision && active.TileRevision == old.TileRevision
	r.mu.RUnlock()
	if !valid {
		return empty, store.ErrProjectionConflict
	}
	if err = db.UpdateProjectionSettings(ctx, id, settings); err != nil {
		return empty, err
	}
	// Publication writers are serialized, but readers can continue serving
	// the old immutable generation throughout the checked database transaction.
	r.mu.Lock()
	active = r.workspacesByID[id]
	if active == nil {
		r.mu.Unlock()
		return empty, ErrWorkspaceNotFound
	}
	active.publishPlans(next)
	if cell := active.capabilitiesRevision; cell != nil {
		cell.CompareAndSwap(in.Revision, in.Revision+1)
	}
	result.Revision = active.CapabilitiesRevision()
	r.mu.Unlock()
	r.invalidateWorkspaceCache(id)
	return cloneMetadata(result), nil
}

func (ws *Workspace) publishPlans(next *Workspace) {
	ws.projectionSettings = next.projectionSettings
	for id, s := range ws.Services {
		n := next.Services[id]
		if n == nil {
			continue
		}
		s.publishPlans(n)
	}
	for id, g := range ws.Groups {
		if n := next.Groups[id]; n != nil && n.ID == g.ID {
			g.Projection, g.mapMetadata = n.Projection, n.mapMetadata
		}
	}
}

// prepareResource checks only the resource being published. The caller
// attaches the plan and the checked revision to the same publication.
func (r *Registry) prepareResource(ctx context.Context, id, service string, l *Layer, cov *Coverage, explicit bool) (*projection.Plan, int64, error) {
	var target *string
	if l != nil {
		target = &l.TargetCRS
	} else {
		target = &cov.TargetCRS
	}
	r.mu.RLock()
	current := r.workspacesByID[id]
	if current == nil {
		r.mu.RUnlock()
		return nil, 0, ErrWorkspaceNotFound
	}
	c := r.compiler(current, current.projectionSettings)
	if l != nil && *target == "" && len(c.settings.AdditionalReadCRS)+len(c.settings.PreferredReadCRS)+len(c.overrides)+len(c.grids) == 0 {
		r.mu.RUnlock()
		l.mapMetadata = compileMapMetadata(nil, l.NativeExtent)
		return nil, 0, nil
	}
	ws, release, ok := r.acquireLocked(current)
	r.mu.RUnlock()
	if !ok {
		return nil, 0, ErrWorkspaceNotFound
	}
	defer release()
	svc := ws.Services[service]
	if svc == nil {
		return nil, 0, ErrServiceNotFound
	}
	if *target != "" && explicit {
		d, err := crs.Resolve(*target)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: select a supported target_crs", ErrInvalidProjection)
		}
		*target = d.Code
	}
	done, err := validationSlot(ctx, svc.ID)
	if err != nil {
		return nil, 0, err
	}
	defer done()
	p := c.plan(ctx, &PublishedResource{Layer: l, Coverage: cov, Service: svc})
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if explicit && *target != "" && !p.AllowsRead(p.Target) {
		reason := "Check source metadata and resource restrictions."
		for _, v := range p.Issues {
			if v.CRS == *target {
				reason = v.Message
				break
			}
		}
		return nil, 0, fmt.Errorf("%w: target_crs: %s", ErrInvalidProjection, reason)
	}
	return p, ws.CapabilitiesRevision(), nil
}

func (r *Registry) rebuildGroups(ws *Workspace) {
	if len(ws.Groups) > 0 {
		r.compiler(ws, ws.projectionSettings).groups(ws)
	}
}

func (ws *Workspace) forgetProjection(kind, id string) {
	ws.projectionSettings.ResourceOverrides = slices.DeleteFunc(ws.projectionSettings.ResourceOverrides, func(o projection.Override) bool { return o.Kind == kind && o.ID == id })
}

func (s *Service) publishPlans(n *Service) {
	for k, l := range s.Layers {
		if nl := n.Layers[k]; nl != nil && nl.ID == l.ID {
			l.Projection, l.mapMetadata = nl.Projection, nl.mapMetadata
		}
	}
	for k, c := range s.Coverages {
		if nc := n.Coverages[k]; nc != nil && nc.ID == c.ID {
			c.Projection, c.mapMetadata, c.coverageInfo = nc.Projection, nc.mapMetadata, nc.coverageInfo
		}
	}
}

// ResourcePlan reads immutable metadata without copying or leasing unrelated
// services. Check both names and stable IDs against the catalog response.
func (r *Registry) ResourcePlan(workspaceID, serviceID, publicID, id string) *projection.Plan {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ws := r.workspacesByID[workspaceID]
	if ws == nil {
		return nil
	}
	svc := ws.Services[serviceID]
	if svc == nil {
		return nil
	}
	if l := svc.Layers[publicID]; l != nil && l.ID == id {
		return l.Projection
	}
	if c := svc.Coverages[publicID]; c != nil && c.ID == id {
		return c.Projection
	}
	return nil
}
