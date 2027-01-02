package workspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
)

type projectionSource struct {
	datasource.DataSource
	checks      int
	unavailable bool
}

func (s *projectionSource) Close() error { return nil }

func (s *projectionSource) GetLayerInfo(context.Context, string) (*datasource.LayerInfo, error) {
	return &datasource.LayerInfo{SRID: 4326}, nil
}

func (s *projectionSource) VerifyProjection(_ context.Context, p projection.Probe) (string, error) {
	s.checks++
	if p.Target == 27700 || s.unavailable {
		return "", errors.New("password=hidden")
	}
	return "ok", nil
}

func TestProjectionPublication(t *testing.T) {
	ctx := t.Context()
	db, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "projections.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := &projectionSource{}
	r := NewRegistry(db, func(*store.Service) (datasource.DataSource, error) { return src, nil })
	defer r.Close()
	r.SetGridResolver(func(id string) int {
		if id == "Italy" {
			return 7791
		}
		return 3857
	})
	ws, err := db.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "regional"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := db.CreateService(ctx, store.CreateServiceInput{WorkspaceID: ws.ID, Name: "source", Type: store.ServiceTypePostGIS, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	input := store.CreateLayerInput{ServiceID: svc.ID, SourceLayer: "roads", PublicID: "roads", Enabled: true, CRSDefault: 3857}
	a, err := r.CreateLayer(ctx, ws.ID, svc.ID, input)
	if err != nil || a.Projection != nil || src.checks != 0 {
		t.Fatal(a, err)
	}
	input.PublicID = "rivers"
	b, err := r.CreateLayer(ctx, ws.ID, svc.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	before, err := r.Projections(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	proposed := before.Settings
	proposed.PreferredReadCRS = "EPSG:25832"
	proposed.AdditionalReadCRS = []string{"EPSG:3035"}
	checked, err := r.EvaluateProjections(ctx, ws.ID, proposed, false)
	if err != nil || checked.Issues != 0 || src.checks != 2 {
		t.Fatal(checked, src.checks, err)
	}
	snapshot, release, _ := r.AcquireByID(ws.ID)
	defer release()
	saved, err := r.EvaluateProjections(ctx, ws.ID, proposed, true)
	if err != nil || saved.Revision <= before.Revision {
		t.Fatal(saved, err)
	}
	if snapshot.GetResource("roads").ProjectionPlan() != nil {
		t.Fatal("old lease mutated")
	}
	if _, err = r.EvaluateProjections(ctx, ws.ID, proposed, true); !errors.Is(err, store.ErrProjectionConflict) {
		t.Fatal(err)
	}
	override := "urn:ogc:def:crs:EPSG::7791"
	layer, err := r.UpdateLayer(ctx, ws.ID, svc.ID, a.ID, store.UpdateLayerInput{TargetCRS: &override})
	if err != nil || layer.TargetCRS != "EPSG:7791" || !layer.Projection.AllowsRead(7791) || layer.Projection.AllowsWrite(7791) || layer.Projection.AllowsGrid(7791) {
		t.Fatal(layer, err)
	}
	invalid := "EPSG:27700"
	if _, err = r.UpdateLayer(ctx, ws.ID, svc.ID, a.ID, store.UpdateLayerInput{TargetCRS: &invalid}); !errors.Is(err, ErrInvalidProjection) {
		t.Fatal(err)
	}
	if err = r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	w, _ := r.GetByID(ws.ID)
	if w.GetResource("roads").ProjectionPlan().Target != 7791 || w.GetResource("rivers").ProjectionPlan().Target != 25832 {
		t.Fatal("target inheritance")
	}
	src.unavailable = true
	if err = r.RefreshService(ctx, ws.ID, svc.ID); err != nil {
		t.Fatal(err)
	}
	degraded, _ := r.GetByID(ws.ID)
	failed := degraded.GetResource("roads").ProjectionPlan()
	if _, err = failed.DefaultSRID(4326); !errors.Is(err, projection.ErrUnavailable) || failed.AllowsRead(7791) {
		t.Fatal(failed, err)
	}
	if strings.Contains(fmt.Sprint(failed.Issues), "hidden") {
		t.Fatal("sensitive source diagnostics exposed")
	}
	src.unavailable = false
	if err = r.RefreshService(ctx, ws.ID, svc.ID); err != nil {
		t.Fatal(err)
	}
	healthy, _ := r.GetByID(ws.ID)
	if !healthy.GetResource("roads").ProjectionPlan().AllowsRead(7791) {
		t.Fatal("source refresh did not restore projection")
	}
	config := w.Settings.OGCTilesAPI
	config.Settings.TileMatrixSets = []string{"Italy"}
	if err = r.UpdateOGCTilesAPISettings(ctx, ws.ID, config); err != nil {
		t.Fatal(err)
	}
	w, _ = r.GetByID(ws.ID)
	if !w.GetResource("rivers").ProjectionPlan().AllowsGrid(7791) {
		t.Fatal("grid missing")
	}
	none := []string{}
	proposed.Revision = w.CapabilitiesRevision()
	proposed.ResourceOverrides = []projection.Override{{Kind: "layer", ID: a.ID, AdditionalReadCRS: &none}}
	if _, err = r.EvaluateProjections(ctx, ws.ID, proposed, true); !errors.Is(err, ErrInvalidProjection) {
		t.Fatal("target silently removed", err)
	}
	proposed.ResourceOverrides[0].ID = b.ID
	if _, err = r.EvaluateProjections(ctx, ws.ID, proposed, true); err != nil {
		t.Fatal(err)
	}
	clear := ""
	layer, err = r.UpdateLayer(ctx, ws.ID, svc.ID, a.ID, store.UpdateLayerInput{TargetCRS: &clear})
	if err != nil || layer.Projection.Target != 25832 || layer.CRSDefault != 3857 {
		t.Fatal(layer, err)
	}
	w, _ = r.GetByID(ws.ID)
	if w.GetResource("rivers").ProjectionPlan().AllowsRead(3035) {
		t.Fatal("restriction ignored")
	}
}

func TestNestedProjectionIntersection(t *testing.T) {
	ws := &Workspace{Services: map[string]*Service{"s": {Enabled: true, Layers: map[string]*Layer{"a": {Enabled: true, Projection: &projection.Plan{Target: 7791, TargetCode: "EPSG:7791", Read: []int{7791, 3035}, Grids: []int{7791}}}, "b": {Enabled: true, Projection: &projection.Plan{Read: []int{3035}, Grids: []int{7791}}}}}}, Groups: map[string]*LayerGroup{"g": {Enabled: true, Members: []store.LayerGroupMember{{Resource: "a"}, {Resource: "b"}}}, "outer": {Enabled: true, Members: []store.LayerGroupMember{{Resource: "g"}}}}}
	new(projectionCompiler).groups(ws)
	p := ws.Groups["outer"].Projection
	if !p.AllowsGrid(7791) || !p.AllowsRead(3035) || p.AllowsRead(7791) || p.Target != 0 {
		t.Fatal(p)
	}
}

func (s *projectionSource) Health(context.Context) error { return nil }

type pausedProjectionSource struct {
	projectionSource
	started chan struct{}
	proceed chan struct{}
}

func (s *pausedProjectionSource) VerifyProjection(ctx context.Context, p projection.Probe) (string, error) {
	select {
	case s.started <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case <-s.proceed:
		return "verified", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestProjectionReviewNeverBlocksServingOrOverwritesLaterEdit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "change.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ws, err := db.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "live"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := db.CreateService(ctx, store.CreateServiceInput{WorkspaceID: ws.ID, Name: "test", Type: store.ServiceTypePostGIS, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := db.CreateLayer(ctx, store.CreateLayerInput{ServiceID: svc.ID, PublicID: "roads", SourceLayer: "roads", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	source := &pausedProjectionSource{started: make(chan struct{}), proceed: make(chan struct{})}
	r := NewRegistry(db, func(*store.Service) (datasource.DataSource, error) { return source, nil })
	defer r.Close()
	if err = r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := r.Projections(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	review.PreferredReadCRS = "EPSG:7791"
	done := make(chan error, 1)
	go func() { _, err := r.EvaluateProjections(ctx, ws.ID, review.Settings, true); done <- err }()
	select {
	case <-source.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	old, release, ok := r.Acquire("live")
	if !ok {
		t.Fatal("missing snapshot")
	}
	defer release()
	title := "new"
	if _, err = r.UpdateLayer(ctx, ws.ID, svc.ID, l.ID, store.UpdateLayerInput{Title: &title}); err != nil {
		t.Fatal(err)
	}
	close(source.proceed)
	if err = <-done; !errors.Is(err, store.ErrProjectionConflict) {
		t.Fatalf("stale review overwrote publication: %v", err)
	}
	active, _ := r.GetByID(ws.ID)
	if old.GetResource("roads").Layer.Title == title || active.GetResource("roads").Layer.Title != title || active.GetResource("roads").ProjectionPlan() != nil {
		t.Fatal("incorrect snapshot")
	}
}

func BenchmarkProjectionSnapshot(b *testing.B) {
	for _, name := range []string{"legacy", "inherited", "override"} {
		b.Run(name, func(b *testing.B) {
			var p *projection.Plan
			if name != "legacy" {
				p = &projection.Plan{Native: 4326, Target: 7791, TargetCode: "EPSG:7791", Read: []int{25832, 7791}, Origin: "workspace"}
				if name == "override" {
					p.Origin = "layer"
				}
			}
			source := &projectionSource{}
			svc := &Service{ID: "svc", Enabled: true, DataSource: source, Layers: map[string]*Layer{}}
			for i := range 1000 {
				id := fmt.Sprintf("layer%d", i)
				svc.Layers[id] = &Layer{ID: id, PublicID: id, Enabled: true, Projection: p}
			}
			reg := NewRegistry(nil, nil)
			reg.workspaces["example"] = &Workspace{Services: map[string]*Service{"svc": svc}}
			_, release, _ := reg.Acquire("example")
			release()
			b.ReportAllocs()
			for b.Loop() {
				ws, release, _ := reg.Acquire("example")
				selected := ws.GetResource("layer999").ProjectionPlan()
				srid, err := selected.DefaultSRID(4326)
				release()
				if err != nil || srid != 4326 && srid != 7791 || source.checks != 0 {
					b.Fatal(srid, err)
				}
			}
		})
	}
}

type pausedProjectionStore struct {
	*store.DuckDBStore
	started, proceed chan struct{}
}

func (s *pausedProjectionStore) UpdateProjectionSettings(ctx context.Context, id string, in projection.Settings) error {
	close(s.started)
	select {
	case <-s.proceed:
		return s.DuckDBStore.UpdateProjectionSettings(ctx, id, in)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestProjectionPersistenceDoesNotBlockOtherTenants(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "write.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	paused := &pausedProjectionStore{db, make(chan struct{}), make(chan struct{})}
	r := NewRegistry(paused, nil)
	defer r.Close()
	a, err := r.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "two"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.EvaluateProjections(ctx, a.ID, projection.Settings{Revision: a.CapabilitiesRevision()}, true)
		done <- err
	}()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	served := make(chan bool, 1)
	go func() { _, release, ok := r.Acquire("two"); release(); served <- ok }()
	select {
	case ok := <-served:
		if !ok {
			t.Error("missing workspace")
		}
	case <-time.After(time.Second):
		t.Error("catalog save stalled another workspace")
	}
	close(paused.proceed)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGridPublicationAtomicOnFailureAndRetry(t *testing.T) {
	r := NewRegistry(nil, nil)
	for _, name := range []string{"a", "b"} {
		ws := &Workspace{ID: name, Name: name, Settings: &store.WorkspaceSettings{}, capabilitiesRevision: revisionCell(3), Services: map[string]*Service{"s": {ID: "s", Enabled: true, DataSource: &projectionSource{}, Layers: map[string]*Layer{"roads": {ID: "id", PublicID: "roads", SourceLayer: "roads", Enabled: true, Projection: &projection.Plan{Grids: []int{25832}}}}}}}
		ws.Settings.OGCTilesAPI.Settings.TileMatrixSets = []string{"grid"}
		r.workspacesByID[name] = ws
	}
	refs := r.GridDependencies("grid")
	published := false
	swap := func() { published = true }
	err := r.PublishGrid(t.Context(), "grid", 7791, refs, func() error { return store.ErrProjectionConflict }, swap)
	if !errors.Is(err, store.ErrProjectionConflict) || published {
		t.Fatal(err)
	}
	for _, ref := range refs {
		if !r.ResourcePlan(ref.ID, "s", "roads", "id").AllowsGrid(25832) || r.ResourcePlan(ref.ID, "s", "roads", "different") != nil {
			t.Fatal(ref)
		}
	}
	if err := r.PublishGrid(t.Context(), "grid", 7791, refs, func() error { return nil }, swap); err != nil || !published {
		t.Fatal(err)
	}
	for _, ref := range refs {
		if !r.ResourcePlan(ref.ID, "s", "roads", "id").AllowsGrid(7791) {
			t.Fatal(ref)
		}
	}
	if err := r.PublishGrid(t.Context(), "grid", 25832, refs, func() error { t.Fatal("stale commit"); return nil }, swap); !errors.Is(err, store.ErrProjectionConflict) {
		t.Fatal(err)
	}
}

func TestProjectionReviewCountsHiddenBlockers(t *testing.T) {
	s := &Service{Layers: map[string]*Layer{}}
	for i := range 201 {
		l := &Layer{ID: fmt.Sprint(i), PublicID: fmt.Sprintf("layer%03d", i)}
		if i == 200 {
			l.Projection = &projection.Plan{Issues: []projection.Issue{{Operation: "write"}, {Operation: "read"}}}
		}
		s.Layers[l.ID] = l
	}
	result := review(&Workspace{Services: map[string]*Service{"s": s}}, nil)
	if result.Issues != 2 || result.BlockingIssues != 1 || result.Resources[200].Plan == nil {
		t.Fatal(result.BlockingIssues, result.Issues)
	}
}

func BenchmarkCatalogPlanLookup(b *testing.B) {
	r := NewRegistry(nil, nil)
	ws := &Workspace{Services: map[string]*Service{}}
	for i := range 1000 {
		id := fmt.Sprint(i)
		ws.Services[id] = &Service{Layers: map[string]*Layer{"roads": {ID: id, Projection: &projection.Plan{Native: 25832}}}}
	}
	r.workspacesByID["demo"] = ws
	b.ReportAllocs()
	for b.Loop() {
		if r.ResourcePlan("demo", "999", "roads", "999").Native != 25832 {
			b.Fatal("plan")
		}
	}
}
