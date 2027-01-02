package tiles

import (
	"context"
	"errors"
	"html"
	"image"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/datasource/tilearchive"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

// ArchiveProfile is the common intersection used in discovery and on reads.
// WMTS has its own enablement and public flags, but shares format settings.
func ArchiveProfile(ws *workspace.Workspace, res *workspace.PublishedResource, cfg conf.Tiles, wmts bool) (store.ArchiveMetadata, bool) {
	m := res.Archive.Metadata
	s := ws.Settings.OGCTilesAPI.Settings
	m.MinZoom = max(m.MinZoom, cfg.MinZoom)
	m.MaxZoom = min(m.MaxZoom, cfg.MaxZoom, 24)
	if len(m.Center) == 3 && (m.Center[2] < float64(m.MinZoom) || m.Center[2] > float64(m.MaxZoom)) {
		m.Center = nil
	}
	if m.MinZoom > m.MaxZoom || !slices.Contains(s.TileMatrixSets, m.Matrix) {
		return m, false
	}
	if m.Format == MediaTypeMVT {
		return m, s.VectorTiles.Enabled && slices.Contains(s.VectorTiles.Formats, m.Format) && (!wmts || ws.Settings.WMTS.VectorTilesEnabled)
	}
	return m, s.MapTiles.Enabled && slices.Contains(s.MapTiles.Formats, m.Format)
}

func (e *Engine) fetchArchive(ctx context.Context, req EngineRequest) (*EngineResult, error) {
	res := req.Resource
	m, ok := ArchiveProfile(req.Workspace, res, e.cfg.Tiles, false)
	if !ok || req.MatrixSet != m.Matrix || req.Format != m.Format || req.Zoom < m.MinZoom || req.Zoom > m.MaxZoom || (req.TileType == DataTypeVector) != (m.Format == MediaTypeMVT) || (req.Style != "" && req.Style != "default") || req.Time != "" || req.Elevation != "" {
		return nil, tilearchive.ErrInvalid
	}
	if res.Service.ArchiveSource == nil {
		return nil, tilearchive.ErrUnavailable
	}
	data, err := res.Service.ArchiveSource.Read(ctx, req.Zoom, req.Column, req.Row, req.Workspace.Settings.OGCTilesAPI.Settings)
	if err != nil {
		return nil, err
	}
	return &EngineResult{ContentType: m.Format, Data: data, CacheStatus: "BYPASS", CacheTier: "archive"}, nil
}

var emptyTiles sync.Map

// EmptyArchiveTile supplies WMTS clients a correctly typed empty response.
func EmptyArchiveTile(format string) (*EngineResult, error) {
	var data []byte
	if format != MediaTypeMVT {
		if cached, ok := emptyTiles.Load(format); ok {
			data = cached.([]byte)
		} else {
			f, err := ParseTileFormat(format)
			if err != nil {
				return nil, err
			}
			data, err = NewMapTileGenerator(256).encodeImage(image.NewRGBA(image.Rect(0, 0, 256, 256)), f)
			if err != nil {
				return nil, err
			}
			emptyTiles.Store(format, data)
		}
	}
	return &EngineResult{ContentType: format, Data: data, CacheStatus: "BYPASS", CacheTier: "archive"}, nil
}

func archivePath(m store.ArchiveMetadata) (string, string) {
	if m.Format == MediaTypeMVT {
		return "tiles", DataTypeVector
	}
	return "map/tiles", DataTypeMap
}

func archiveCollection(base string, a *store.TileArchive) Collection {
	path, kind := archivePath(a.Metadata)
	root := base + "/collections/" + urlPathEscape(a.PublicID)
	return Collection{ID: a.PublicID, Title: a.Title, Description: a.Description, Links: []Link{
		{Href: root, Rel: "self", Type: MediaTypeJSON},
		{Href: root + "/" + path, Rel: "http://www.opengis.net/def/rel/ogc/1.0/tilesets-" + kind, Type: MediaTypeJSON},
		{Href: root + "/tilejson.json", Rel: "describedby", Type: MediaTypeJSON},
	}}
}

// Dispatch only archive-backed collection routes, after workspace authentication.
// Other kinds keep their existing rendering, negotiation and cache behavior.
func (h *workspaceHandler) serveArchive(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace, route string) bool {
	id := pathParam(r, "collectionId")
	if id == "" {
		return false
	}
	res := ws.ArchiveResource(id)
	if res == nil || res.Archive == nil {
		return false
	}
	a := res.Archive
	m, ok := ArchiveProfile(ws, res, h.cfg.Tiles, false)
	path, kind := archivePath(m)
	grid := pathParam(r, "tileMatrixSetId")
	if !ok || !res.ArchiveVisible(workspaceRole(r, ws.ID)) || (route != kind && route != "collection" && route != "tilejson") || (grid != "" && grid != m.Matrix) {
		writeErr(w, 404, "NotFound", "collection not found")
		return true
	}
	if res.Service.ArchiveSource == nil {
		writeErr(w, 503, "ServiceUnavailable", "archive unavailable")
		return true
	}
	if route != "collection" && route != "tilejson" && pathParam(r, "tileMatrix") != "" {
		h.archivePayload(w, r, ws, res, m, kind)
		return true
	}
	base := h.workspaceBaseURL(r, ws.Name)
	if route == "collection" {
		writeJSON(w, 200, archiveCollection(base, a))
		return true
	}
	if route == "tilejson" {
		opts := TileJSONOptions{BaseURL: h.getBaseURL(r), WorkspaceName: ws.Name, CollectionID: id, DataType: kind, TileMatrixSet: m.Matrix, Format: strings.TrimPrefix(m.Format, "image/")}
		doc := TileJSON{TileJSON: "3.0.0", Name: a.Title, Description: a.Description, Scheme: "xyz", Tiles: []string{buildTileURL(opts)}, Attribution: html.EscapeString(m.Attribution), Bounds: m.Bounds, MinZoom: m.MinZoom, MaxZoom: m.MaxZoom, Center: m.Center}
		for _, l := range m.Layers {
			v := VectorLayer{ID: l.ID, Description: l.Description, Fields: l.Fields}
			if l.MinZoom != nil {
				v.MinZoom = max(m.MinZoom, *l.MinZoom)
			}
			if l.MaxZoom != nil {
				v.MaxZoom = min(m.MaxZoom, *l.MaxZoom)
			}
			doc.VectorLayers = append(doc.VectorLayers, v)
		}
		writeJSON(w, 200, doc)
		return true
	}
	list := base + "/collections/" + urlPathEscape(id) + "/" + path
	tms, _ := GetTileMatrixSetDefinition(m.Matrix)
	set := TileSetMetadata{Title: a.Title, Description: a.Description, DataType: kind, TileMatrixSetID: m.Matrix, TileMatrixSetURI: tms.URI, CRS: tms.CRS, Links: []Link{
		{Href: list + "/" + m.Matrix, Rel: "self", Type: MediaTypeJSON},
		{Href: base + "/tileMatrixSets/" + m.Matrix, Rel: "http://www.opengis.net/def/rel/ogc/1.0/tiling-scheme", Type: MediaTypeJSON},
		{Href: ogcTileItemURL(base, id, path, m.Matrix), Rel: "item", Type: m.Format, Templated: true},
	}}
	for z := m.MinZoom; z <= m.MaxZoom; z++ {
		set.TileMatrixSetLimits = append(set.TileMatrixSetLimits, TileMatrixSetLimits{TileMatrixID: strconv.Itoa(z), MaxTileRow: 1<<z - 1, MaxTileCol: 1<<z - 1})
	}
	if grid == "" {
		writeJSON(w, 200, TileSetList{TileSets: []TileSetMetadata{set}, Links: []Link{{Href: list, Rel: "self", Type: MediaTypeJSON}}})
	} else {
		writeJSON(w, 200, set)
	}
	return true
}

func (h *workspaceHandler) archivePayload(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace, res *workspace.PublishedResource, m store.ArchiveMetadata, kind string) {
	coord, bad := parseOGCTileCoordinates(r)
	if bad != "" || coord.Matrix < m.MinZoom || coord.Matrix > m.MaxZoom || ValidateTileCoords(m.Matrix, coord.Matrix, coord.Column, coord.Row) != nil {
		writeErr(w, 400, "InvalidParameter", "invalid archive tile coordinates")
		return
	}
	q := r.URL.Query()
	f := q.Get("f")
	if imageFormat, err := ParseTileFormat(f); err == nil && f != "" {
		f = GetContentType(imageFormat)
	}
	if f == "mvt" || f == "pbf" {
		f = MediaTypeMVT
	}
	if (f != "" && f != m.Format) || (q.Get("style") != "" && q.Get("style") != "default") || q.Has("time") || q.Has("datetime") || q.Has("elevation") {
		writeErr(w, 400, "InvalidParameter", "unsupported archive format, style or dimension")
		return
	}
	result, err := h.tileEngine().Fetch(r.Context(), EngineRequest{Workspace: ws, Resource: res, TileType: kind, MatrixSet: m.Matrix, Zoom: coord.Matrix, Column: coord.Column, Row: coord.Row, Format: m.Format})
	if errors.Is(err, tilearchive.ErrEmpty) {
		w.WriteHeader(204)
		return
	}
	if err != nil {
		writeErr(w, 503, "ServiceUnavailable", "archive tile unavailable")
		return
	}
	w.Header().Set("Content-Type", result.ContentType)
	w.Header().Set("X-Cache", result.CacheStatus)
	w.Header().Set("X-Cache-Tier", result.CacheTier)
	_, _ = w.Write(result.Data)
}
