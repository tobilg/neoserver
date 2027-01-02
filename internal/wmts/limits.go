package wmts

import (
	"bytes"
	"fmt"
	"math"
	"strconv"

	"github.com/tobilg/neoserver/internal/tiles"
	"github.com/tobilg/neoserver/internal/workspace"
)

type matrixLimits struct{ minRow, maxRow, minCol, maxCol int }

// Both advertisement and request validation use this calculation. Unknown or
// stale envelopes keep the full matrix available, as before limits were enabled.
func resourceMatrixLimits(resource *workspace.PublishedResource, matrixSet string, matrix tiles.TileMatrix) (matrixLimits, bool) {
	return snapshotLimits(resource, tiles.Snapshot(matrixSet), matrix)
}

func snapshotLimits(resource *workspace.PublishedResource, grid tiles.GridSnapshot, matrix tiles.TileMatrix) (matrixLimits, bool) {
	bbox, known := grid.ResourceExtent(resource)
	if !known || len(matrix.PointOfOrigin) != 2 {
		return matrixLimits{}, false
	}
	z, err := strconv.Atoi(matrix.ID)
	if err != nil {
		return matrixLimits{}, false
	}
	if level, ok := grid.Level(z); ok {
		w, hit := level.Intersect(bbox)
		if !hit {
			return matrixLimits{maxRow: -1, maxCol: -1}, true
		}
		return matrixLimits{w.MinRow, w.MaxRow, w.MinCol, w.MaxCol}, true
	}
	// Legacy, non-profile grids are readable using their original geometry.
	w, h := matrix.CellSize*float64(matrix.TileWidth), matrix.CellSize*float64(matrix.TileHeight)
	if w <= 0 || h <= 0 {
		return matrixLimits{}, false
	}
	col := func(x float64) int { return int(math.Floor((x - matrix.PointOfOrigin[0]) / w)) }
	row := func(y float64) int { return int(math.Floor((matrix.PointOfOrigin[1] - y) / h)) }
	limits := matrixLimits{max(0, row(bbox[3])), min(matrix.MatrixHeight-1, row(bbox[1])), max(0, col(bbox[0])), min(matrix.MatrixWidth-1, col(bbox[2]))}
	return limits, true
}

func writeMatrixLimits(document *bytes.Buffer, resource *workspace.PublishedResource, matrixSet string, minZoom, maxZoom int) {
	writeLimits(document, resource, matrixSet, minZoom, maxZoom, true)
}

func writeLimits(document *bytes.Buffer, resource *workspace.PublishedResource, matrixSet string, minZoom, maxZoom int, clip bool) {
	definition, err := tiles.GetTileMatrixSetDefinition(matrixSet)
	if err != nil {
		return
	}
	var content bytes.Buffer
	for _, matrix := range definition.TileMatrices {
		zoom, err := strconv.Atoi(matrix.ID)
		if err != nil || zoom < minZoom || zoom > maxZoom {
			continue
		}
		var limits matrixLimits
		var ok bool
		if clip {
			limits, ok = resourceMatrixLimits(resource, matrixSet, matrix)
		}
		if !ok && resource.Archive != nil {
			limits, ok = matrixLimits{0, matrix.MatrixHeight - 1, 0, matrix.MatrixWidth - 1}, true
		}
		if !ok || limits.minRow > limits.maxRow || limits.minCol > limits.maxCol {
			continue
		}
		content.WriteString(`<TileMatrixLimits><TileMatrix>`)
		xmlText(&content, matrix.ID)
		fmt.Fprintf(&content, `</TileMatrix><MinTileRow>%d</MinTileRow><MaxTileRow>%d</MaxTileRow><MinTileCol>%d</MinTileCol><MaxTileCol>%d</MaxTileCol></TileMatrixLimits>`, limits.minRow, limits.maxRow, limits.minCol, limits.maxCol)
	}
	if content.Len() > 0 {
		document.WriteString(`<TileMatrixSetLimits>`)
		document.Write(content.Bytes())
		document.WriteString(`</TileMatrixSetLimits>`)
	}
}

// Managed custom grids already check overlap in Allows. For global grids,
// preserve the existing opt-in for extent-based WMTS restrictions.
func availableGrid(ws *workspace.Workspace, grid tiles.GridSnapshot, r *workspace.PublishedResource) bool {
	return grid.Allows(r) && (!ws.Settings.WMTS.TileMatrixLimitsEnabled || grid.IntersectsResource(r))
}
