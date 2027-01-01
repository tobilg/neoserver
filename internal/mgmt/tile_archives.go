package mgmt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tobilg/neoserver/internal/datasource/tilearchive"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

// Keep feature and coverage workflows separate from archive discovery.
func (h *handler) rejectArchiveService(w http.ResponseWriter, wsID, serviceID string) bool {
	ws, release, ok := h.registry.AcquireByID(wsID)
	if !ok {
		return false
	}
	defer release()
	if svc := ws.GetService(serviceID); svc != nil && svc.Type.IsTileArchive() {
		writeError(w, 400, "Bad Request", "use discover-tiles and tile-archive for this service")
		return true
	}
	return false
}

type archiveInput struct {
	PublicID     string   `json:"public_id"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Enabled      *bool    `json:"enabled"`
	Public       *bool    `json:"public"`
	AllowedRoles []string `json:"allowed_roles"`
}

func (h *handler) archiveService(w http.ResponseWriter, r *http.Request) *store.Service {
	ws, err := h.resolveWorkspaceID(r.Context(), chi.URLParam(r, "workspace"))
	if err != nil {
		writeError(w, 404, "Not Found", "workspace not found")
		return nil
	}
	id, err := h.resolveServiceID(r.Context(), ws, chi.URLParam(r, "service"))
	if err != nil {
		writeError(w, 404, "Not Found", "service not found")
		return nil
	}
	svc, err := h.store.GetService(r.Context(), id)
	if err != nil || svc.WorkspaceID != ws {
		writeError(w, 404, "Not Found", "service not found")
		return nil
	}
	if !svc.Type.IsTileArchive() {
		writeError(w, 400, "Bad Request", "tile archive service required")
		return nil
	}
	return svc
}

func (h *handler) discoverTiles(w http.ResponseWriter, r *http.Request) {
	svc := h.archiveService(w, r)
	if svc == nil {
		return
	}
	reader, err := h.registry.PrepareSource(r.Context(), svc)
	if err != nil {
		if errors.Is(err, tilearchive.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			writeError(w, 503, "Unavailable", "archive unavailable")
		} else {
			writeError(w, 400, "Bad Request", err.Error())
		}
		return
	}
	defer reader.Close()
	metadata := reader.(*tilearchive.Reader).Metadata()
	if ws, ok := h.registry.GetByID(svc.WorkspaceID); ok {
		if live := ws.GetService(svc.ID); live != nil && live.Archive != nil {
			old := live.Archive.Metadata
			if old.Format != metadata.Format {
				metadata.Warnings = append(metadata.Warnings, "The format changed. Unpublish before replacing the archive.")
			}
			if old.MinZoom != metadata.MinZoom || old.MaxZoom != metadata.MaxZoom {
				metadata.Warnings = append(metadata.Warnings, "The zoom range changed. Check client zoom settings.")
			}
			if !reflect.DeepEqual(old.Layers, metadata.Layers) {
				metadata.Warnings = append(metadata.Warnings, "Vector layer metadata changed. Check client styles.")
			}
		}
	}
	writeJSON(w, 200, metadata)
}

func (h *handler) tileArchive(w http.ResponseWriter, r *http.Request) {
	svc := h.archiveService(w, r)
	if svc == nil {
		return
	}
	ctx := r.Context()
	var result *store.TileArchive
	var err error
	status := 200
	if r.Method == http.MethodGet {
		result, err = h.store.(store.ArchiveStore).GetTileArchive(ctx, svc.WorkspaceID, svc.ID)
	} else {
		refresh := strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/refresh")
		create := r.Method == http.MethodPost && !refresh
		var publication *store.TileArchive
		if create || r.Method == http.MethodPut {
			var in archiveInput
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if decoder.Decode(&in) != nil || decoder.Decode(&struct{}{}) != io.EOF || !isXMLNCName(in.PublicID) || in.Public == nil || in.AllowedRoles == nil {
				writeError(w, 400, "Bad Request", "a valid public_id, public and allowed_roles are required")
				return
			}
			for _, role := range in.AllowedRoles {
				if strings.TrimSpace(role) == "" {
					writeError(w, 400, "Bad Request", "role names cannot be empty")
					return
				}
			}
			publication = &store.TileArchive{PublicID: in.PublicID, Title: in.Title, Description: in.Description, Enabled: in.Enabled == nil || *in.Enabled, Public: *in.Public, AllowedRoles: in.AllowedRoles}
			if create {
				status = 201
			}
		}
		result, err = h.registry.ChangeArchive(ctx, svc.WorkspaceID, svc.ID, publication, create, refresh)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, 404, "Not Found", "tile archive not published")
	case errors.Is(err, store.ErrDuplicateKey):
		writeError(w, 409, "Conflict", "service or public ID already published")
	case errors.Is(err, workspace.ErrArchiveIncompatible):
		writeError(w, 409, "Conflict", "unpublish before changing native format")
	case errors.Is(err, tilearchive.ErrUnavailable), errors.Is(err, context.DeadlineExceeded), errors.Is(err, tilearchive.ErrLimit):
		writeError(w, 503, "Unavailable", "archive unavailable or resource limit reached")
	case err != nil:
		writeError(w, 400, "Bad Request", "could not publish archive, inspect the source and settings")
	case r.Method == http.MethodDelete:
		w.WriteHeader(204)
	default:
		writeJSON(w, status, result)
	}
}
