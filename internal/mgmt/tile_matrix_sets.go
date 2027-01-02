package mgmt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/gridcatalog"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tiles"
	"github.com/tobilg/neoserver/internal/workspace"
)

func (h *handler) tileMatrixSetStore(w http.ResponseWriter) (store.TileMatrixSetStore, bool) {
	catalog, ok := h.store.(store.TileMatrixSetStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "Not Implemented", "tile matrix set persistence is unavailable")
	}
	return catalog, ok
}

func (h *handler) listTileMatrixSets(w http.ResponseWriter, r *http.Request) {
	items := tiles.GetSupportedTileMatrixSets()
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		result = append(result, map[string]any{"id": item.ID, "title": item.Title, "uri": item.URI, "crs": item.CRS,
			"built_in": item.ID == tiles.TMSWebMercatorQuad || item.ID == tiles.TMSWorldCRS84Quad})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tile_matrix_sets": result})
}

func (h *handler) getTileMatrixSet(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.tileMatrixSetStore(w)
	if !ok {
		return
	}
	id := chi.URLParam(r, "tileMatrixSet")
	if id == tiles.TMSWebMercatorQuad || id == tiles.TMSWorldCRS84Quad {
		definition, err := tiles.GetTileMatrixSetDefinition(id)
		if err != nil {
			writeError(w, 500, "Error", "Built-in grid unavailable")
			return
		}
		raw, err := json.Marshal(definition)
		if err != nil {
			writeError(w, 500, "Error", "Could not encode grid")
			return
		}
		digest := sha256.Sum256(raw)
		writeJSON(w, 200, store.TileMatrixSetRecord{ID: id, Definition: raw, Digest: hex.EncodeToString(digest[:])})
		return
	}
	item, err := catalog.GetTileMatrixSet(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not Found", "tile matrix set not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *handler) putTileMatrixSet(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.tileMatrixSetStore(w)
	if !ok {
		return
	}
	id := chi.URLParam(r, "tileMatrixSet")
	var definition tiles.TileMatrixSetDefinition
	if readJSON(r, &definition) != nil {
		writeError(w, http.StatusBadRequest, "Bad Request", "invalid tile matrix set definition")
		return
	}
	if definition.ID == "" {
		definition.ID = id
	}
	if definition.ID != id {
		writeError(w, http.StatusBadRequest, "Bad Request", "definition id must match the URL")
		return
	}
	if id == tiles.TMSWebMercatorQuad || id == tiles.TMSWorldCRS84Quad {
		writeError(w, http.StatusConflict, "Conflict", "built-in tile matrix sets are immutable")
		return
	}
	if err := h.normalizeGrid(&definition); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "Invalid tile matrix set", err.Error())
		return
	}
	canonical, _ := json.Marshal(definition)
	digestBytes := sha256.Sum256(canonical)
	gridChangeMu.Lock()
	defer gridChangeMu.Unlock()
	revision, err := gridRevision(r.Context(), catalog, id)
	if err != nil {
		writeError(w, 503, "Unavailable", "Cannot check the grid revision.")
		return
	}
	if r.URL.Query().Has("revision") {
		requested, parseErr := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if parseErr != nil || requested != revision {
			projectionError(w, store.ErrProjectionConflict)
			return
		}
	}
	digest := hex.EncodeToString(digestBytes[:])
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	impact, err := h.gridImpact(ctx, id, revision, canonical)
	if err != nil {
		writeError(w, 503, "Unavailable", "Cannot check grid dependencies.")
		return
	}
	confirm := r.URL.Query().Get("confirm_in_use") == "true"
	token := r.URL.Query().Get("impact_token")
	if (token != "" && token != impact.Token) || (revision > 0 && (len(impact.Refs) > 0 || len(impact.Jobs) > 0) && (!confirm || token != impact.Token || !r.URL.Query().Has("revision"))) {
		writeError(w, 409, "Grid in use", "Review the current workspaces and active jobs and confirm the replacement.")
		return
	}
	publish, err := gridcatalog.Prepare(ctx, catalog, h.logger, &definition)
	if err != nil {
		writeError(w, 503, "Unavailable", "Cannot prepare the grid catalog.")
		return
	}
	var item *store.TileMatrixSetRecord
	revisions := make(map[string]int64, len(impact.Refs))
	for _, ref := range impact.Refs {
		revisions[ref.ID] = ref.Revision
	}
	err = h.registry.PublishGrid(ctx, id, crs.MustParse(definition.CRS), impact.Refs, func() error {
		var saveErr error
		if checked, ok := catalog.(store.CheckedGridStore); ok {
			item, saveErr = checked.UpsertCheckedGrid(ctx, id, canonical, digest, store.GridChange{Revision: revision, ConfirmInUse: confirm, Dependencies: revisions})
		} else {
			item, saveErr = catalog.UpsertTileMatrixSet(ctx, id, canonical, digest)
		}
		return saveErr
	}, publish)
	if err != nil {
		if !projectionError(w, err) {
			writeError(w, 500, "Internal Error", "Failed to publish tile matrix set")
		}
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *handler) deleteTileMatrixSet(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.tileMatrixSetStore(w)
	if !ok {
		return
	}
	id := chi.URLParam(r, "tileMatrixSet")
	if id == tiles.TMSWebMercatorQuad || id == tiles.TMSWorldCRS84Quad {
		writeError(w, http.StatusConflict, "Conflict", "built-in tile matrix sets are immutable")
		return
	}
	gridChangeMu.Lock()
	defer gridChangeMu.Unlock()
	workspaces, err := h.store.ListWorkspaces(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Internal Error", "failed to inspect tile matrix set references")
		return
	}
	var referencedBy []string
	for _, workspace := range workspaces {
		settings, settingsErr := h.store.GetOGCTilesAPISettings(r.Context(), workspace.ID)
		if settingsErr != nil {
			writeError(w, http.StatusInternalServerError, "Internal Error", "failed to inspect tile matrix set references")
			return
		}
		if slices.Contains(settings.Settings.TileMatrixSets, id) {
			referencedBy = append(referencedBy, workspace.Name)
		}
	}
	if len(referencedBy) > 0 {
		writeError(w, http.StatusConflict, "Conflict", "tile matrix set is referenced by workspaces: "+strings.Join(referencedBy, ", "))
		return
	}
	if err = catalog.DeleteTileMatrixSet(r.Context(), id); err != nil {
		if projectionError(w, err) {
			return
		}
		writeError(w, http.StatusNotFound, "Not Found", "tile matrix set not found")
		return
	}
	if err := gridcatalog.Reload(context.WithoutCancel(r.Context()), catalog, h.logger); err != nil {
		writeError(w, http.StatusInternalServerError, "Internal Error", "tile matrix set was deleted but runtime reload failed")
		return
	}
	for _, ws := range h.registry.List() {
		h.registry.InvalidateWorkspace(ws.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// Preserve catalog-to-runtime publication order across simultaneous grid edits.
var gridChangeMu sync.RWMutex

func gridRevision(ctx context.Context, catalog store.TileMatrixSetStore, id string) (int64, error) {
	record, err := catalog.GetTileMatrixSet(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return record.Revision, nil
}

func (h *handler) normalizeGrid(d *tiles.TileMatrixSetDefinition) error {
	if err := tiles.NormalizeTileMatrixSet(d); err != nil {
		return err
	}
	cfg := h.cfg.Tiles
	for _, m := range d.TileMatrices {
		z, err := strconv.Atoi(m.ID)
		if err != nil || z < cfg.MinZoom || z > cfg.MaxZoom {
			return fmt.Errorf("matrix %s outside configured zoom range %d–%d", m.ID, cfg.MinZoom, cfg.MaxZoom)
		}
	}
	return nil
}

func (h *handler) validateTileMatrixSet(w http.ResponseWriter, r *http.Request) {
	catalog, ok := h.tileMatrixSetStore(w)
	if !ok {
		return
	}
	var d tiles.TileMatrixSetDefinition
	if readJSON(r, &d) != nil {
		writeError(w, 400, "Bad request", "Expected a tile matrix set definition.")
		return
	}
	if err := h.normalizeGrid(&d); err != nil {
		writeError(w, 422, "Invalid tile matrix set", err.Error())
		return
	}
	revision, err := gridRevision(r.Context(), catalog, d.ID)
	if err != nil {
		writeError(w, 503, "Unavailable", "Cannot check the grid revision.")
		return
	}
	canonical, _ := json.Marshal(d)
	impact, err := h.gridImpact(r.Context(), d.ID, revision, canonical)
	if err != nil {
		writeError(w, 503, "Unavailable", "Cannot check grid dependencies.")
		return
	}
	names := make([]string, 0, len(impact.Refs))
	for _, ref := range impact.Refs {
		names = append(names, ref.Name)
	}
	slices.Sort(names)
	m := d.TileMatrices[0]
	x, y := m.PointOfOrigin[0], m.PointOfOrigin[1]
	sample := [4]float64{x, y - m.CellSize*float64(m.TileHeight), x + m.CellSize*float64(m.TileWidth), y}
	writeJSON(w, 200, map[string]any{"definition": d, "revision": revision, "workspaces": names, "active_jobs": impact.Jobs, "impact_token": impact.Token, "sample_bounds": sample})
}

type gridImpact struct {
	Refs  []workspace.GridDependency
	Jobs  []string
	Token string
}

// Bind acknowledgement to the normalized draft and a stable ordering of
// dependencies, including workspaces enabled after an earlier review.
func (h *handler) gridImpact(ctx context.Context, id string, revision int64, definition []byte) (gridImpact, error) {
	impact := gridImpact{Refs: h.registry.GridDependencies(id), Jobs: []string{}}
	if h.tileJobs != nil {
		jobs, err := h.tileJobs.ActiveGridJobs(ctx, id)
		if err != nil {
			return impact, err
		}
		impact.Jobs = append(impact.Jobs, jobs...)
		slices.Sort(impact.Jobs)
	}
	data, err := json.Marshal([]any{revision, json.RawMessage(definition), impact.Refs, impact.Jobs})
	if err != nil {
		return impact, err
	}
	digest := sha256.Sum256(data)
	impact.Token = hex.EncodeToString(digest[:])
	return impact, nil
}
