// Package tilejobs runs durable, resumable persistent-cache maintenance jobs.
package tilejobs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tobilg/neoserver/internal/cache"
	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tilecache"
	"github.com/tobilg/neoserver/internal/tilegrid"
	"github.com/tobilg/neoserver/internal/tiles"
	"github.com/tobilg/neoserver/internal/workspace"
)

type Manager struct {
	cfg               conf.PersistentCacheJobs
	tileCfg           conf.Tiles
	store             tilecache.JobStore
	registry          *workspace.Registry
	engine            *tiles.Engine
	persistent        *tilecache.Manager
	memory            *cache.Manager
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	notify            chan struct{}
	claimMu           sync.Mutex
	renderSlots       chan struct{}
	lifecycleMu       sync.RWMutex
	blockedWorkspaces map[string]bool
	blockedResources  map[string]map[string]bool
}

func NewManager(ctx context.Context, cfg conf.PersistentCacheJobs, tileCfg conf.Tiles, durable tilecache.JobStore, registry *workspace.Registry, engine *tiles.Engine, persistent *tilecache.Manager, memory *cache.Manager) (*Manager, error) {
	return newManager(ctx, cfg, tileCfg, durable, registry, engine, persistent, memory, true)
}

func newManager(ctx context.Context, cfg conf.PersistentCacheJobs, tileCfg conf.Tiles, durable tilecache.JobStore, registry *workspace.Registry, engine *tiles.Engine, persistent *tilecache.Manager, memory *cache.Manager, startWorkers bool) (*Manager, error) {
	if durable == nil || registry == nil || engine == nil || persistent == nil {
		return nil, errors.New("tile jobs require durable store, workspace registry, tile engine, and persistent cache")
	}
	if cfg.WorkerCount <= 0 {
		cfg.WorkerCount = 1
	}
	if cfg.MaxConcurrentJobs <= 0 {
		cfg.MaxConcurrentJobs = 1
	}
	if cfg.MaxConcurrentRenders <= 0 {
		cfg.MaxConcurrentRenders = 1
	}
	if err := durable.ResetInterruptedTileCacheJobs(ctx); err != nil {
		return nil, err
	}
	managerCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m := &Manager{cfg: cfg, tileCfg: tileCfg, store: durable, registry: registry, engine: engine, persistent: persistent, memory: memory, ctx: managerCtx, cancel: cancel, notify: make(chan struct{}, 1), renderSlots: make(chan struct{}, cfg.MaxConcurrentRenders), blockedWorkspaces: make(map[string]bool), blockedResources: make(map[string]map[string]bool)}
	if startWorkers {
		for range cfg.MaxConcurrentJobs {
			m.wg.Add(1)
			go m.worker()
		}
	}
	return m, nil
}

type LevelEstimate struct {
	Zoom  int   `json:"zoom"`
	Tiles int64 `json:"tiles"`
}

type Estimate struct {
	GridDigest        string          `json:"grid_digest,omitempty"`
	TransformRevision string          `json:"transform_revision,omitempty"`
	TotalTiles        int64           `json:"total_tiles"`
	Levels            []LevelEstimate `json:"levels"`
	Bounds            [4]float64      `json:"bounds"`
}

type jobPlan struct {
	request tilecache.JobRequest
	windows []tilegrid.Window
	total   int64
}

func (m *Manager) Estimate(ctx context.Context, workspaceID string, request tilecache.JobRequest) (Estimate, error) {
	if request.Operation == "" {
		request.Operation = tilecache.OperationSeed
	}
	plan, err := m.plan(ctx, workspaceID, request)
	if err != nil {
		return Estimate{}, err
	}
	if plan.request.Bounds == nil {
		return Estimate{}, errors.New("unbounded truncate has no tile estimate")
	}
	result := Estimate{GridDigest: plan.request.GridDigest, TransformRevision: plan.request.TransformRevision, TotalTiles: plan.total, Bounds: plan.request.Bounds.BBox}
	for _, w := range plan.windows {
		result.Levels = append(result.Levels, LevelEstimate{Zoom: w.Zoom, Tiles: w.Count()})
	}
	return result, nil
}

func (m *Manager) plan(ctx context.Context, workspaceID string, request tilecache.JobRequest) (*jobPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request.GridDigest, request.TransformRevision = "", ""
	if m.lifecycleBlocked(workspaceID, request.ResourceID, request.AllResources) {
		return nil, errors.New("tile cache lifecycle is quiesced for this resource")
	}
	ws, release, ok := m.registry.AcquireByID(workspaceID)
	defer release()
	if !ok {
		return nil, workspace.ErrWorkspaceNotFound
	}
	if request.Operation != tilecache.OperationSeed && request.Operation != tilecache.OperationReseed && request.Operation != tilecache.OperationTruncate {
		return nil, errors.New("operation must be seed, reseed, or truncate")
	}
	if ws.Settings == nil {
		return nil, errors.New("workspace settings are unavailable")
	}
	if request.Operation != tilecache.OperationTruncate && !ws.Settings.OGCTilesAPI.Settings.CacheEnabled {
		return nil, errors.New("persistent tile caching is disabled for this workspace")
	}
	if request.AllResources && request.Operation != tilecache.OperationTruncate {
		return nil, errors.New("all_resources is only supported for truncate jobs")
	}
	if request.AllResources && request.Resource != "" {
		return nil, errors.New("resource and all_resources are mutually exclusive")
	}

	var resource *workspace.PublishedResource
	if !request.AllResources {
		resource = resolveResource(ws, firstNonEmpty(request.Resource, request.ResourceID))
		if resource == nil {
			return nil, errors.New("resource was not found")
		}
		request.Resource = resource.PublicID()
		request.ResourceID, request.Generation, request.ResourceKind = resourceIdentity(resource)
		if m.lifecycleBlocked(workspaceID, request.ResourceID, false) {
			return nil, errors.New("tile cache lifecycle is quiesced for this resource")
		}
	}
	if request.AllResources {
		request.ResourceID, request.ResourceKind, request.Generation = "", "", 0
	}
	if request.Operation == tilecache.OperationTruncate && request.Bounds == nil {
		if request.TileMatrixSet != "" {
			request.GridDigest = tiles.Snapshot(request.TileMatrixSet).Digest()
			if request.GridDigest == "" {
				return nil, errors.New("unknown tile matrix set")
			}
		}
		return &jobPlan{request: request}, nil
	}
	if request.AllResources {
		return nil, errors.New("bounded all-resource truncation is not supported")
	}
	if request.TileType == "" {
		request.TileType = "map"
	}
	if request.TileType != "map" && request.TileType != "vector" {
		return nil, errors.New("tile_type must be map or vector")
	}
	if request.TileType == "vector" && resource.Kind != workspace.ResourceFeature {
		return nil, errors.New("vector tiles require a feature layer")
	}
	if request.TileMatrixSet == "" {
		if len(ws.Settings.OGCTilesAPI.Settings.TileMatrixSets) == 0 {
			return nil, errors.New("workspace has no enabled tile matrix sets")
		}
		request.TileMatrixSet = ws.Settings.OGCTilesAPI.Settings.TileMatrixSets[0]
	}
	if !contains(ws.Settings.OGCTilesAPI.Settings.TileMatrixSets, request.TileMatrixSet) {
		return nil, errors.New("tile matrix set is not enabled")
	}
	if request.Format == "" {
		if request.TileType == "vector" {
			request.Format = tiles.MediaTypeMVT
		} else {
			request.Format = tiles.MediaTypePNG
		}
	}
	grid, srid, digest, err := tiles.GetTileGrid(request.TileMatrixSet)
	if err != nil {
		return nil, err
	}
	request.GridDigest = digest
	minZoom, maxZoom := m.zoomRange(request, grid)
	if minZoom < m.tileCfg.MinZoom || maxZoom < minZoom || maxZoom > m.tileCfg.MaxZoom {
		return nil, errors.New("invalid zoom range for configured tile service")
	}
	request.MinZoom, request.MaxZoom = intPointer(minZoom), intPointer(maxZoom)
	bounds, err := jobBounds(resource, request.Bounds, srid)
	if err != nil {
		return nil, err
	}
	request.Bounds = bounds
	windows, total, err := grid.Plan(minZoom, maxZoom, bounds.BBox, 0)
	if err != nil {
		return nil, err
	}
	if total == 0 {
		return nil, errors.New("job bounds do not intersect the tile matrix set")
	}
	if m.cfg.MaxTilesPerJob > 0 && total > m.cfg.MaxTilesPerJob {
		return nil, fmt.Errorf("job contains %d tiles, exceeding max_tiles_per_job %d", total, m.cfg.MaxTilesPerJob)
	}
	if _, err := chunkCount(windows); err != nil {
		return nil, err
	}
	extent := grid.Bounds()
	for i := range 2 {
		bounds.BBox[i] = max(bounds.BBox[i], extent[i])
		bounds.BBox[i+2] = min(bounds.BBox[i+2], extent[i+2])
	}
	// Resolve one representative key now so invalid format/style combinations
	// fail synchronously rather than after the job is accepted.
	first := windows[0]
	request.TransformRevision, err = m.revision(ws, resource, request, first.Zoom, first.MinCol, first.MinRow)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &jobPlan{request: request, windows: windows, total: total}, nil
}

func (m *Manager) Create(ctx context.Context, workspaceID, createdBy string, request tilecache.JobRequest) (*tilecache.Job, error) {
	plan, err := m.plan(ctx, workspaceID, request)
	if err != nil {
		return nil, err
	}
	if (request.GridDigest != "" && request.GridDigest != plan.request.GridDigest) || (request.TransformRevision != "" && request.TransformRevision != plan.request.TransformRevision) {
		return nil, errReplan
	}
	request = plan.request
	chunks, err := materializeChunks(ctx, plan.windows)
	if err != nil {
		return nil, err
	}
	if m.lifecycleBlocked(workspaceID, request.ResourceID, request.AllResources) {
		return nil, errors.New("tile cache lifecycle is quiesced for this resource")
	}
	job, err := m.store.CreateTileCacheJob(ctx, tilecache.CreateJobInput{WorkspaceID: workspaceID, Request: request, TotalTiles: plan.total, CreatedBy: createdBy, Chunks: chunks})
	if err == nil {
		m.wake()
	}
	return job, err
}

var errReplan = errors.New("tile grid, resource or transformation changed; replan the tile cache job")

func jobTileRequest(ws *workspace.Workspace, resource *workspace.PublishedResource, req tilecache.JobRequest, z, x, y int) tiles.EngineRequest {
	return tiles.EngineRequest{
		Workspace: ws, Resource: resource, TileType: req.TileType, MatrixSet: req.TileMatrixSet,
		Grid: tiles.Snapshot(req.TileMatrixSet), GridDigest: req.GridDigest,
		Zoom: z, Column: x, Row: y, Format: req.Format, Style: req.Style,
		UseCache: true, Force: req.Operation != tilecache.OperationTruncate,
	}
}

// Hash the same effective generation and operation as the serving path.
// Coordinates vary within the job and are excluded from this revision.
func (m *Manager) revision(ws *workspace.Workspace, resource *workspace.PublishedResource, req tilecache.JobRequest, z, x, y int) (string, error) {
	if ws.Settings == nil {
		return "", errReplan
	}
	settings := ws.Settings.OGCTilesAPI.Settings
	if !contains(settings.TileMatrixSets, req.TileMatrixSet) {
		return "", errReplan
	}
	tile, err := m.engine.PrepareJobTile(jobTileRequest(ws, resource, req, z, x, y))
	if err != nil {
		return "", err
	}
	if req.Operation != tilecache.OperationTruncate {
		if !settings.CacheEnabled || (!ws.Settings.OGCTilesAPI.Enabled && !ws.Settings.WMTS.Enabled) {
			return "", errors.New("tile service or cache disabled")
		}
		enabled, formats := settings.MapTiles.Enabled, settings.MapTiles.Formats
		if req.TileType == "vector" {
			enabled, formats = settings.VectorTiles.Enabled, settings.VectorTiles.Formats
			if req.Format != tiles.MediaTypeMVT {
				return "", errors.New("vector tiles require the MVT format")
			}
		}
		if !enabled || len(formats) > 0 && !contains(formats, tile.Identity().Format) {
			return "", errors.New("tile format is disabled")
		}
	}
	return tile.Revision(), nil
}

func (m *Manager) validateRevision(ws *workspace.Workspace, r *workspace.PublishedResource, req tilecache.JobRequest, chunk *tilecache.JobChunk) error {
	if !req.AllResources {
		if r == nil {
			return errReplan
		}
		id, gen, kind := resourceIdentity(r)
		if id != req.ResourceID || gen != req.Generation || kind != req.ResourceKind {
			return errReplan
		}
	}
	if req.TileMatrixSet != "" {
		if req.GridDigest == "" {
			if req.TileMatrixSet != tiles.TMSWebMercatorQuad && req.TileMatrixSet != tiles.TMSWorldCRS84Quad {
				return errReplan
			}
		} else if tiles.Snapshot(req.TileMatrixSet).Digest() != req.GridDigest {
			return errReplan
		}
	}
	if chunk == nil {
		return nil
	}
	revision, err := m.revision(ws, r, req, chunk.Zoom, chunk.MinCol, chunk.MinRow)
	if err != nil || (req.TransformRevision != "" && req.TransformRevision != revision) || (req.GridDigest != "" && req.TransformRevision == "") {
		return errReplan
	}
	return nil
}

func (m *Manager) Get(ctx context.Context, id string) (*tilecache.Job, error) {
	return m.store.GetTileCacheJob(ctx, id)
}

func (m *Manager) ActiveGridJobs(ctx context.Context, grid string) ([]string, error) {
	return m.store.ActiveGridJobs(ctx, grid)
}

func (m *Manager) List(ctx context.Context, workspaceID string, limit int) ([]*tilecache.Job, error) {
	return m.store.ListTileCacheJobs(ctx, workspaceID, limit)
}

func (m *Manager) Cancel(ctx context.Context, id string) error {
	err := m.store.RequestTileCacheJobCancel(ctx, id)
	m.wake()
	return err
}

func (m *Manager) Close(ctx context.Context) error {
	m.cancel()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Health reports whether the durable job coordinator is still running and
// its backing persistent cache remains writable.
func (m *Manager) Health(_ context.Context) error {
	if err := m.ctx.Err(); err != nil {
		return fmt.Errorf("tile job coordinator stopped: %w", err)
	}
	if !m.persistent.Writable() {
		return tilecache.ErrOwnershipLost
	}
	return nil
}

func (m *Manager) worker() {
	defer m.wg.Done()
	for {
		job, err := m.claimNext(m.ctx)
		if err == nil && job != nil {
			m.run(job)
			continue
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.notify:
		case <-time.After(time.Second):
		}
	}
}

func (m *Manager) claimNext(ctx context.Context) (*tilecache.Job, error) {
	m.claimMu.Lock()
	defer m.claimMu.Unlock()
	job, err := m.store.ClaimNextTileCacheJob(ctx)
	if err != nil || job == nil {
		return job, err
	}
	if m.lifecycleBlocked(job.WorkspaceID, job.Request.ResourceID, job.Request.AllResources) {
		status, now := tilecache.JobCancelled, time.Now().UTC()
		_, err := m.store.UpdateTileCacheJob(ctx, job.ID, tilecache.JobUpdate{Status: &status, CompletedAt: &now})
		return nil, err
	}
	return job, nil
}

// QuiesceLifecycle prevents new jobs for a deletion scope, cancels matching
// queued/running jobs, and waits until no matching job can still write tiles.
// An empty resourceIDs slice quiesces the whole workspace.
func (m *Manager) QuiesceLifecycle(ctx context.Context, workspaceID string, resourceIDs []string) error {
	m.lifecycleMu.Lock()
	if len(resourceIDs) == 0 {
		m.blockedWorkspaces[workspaceID] = true
	} else {
		if m.blockedResources[workspaceID] == nil {
			m.blockedResources[workspaceID] = make(map[string]bool)
		}
		for _, resourceID := range resourceIDs {
			m.blockedResources[workspaceID][resourceID] = true
		}
	}
	m.lifecycleMu.Unlock()
	m.wake()

	if err := m.persistent.CancelLifecycleJobs(ctx, workspaceID, resourceIDs); err != nil {
		return err
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		active, err := m.persistent.ActiveLifecycleJobs(ctx, workspaceID, resourceIDs)
		if err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *Manager) lifecycleBlocked(workspaceID, resourceID string, allResources bool) bool {
	m.lifecycleMu.RLock()
	defer m.lifecycleMu.RUnlock()
	if m.blockedWorkspaces[workspaceID] {
		return true
	}
	resources := m.blockedResources[workspaceID]
	return resources != nil && (allResources || resources[resourceID])
}

func (m *Manager) run(job *tilecache.Job) {
	ws, release, ok := m.registry.AcquireByID(job.WorkspaceID)
	defer release()
	if !ok {
		m.finishFailed(job, "workspace no longer exists")
		return
	}
	var resource *workspace.PublishedResource
	if !job.Request.AllResources {
		resource = resolveResource(ws, firstNonEmpty(job.Request.ResourceID, job.Request.Resource))
		if resource == nil {
			m.finishFailed(job, "resource no longer exists; replan the tile cache job")
			return
		}
	}
	chunks, err := m.store.ListTileCacheJobChunks(m.ctx, job.ID)
	if err != nil {
		m.finishFailed(job, err.Error())
		return
	}
	if len(chunks) == 0 && (job.Request.Operation != tilecache.OperationTruncate || job.Request.Bounds != nil) {
		m.finishFailed(job, "job has no durable tile chunks")
		return
	}
	if m.cancelRequested(job.ID) {
		status, now := tilecache.JobCancelled, time.Now().UTC()
		_, _ = m.store.UpdateTileCacheJob(m.ctx, job.ID, tilecache.JobUpdate{Status: &status, CompletedAt: &now})
		return
	}
	if (m.cfg.MaxTilesPerJob > 0 && job.TotalTiles > m.cfg.MaxTilesPerJob) || len(chunks) > maxJobChunks {
		m.finishFailed(job, "job exceeds current tile or chunk limit; replan the tile cache job")
		return
	}
	var first *tilecache.JobChunk
	if len(chunks) > 0 {
		first = &chunks[0]
	}
	if err := m.validateRevision(ws, resource, job.Request, first); err != nil {
		m.finishFailed(job, err.Error())
		return
	}
	if first != nil && job.Request.TransformRevision == "" {
		// Pre-revision built-in jobs may resume, but still pin this run to
		// one revision across all chunks.
		job.Request.TransformRevision, err = m.revision(ws, resource, job.Request, first.Zoom, first.MinCol, first.MinRow)
		if err != nil {
			m.finishFailed(job, errReplan.Error())
			return
		}
	}
	if job.Request.Operation == tilecache.OperationTruncate && job.Request.Bounds == nil && len(chunks) == 0 {
		selector := tilecache.Selector{WorkspaceID: job.WorkspaceID, GridDigest: job.Request.GridDigest}
		if resource != nil {
			selector.ResourceID = job.Request.ResourceID
			selector.Generation = max(1, job.Request.Generation)
		}
		selector.TileType, selector.MatrixSet, selector.Format = job.Request.TileType, job.Request.TileMatrixSet, job.Request.Format
		selector.MinZoom, selector.MaxZoom = job.Request.MinZoom, job.Request.MaxZoom
		if resource != nil && job.Request.Style != "" {
			selector.StyleName, err = m.engine.ResolveStyleName(ws, resource, job.Request.Style)
			if err != nil {
				m.finishFailed(job, err.Error())
				return
			}
		}
		result, deleteErr := m.persistent.Delete(m.ctx, selector)
		if deleteErr != nil {
			m.finishFailed(job, deleteErr.Error())
			return
		}
		if m.memory != nil {
			m.memory.InvalidateTiles(job.WorkspaceID)
		}
		processed, bytesDeleted, now, status := result.Entries, result.Bytes, time.Now().UTC(), tilecache.JobSucceeded
		_, _ = m.store.UpdateTileCacheJob(m.ctx, job.ID, tilecache.JobUpdate{Status: &status, TotalTiles: &processed, ProcessedTiles: &processed, SucceededTiles: &processed, BytesDeleted: &bytesDeleted, CompletedAt: &now})
		return
	}

	state := &jobState{job: job}
	queue := make(chan tilecache.JobChunk)
	var workers sync.WaitGroup
	workerCount := min(m.cfg.WorkerCount, max(1, len(chunks)))
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for chunk := range queue {
				m.runChunk(state, &chunk)
			}
		}()
	}
	for _, chunk := range chunks {
		if state.quotaExceeded.Load() || state.checkpointFailed.Load() || state.stale.Load() || state.cancelled.Load() || state.interrupted.Load() {
			break
		}
		if chunk.Status == "succeeded" {
			continue
		}
		queue <- chunk
	}
	close(queue)
	workers.Wait()
	if job.Request.Operation == tilecache.OperationTruncate && m.memory != nil {
		// A bounded truncate deletes exact durable keys, but the same payloads may
		// still be present in the process-local L1 cache.
		m.memory.InvalidateTiles(job.WorkspaceID)
	}

	current, _ := m.store.GetTileCacheJob(m.ctx, job.ID)
	now := time.Now().UTC()
	if state.interrupted.Load() {
		return
	}
	if state.cancelled.Load() || (current != nil && current.CancelRequested) {
		status := tilecache.JobCancelled
		_, _ = m.store.UpdateTileCacheJob(context.WithoutCancel(m.ctx), job.ID, tilecache.JobUpdate{Status: &status, CompletedAt: &now})
		return
	}
	status := tilecache.JobSucceeded
	message := ""
	if state.checkpointFailed.Load() {
		m.finishFailed(job, "could not save tile progress; replan the tile cache job")
		return
	}
	if state.quotaExceeded.Load() {
		status, message = tilecache.JobFailed, tiles.ErrTileQuota.Error()
	} else if state.stale.Load() {
		status, message = tilecache.JobFailed, errReplan.Error()
	} else if job.FailedTiles+state.failed.Load() > 0 {
		status, message = tilecache.JobFailed, "one or more tiles failed"
	}
	_, _ = m.store.UpdateTileCacheJob(context.WithoutCancel(m.ctx), job.ID, state.update(status, message, &now))
}

type jobState struct {
	job              *tilecache.Job
	processed        atomic.Int64
	succeeded        atomic.Int64
	skipped          atomic.Int64
	failed           atomic.Int64
	bytesWritten     atomic.Int64
	bytesDeleted     atomic.Int64
	cancelled        atomic.Bool
	stale            atomic.Bool
	checkpointFailed atomic.Bool
	quotaExceeded    atomic.Bool
	interrupted      atomic.Bool
	updateMu         sync.Mutex
}

func (s *jobState) update(status tilecache.JobStatus, message string, completed *time.Time) tilecache.JobUpdate {
	processed := s.job.ProcessedTiles + s.processed.Load()
	succeeded := s.job.SucceededTiles + s.succeeded.Load()
	skipped := s.job.SkippedTiles + s.skipped.Load()
	failed := s.job.FailedTiles + s.failed.Load()
	bytesWritten := s.job.BytesWritten + s.bytesWritten.Load()
	bytesDeleted := s.job.BytesDeleted + s.bytesDeleted.Load()
	return tilecache.JobUpdate{Status: &status, ProcessedTiles: &processed, SucceededTiles: &succeeded, SkippedTiles: &skipped, FailedTiles: &failed, BytesWritten: &bytesWritten, BytesDeleted: &bytesDeleted, ErrorMessage: &message, CompletedAt: completed}
}

func (m *Manager) runChunk(state *jobState, chunk *tilecache.JobChunk) {
	if m.ctx.Err() != nil {
		state.interrupted.Store(true)
		return
	}
	if state.quotaExceeded.Load() || state.checkpointFailed.Load() || state.cancelled.Load() || state.stale.Load() {
		return
	}
	ws, release, ok := m.registry.AcquireByID(state.job.WorkspaceID)
	defer release()
	if !ok {
		state.stale.Store(true)
		return
	}
	resource := resolveResource(ws, state.job.Request.ResourceID)
	if m.validateRevision(ws, resource, state.job.Request, chunk) != nil {
		state.stale.Store(true)
		return
	}
	chunk.Status = "running"
	_ = m.store.UpdateTileCacheJobChunk(m.ctx, *chunk)
	width := int64(chunk.MaxCol - chunk.MinCol + 1)
	total := width * int64(chunk.MaxRow-chunk.MinRow+1)
	for chunk.NextOffset < total {
		if m.ctx.Err() != nil {
			state.interrupted.Store(true)
			chunk.Status = "queued"
			_ = m.store.UpdateTileCacheJobChunk(context.WithoutCancel(m.ctx), *chunk)
			return
		}
		if state.quotaExceeded.Load() || state.checkpointFailed.Load() || state.stale.Load() {
			return
		}
		if m.cancelRequested(state.job.ID) {
			state.cancelled.Store(true)
			chunk.Status = "cancelled"
			_ = m.store.UpdateTileCacheJobChunk(context.WithoutCancel(m.ctx), *chunk)
			return
		}
		offset := chunk.NextOffset
		column := chunk.MinCol + int(offset%width)
		row := chunk.MinRow + int(offset/width)
		bytes, skipped, err := m.processTile(ws, resource, state.job.Request, chunk.Zoom, column, row)
		if m.ctx.Err() != nil {
			state.interrupted.Store(true)
			chunk.Status = "queued"
			_ = m.store.UpdateTileCacheJobChunk(context.WithoutCancel(m.ctx), *chunk)
			return
		}
		if errors.Is(err, tiles.ErrTileQuota) {
			state.quotaExceeded.Store(true)
			chunk.Status, chunk.LastError = "failed", err.Error()
			_ = m.store.UpdateTileCacheJobChunk(m.ctx, *chunk)
			return
		}
		if errors.Is(err, errReplan) {
			state.stale.Store(true)
			chunk.Status, chunk.LastError = "failed", errReplan.Error()
			_ = m.store.UpdateTileCacheJobChunk(m.ctx, *chunk)
			return
		}
		state.updateMu.Lock()
		chunk.NextOffset++
		state.processed.Add(1)
		if err != nil {
			state.failed.Add(1)
			chunk.Attempts++
			chunk.LastError = err.Error()
		} else if skipped {
			state.skipped.Add(1)
		} else {
			state.succeeded.Add(1)
			if state.job.Request.Operation == tilecache.OperationTruncate {
				state.bytesDeleted.Add(bytes)
			} else {
				state.bytesWritten.Add(bytes)
			}
		}
		if chunk.NextOffset == total {
			chunk.Status = "succeeded"
		}
		update := state.update(tilecache.JobRunning, "", nil)
		update.Chunk = chunk
		_, saveErr := m.store.UpdateTileCacheJob(context.WithoutCancel(m.ctx), state.job.ID, update)
		state.updateMu.Unlock()
		if saveErr != nil {
			state.checkpointFailed.Store(true)
			return
		}
	}
}

func (m *Manager) processTile(ws *workspace.Workspace, resource *workspace.PublishedResource, request tilecache.JobRequest, zoom, column, row int) (int64, bool, error) {
	tile, err := m.engine.PrepareJobTile(jobTileRequest(ws, resource, request, zoom, column, row))
	if err != nil || (request.TransformRevision != "" && tile.Revision() != request.TransformRevision) {
		return 0, false, errReplan
	}
	identity := tile.Identity()
	if request.Operation == tilecache.OperationSeed {
		exists, err := m.persistent.Exists(m.ctx, identity)
		if tile.Check() != nil {
			return 0, false, errReplan
		}
		if err != nil || exists {
			return 0, exists, err
		}
	}
	if request.Operation == tilecache.OperationTruncate {
		result, err := m.persistent.DeleteIdentity(m.ctx, identity)
		if tile.Check() != nil {
			return 0, false, errReplan
		}
		return result.Bytes, result.Entries == 0, err
	}
	var lastErr error
	for attempt := 0; attempt <= m.cfg.MaxRetries; attempt++ {
		select {
		case m.renderSlots <- struct{}{}:
		case <-m.ctx.Done():
			return 0, false, m.ctx.Err()
		}
		result, renderErr := tile.Fetch(m.ctx)
		<-m.renderSlots
		if tile.Check() != nil {
			return 0, false, errReplan
		}
		if renderErr == nil {
			exists, existsErr := m.persistent.Exists(m.ctx, identity)
			if existsErr == nil && exists {
				return int64(len(result.Data)), false, nil
			}
			if existsErr != nil {
				renderErr = existsErr
			} else {
				renderErr = errors.New("tile was not persisted; check cache quotas")
			}
		}
		if errors.Is(renderErr, tiles.ErrTileQuota) || errors.Is(renderErr, tilecache.ErrOwnershipLost) {
			return 0, false, renderErr
		}
		lastErr = renderErr
	}
	return 0, false, lastErr
}

func (m *Manager) cancelRequested(jobID string) bool {
	job, err := m.store.GetTileCacheJob(m.ctx, jobID)
	return err == nil && job.CancelRequested
}

func (m *Manager) finishFailed(job *tilecache.Job, message string) {
	status, now := tilecache.JobFailed, time.Now().UTC()
	_, _ = m.store.UpdateTileCacheJob(context.WithoutCancel(m.ctx), job.ID, tilecache.JobUpdate{Status: &status, ErrorMessage: &message, CompletedAt: &now})
}

func (m *Manager) wake() {
	select {
	case m.notify <- struct{}{}:
	default:
	}
}

// Implicit endpoints follow the available levels inside server limits.
// Explicit endpoints are validated by Grid.Plan and never rounded.
func (m *Manager) zoomRange(request tilecache.JobRequest, grid *tilegrid.Grid) (int, int) {
	minimum, maximum := tilegrid.MaxZoom+1, -1
	for _, z := range grid.Levels() {
		if z >= m.tileCfg.MinZoom && z <= m.tileCfg.MaxZoom {
			minimum = min(minimum, z)
			maximum = max(maximum, z)
		}
	}
	if request.MinZoom != nil {
		minimum = *request.MinZoom
	}
	if request.MaxZoom != nil {
		maximum = *request.MaxZoom
	}
	return minimum, maximum
}

func resolveResource(ws *workspace.Workspace, identifier string) *workspace.PublishedResource {
	if resource := ws.GetResource(identifier); resource != nil {
		return resource
	}
	for _, resource := range ws.VisibleResources("super_admin") {
		id, _, _ := resourceIdentity(resource)
		if id == identifier {
			return resource
		}
	}
	return nil
}

func resourceIdentity(resource *workspace.PublishedResource) (string, int64, string) {
	if resource.Layer != nil {
		return resource.Layer.ID, resource.Layer.TileCacheGeneration, string(workspace.ResourceFeature)
	}
	if resource.Coverage != nil {
		return resource.Coverage.ID, resource.Coverage.TileCacheGeneration, string(workspace.ResourceCoverage)
	}
	if resource.Group != nil {
		return resource.Group.ID, resource.Group.TileCacheGeneration, string(workspace.ResourceGroup)
	}
	return "", 0, ""
}

func jobBounds(resource *workspace.PublishedResource, requested *tilecache.Bounds, targetSRID int) (*tilecache.Bounds, error) {
	var bbox [4]float64
	var sourceSRID int
	if requested != nil {
		bbox = requested.BBox
		sourceSRID = parseSRID(requested.CRS)
		if sourceSRID == 0 {
			return nil, errors.New("bounds CRS must be a recognized horizontal CRS")
		}
	} else {
		var extent *store.SpatialExtent
		if resource.Layer != nil {
			extent = resource.Layer.NativeExtent
		} else if resource.Coverage != nil {
			extent = resource.Coverage.NativeExtent
		} else if resource.Group != nil {
			extent = resource.Group.NativeExtent
		}
		if extent == nil || extent.Stale {
			return nil, errors.New("resource extent is unavailable; provide bounds explicitly")
		}
		bbox, sourceSRID = [4]float64{extent.MinX, extent.MinY, extent.MaxX, extent.MaxY}, extent.SRID
	}
	if requested != nil && (bbox[0] >= bbox[2] || bbox[1] >= bbox[3]) {
		return nil, errors.New("bounds must have increasing coordinates")
	}
	transformed, err := transformBounds(bbox, sourceSRID, targetSRID)
	if err != nil {
		return nil, err
	}
	// A point or line data extent still occupies a tile. Include both
	// sides of a boundary conservatively for a zero-width native extent.
	if requested == nil {
		for i := range 2 {
			if transformed[i] == transformed[i+2] {
				transformed[i] = math.Nextafter(transformed[i], math.Inf(-1))
				transformed[i+2] = math.Nextafter(transformed[i+2], math.Inf(1))
			}
		}
	}
	return &tilecache.Bounds{BBox: transformed, CRS: fmt.Sprintf("EPSG:%d", targetSRID)}, nil
}

func transformBounds(bbox [4]float64, source, target int) ([4]float64, error) {
	return crs.TransformBounds(bbox, source, target)
}

func parseSRID(value string) int { return crs.MustParse(value) }

// Cap durable planning memory even when an operator configures a very
// large tile limit. Each descriptor covers at most 1024 tiles.
const maxJobChunks = 65536

func chunkShape(w tilegrid.Window) (int, int) {
	width := min(32, w.MaxCol-w.MinCol+1)
	return width, 1024 / width
}

func chunkCount(windows []tilegrid.Window) (int, error) {
	var total int64
	for _, w := range windows {
		dx, dy := chunkShape(w)
		cols := 1 + (w.MaxCol-w.MinCol)/dx
		rows := 1 + (w.MaxRow-w.MinRow)/dy
		if int64(cols)*int64(rows) > maxJobChunks-total {
			return 0, fmt.Errorf("job exceeds %d chunks; narrow bounds or zoom range", maxJobChunks)
		}
		total += int64(cols) * int64(rows)
	}
	return int(total), nil
}

func materializeChunks(ctx context.Context, windows []tilegrid.Window) ([]tilecache.JobChunk, error) {
	count, err := chunkCount(windows)
	if err != nil {
		return nil, err
	}
	chunks := make([]tilecache.JobChunk, 0, count)
	for _, w := range windows {
		dx, dy := chunkShape(w)
		for y := w.MinRow; y <= w.MaxRow; y += dy {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			for x := w.MinCol; x <= w.MaxCol; x += dx {
				chunks = append(chunks, tilecache.JobChunk{Zoom: w.Zoom, MinCol: x, MaxCol: min(w.MaxCol, x+dx-1), MinRow: y, MaxRow: min(w.MaxRow, y+dy-1), Status: "queued"})
			}
		}
	}
	return chunks, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func intPointer(value int) *int { return &value }
