package tilejobs

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tilecache"
	"github.com/tobilg/neoserver/internal/tiles"
)

// Run the change after the first committed offset, without timing sleeps.
type checkpointStore struct {
	tilecache.JobStore
	once  sync.Once
	after func()
}

func (s *checkpointStore) UpdateTileCacheJob(ctx context.Context, id string, u tilecache.JobUpdate) (*tilecache.Job, error) {
	job, err := s.JobStore.UpdateTileCacheJob(ctx, id, u)
	if err == nil && u.Chunk != nil {
		s.once.Do(s.after)
	}
	return job, err
}

func manualJobEnv(t *testing.T) *jobTestEnv {
	t.Helper()
	return newJobTestEnv(t, true, func(c *conf.PersistentCacheJobs) { c.MaxConcurrentJobs = 0 })
}

func claimJob(t *testing.T, m *Manager) *tilecache.Job {
	t.Helper()
	job, err := m.claimNext(t.Context())
	if err != nil || job == nil {
		t.Fatalf("claim: %v %v", job, err)
	}
	return job
}

func boundedJob(operation tilecache.Operation) tilecache.JobRequest {
	return tilecache.JobRequest{Operation: operation, Resource: "roads", TileMatrixSet: tiles.TMSWebMercatorQuad, Bounds: wgs84Bounds(), MinZoom: intPointer(1), MaxZoom: intPointer(1)}
}

func TestIndependentWorkerResumesCommittedSeed(t *testing.T) {
	env := manualJobEnv(t)
	m := env.manager
	ctx := t.Context()
	ws, release, _ := env.registry.AcquireByID(env.workspaceID)
	defer release()
	var first tilecache.Identity
	for y := range 2 {
		for x := range 2 {
			id, err := m.engine.ResolveIdentity(tiles.EngineRequest{Workspace: ws, Resource: ws.GetResource("roads"), TileType: "map", MatrixSet: tiles.TMSWebMercatorQuad, Zoom: 1, Row: y, Column: x, Format: tiles.MediaTypePNG})
			if err != nil {
				t.Fatal(err)
			}
			if x == 0 && y == 0 {
				first = id
			}
			if ok, err := env.persistent.Put(ctx, id, []byte("existing"), tilecache.Policy{}); err != nil || !ok {
				t.Fatal(err)
			}
		}
	}
	job, err := m.Create(ctx, ws.ID, "tester", boundedJob(tilecache.OperationSeed))
	if err != nil || job.TotalTiles != 4 {
		t.Fatal(job, err)
	}
	m.store = &checkpointStore{JobStore: m.store, after: m.cancel}
	m.run(claimJob(t, m))
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := m.Get(ctx, job.ID)
	if err != nil || current.ProcessedTiles != 1 || current.Status != tilecache.JobRunning {
		t.Fatal(current, err)
	}
	// Removing the first key proves the fresh manager starts at offset 1.
	if _, err := env.persistent.DeleteIdentity(ctx, first); err != nil {
		t.Fatal(err)
	}
	fresh, err := newManager(ctx, m.cfg, m.tileCfg, env.persistent.JobStore(), env.registry, m.engine, m.persistent, m.memory, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close(ctx)
	fresh.run(claimJob(t, fresh))
	got, err := fresh.Get(ctx, job.ID)
	if err != nil || got.Status != tilecache.JobSucceeded || got.SkippedTiles != 4 || got.ProcessedTiles != 4 || got.FailedTiles != 0 {
		t.Fatal(got, err)
	}
}

func TestReplacementStopsRunningJob(t *testing.T) {
	env := manualJobEnv(t)
	m := env.manager
	ctx := t.Context()
	d, err := tiles.GetTileMatrixSetDefinition(tiles.TMSWebMercatorQuad)
	if err != nil {
		t.Fatal(err)
	}
	d.ID = "Local"
	d.TileMatrices = d.TileMatrices[:2]
	d.BoundingBox = nil
	if err := tiles.ReplaceCustomTileMatrixSets([]*tiles.TileMatrixSetDefinition{d}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tiles.ReplaceCustomTileMatrixSets(nil) })
	ws, _ := env.registry.GetByID(env.workspaceID)
	settings := ws.Settings.OGCTilesAPI
	settings.Settings.TileMatrixSets = []string{d.ID}
	if err := env.registry.UpdateOGCTilesAPISettings(ctx, ws.ID, settings); err != nil {
		t.Fatal(err)
	}
	req := boundedJob(tilecache.OperationTruncate)
	req.TileMatrixSet = d.ID
	job, err := m.Create(ctx, ws.ID, "tester", req)
	if err != nil {
		t.Fatal(err)
	}
	var replaceErr error
	m.store = &checkpointStore{JobStore: m.store, after: func() {
		for i := range d.TileMatrices {
			d.TileMatrices[i].PointOfOrigin[0] += 100
		}
		replaceErr = tiles.ReplaceCustomTileMatrixSets([]*tiles.TileMatrixSetDefinition{d})
	}}
	m.run(claimJob(t, m))
	got, err := m.Get(ctx, job.ID)
	if replaceErr != nil || err != nil || got.Status != tilecache.JobFailed || !strings.Contains(got.ErrorMessage, "replan") || got.ProcessedTiles != 1 {
		t.Fatal(got, err, replaceErr)
	}
	req.GridDigest = job.Request.GridDigest
	if _, err := m.Create(ctx, ws.ID, "tester", req); err != errReplan {
		t.Fatal(err)
	}
}

func TestCancellationStopsRunningJob(t *testing.T) {
	env := manualJobEnv(t)
	m := env.manager
	ctx := t.Context()
	job, err := m.Create(ctx, env.workspaceID, "tester", boundedJob(tilecache.OperationTruncate))
	if err != nil {
		t.Fatal(err)
	}
	var cancelErr error
	m.store = &checkpointStore{JobStore: m.store, after: func() { cancelErr = m.Cancel(ctx, job.ID) }}
	m.run(claimJob(t, m))
	got, err := m.Get(ctx, job.ID)
	if err != nil || cancelErr != nil || got.Status != tilecache.JobCancelled || got.ProcessedTiles != 1 {
		t.Fatal(got, err, cancelErr)
	}
	if err := m.store.ResetInterruptedTileCacheJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if next, err := m.claimNext(ctx); err != nil || next != nil {
		t.Fatal(next, err)
	}
}

func TestRevisionChecksForLegacyAndChangedResources(t *testing.T) {
	env := manualJobEnv(t)
	m := env.manager
	ws, _ := env.registry.GetByID(env.workspaceID)
	r := ws.GetResource("roads")
	plan, err := m.plan(t.Context(), ws.ID, boundedJob(tilecache.OperationSeed))
	if err != nil {
		t.Fatal(err)
	}
	chunk := &tilecache.JobChunk{Zoom: 1}
	req := plan.request
	req.TransformRevision = "old"
	if m.validateRevision(ws, r, req, chunk) != errReplan {
		t.Fatal("changed operation accepted")
	}
	req = plan.request
	req.Generation++
	if m.validateRevision(ws, r, req, chunk) != errReplan {
		t.Fatal("changed generation accepted")
	}
	req = plan.request
	req.GridDigest, req.TransformRevision = "", ""
	if err := m.validateRevision(ws, r, req, chunk); err != nil {
		t.Fatal(err)
	}
	req.TileMatrixSet = "LegacyCustom"
	if m.validateRevision(ws, r, req, chunk) != errReplan {
		t.Fatal("unversioned custom grid accepted")
	}
}

func TestDataChangeStopsChunkBeforeNextTile(t *testing.T) {
	env := manualJobEnv(t)
	m, ctx := env.manager, t.Context()
	job, err := m.Create(ctx, env.workspaceID, "tester", boundedJob(tilecache.OperationTruncate))
	if err != nil {
		t.Fatal(err)
	}
	var changeErr error
	m.store = &checkpointStore{JobStore: m.store, after: func() {
		finish, err := env.registry.BeginDataWrite(ctx, env.workspaceID)
		if err != nil {
			changeErr = err
			return
		}
		changeErr = finish()
	}}
	m.run(claimJob(t, m))
	got, err := m.Get(ctx, job.ID)
	if err != nil || changeErr != nil || got.Status != tilecache.JobFailed || !strings.Contains(got.ErrorMessage, "replan") || got.ProcessedTiles != 1 {
		t.Fatal(got, err, changeErr)
	}
}

func TestSeedCacheParameterEligibility(t *testing.T) {
	env := manualJobEnv(t)
	m, ctx := env.manager, t.Context()
	plan, err := m.plan(ctx, env.workspaceID, boundedJob(tilecache.OperationSeed))
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []*store.TileCacheParameterPolicy{
		{Styles: []string{"night"}},
		{Times: []string{"2024-01-01"}},
		{Elevations: []string{"100"}},
	} {
		if _, err := env.registry.UpdateLayer(ctx, env.workspaceID, "src", env.layerID, store.UpdateLayerInput{TileCacheParameters: policy}); err != nil {
			t.Fatal(err)
		}
		for _, op := range []tilecache.Operation{tilecache.OperationSeed, tilecache.OperationReseed} {
			req := boundedJob(op)
			if _, err := m.Estimate(ctx, env.workspaceID, req); err == nil || !strings.Contains(err.Error(), "cache parameters") {
				t.Fatal(policy, err)
			}
			if _, err := m.Create(ctx, env.workspaceID, "tester", req); err == nil || !strings.Contains(err.Error(), "cache parameters") {
				t.Fatal(policy, err)
			}
		}
		ws, _ := env.registry.GetByID(env.workspaceID)
		if m.validateRevision(ws, ws.GetResource("roads"), plan.request, &tilecache.JobChunk{Zoom: 1}) != errReplan {
			t.Fatal("ineligible chunk accepted")
		}
		if _, err := m.Estimate(ctx, env.workspaceID, boundedJob(tilecache.OperationTruncate)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreparedSeedDoesNotFollowNewDataRevision(t *testing.T) {
	env := manualJobEnv(t)
	ws, release, _ := env.registry.AcquireByID(env.workspaceID)
	defer release()
	ctx := t.Context()
	req := tiles.EngineRequest{Workspace: ws, Resource: ws.GetResource("roads"), MatrixSet: tiles.TMSWebMercatorQuad, Format: tiles.MediaTypePNG, TileType: "map", Force: true, UseCache: true}
	tile, err := env.manager.engine.PrepareJobTile(req)
	if err != nil {
		t.Fatal(err)
	}
	finish, err := env.registry.BeginDataWrite(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if _, err := tile.Fetch(ctx); err != tiles.ErrJobTileChanged {
		t.Fatalf("fetch after source change: %v", err)
	}
	next, err := env.manager.engine.PrepareJobTile(req)
	if err != nil || next.Identity() == tile.Identity() || next.Revision() == tile.Revision() {
		t.Fatal(err, next.Identity())
	}
}
