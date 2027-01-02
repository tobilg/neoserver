// Package tilegrid compiles regular top-left grids in native XY coordinates.
// It has no catalog, CRS resolver or rendering dependencies.
package tilegrid

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
)

const MaxZoom = 24

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Matrix is the OGC wire representation, shared with the tiles API.
type Matrix struct {
	ID               string    `json:"id"`
	ScaleDenominator float64   `json:"scaleDenominator"`
	CellSize         float64   `json:"cellSize"`
	CornerOfOrigin   string    `json:"cornerOfOrigin,omitempty"`
	PointOfOrigin    []float64 `json:"pointOfOrigin"`
	TileWidth        int       `json:"tileWidth"`
	TileHeight       int       `json:"tileHeight"`
	MatrixWidth      int       `json:"matrixWidth"`
	MatrixHeight     int       `json:"matrixHeight"`
}

// Level is a value copy. No references to input slices survive compilation.
type Level struct {
	Zoom, Columns, Rows int
	CellSize, Scale     float64
	Bounds              [4]float64
	spanX, spanY        float64
}

type Grid struct {
	bounds [4]float64
	levels []int
	byZoom map[int]Level
}

func (g *Grid) Bounds() [4]float64         { return g.bounds }
func (g *Grid) Levels() []int              { return slices.Clone(g.levels) }
func (g *Grid) Lookup(z int) (Level, bool) { l, ok := g.byZoom[z]; return l, ok }

func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }

func validBounds(b [4]float64) bool {
	return finite(b[0]) && finite(b[1]) && finite(b[2]) && finite(b[3]) && b[0] < b[2] && b[1] < b[3]
}

// Compile validates a managed metre grid. If bounds are omitted, every
// level must describe the same footprint, allowing only rounding noise.
func Compile(id string, matrices []Matrix, bounds *[4]float64, maxZoom int) (*Grid, error) {
	return compile(id, matrices, bounds, maxZoom, 1)
}

// CompileCRS84 preserves the geographic grid convention of the OGC
// WorldCRS84Quad definition (equatorial metres per degree).
func CompileCRS84(id string, matrices []Matrix, bounds *[4]float64, maxZoom int) (*Grid, error) {
	return compile(id, matrices, bounds, maxZoom, 6378137*math.Pi/180)
}

func compile(id string, matrices []Matrix, bounds *[4]float64, maxZoom int, metresPerUnit float64) (*Grid, error) {
	if !identifier.MatchString(id) {
		return nil, fmt.Errorf("id must start with a letter or digit and use at most 128 letters, digits, dots, underscores or hyphens")
	}
	if maxZoom < 0 || maxZoom > MaxZoom || len(matrices) == 0 || len(matrices) > MaxZoom+1 {
		return nil, fmt.Errorf("tileMatrices must contain 1 to %d levels with zoom in [0,%d]", MaxZoom+1, MaxZoom)
	}
	if bounds != nil && !validBounds(*bounds) {
		return nil, fmt.Errorf("boundingBox must have finite, increasing XY corners")
	}
	g := &Grid{byZoom: make(map[int]Level, len(matrices))}
	for i, m := range matrices {
		z, err := strconv.Atoi(m.ID)
		if err != nil || z < 0 || z > maxZoom || strconv.Itoa(z) != m.ID {
			return nil, fmt.Errorf("tileMatrices[%d].id must be a canonical integer in [0,%d]", i, maxZoom)
		}
		if _, ok := g.byZoom[z]; ok {
			return nil, fmt.Errorf("tileMatrices[%d].id duplicates level %d", i, z)
		}
		l, err := compileLevel(m, z, metresPerUnit)
		if err != nil {
			return nil, fmt.Errorf("tileMatrices[%d].%w", i, err)
		}
		g.levels = append(g.levels, z)
		g.byZoom[z] = l
	}
	slices.Sort(g.levels)
	g.bounds = g.byZoom[g.levels[0]].Bounds
	if bounds != nil {
		g.bounds = *bounds
	}
	for _, z := range g.levels {
		l := g.byZoom[z]
		for i, v := range g.bounds {
			// Allow a millionth of a pixel for decimal serialization of grid edges.
			tolerance := 1e-6 * l.CellSize
			delta := l.Bounds[i] - v
			if bounds == nil && math.Abs(delta) > tolerance {
				return nil, fmt.Errorf("boundingBox required because matrix %d has a different extent", z)
			}
			if i >= 2 {
				delta = -delta
			}
			if delta > tolerance {
				return nil, fmt.Errorf("boundingBox coordinate %d is outside matrix %d", i, z)
			}
		}
	}
	return g, nil
}

func compileLevel(m Matrix, z int, metresPerUnit float64) (Level, error) {
	if m.CornerOfOrigin != "" && m.CornerOfOrigin != "topLeft" {
		return Level{}, fmt.Errorf("cornerOfOrigin must be topLeft")
	}
	if len(m.PointOfOrigin) != 2 || !finite(m.PointOfOrigin[0]) || !finite(m.PointOfOrigin[1]) {
		return Level{}, fmt.Errorf("pointOfOrigin must contain finite X and Y")
	}
	if m.TileWidth != 256 || m.TileHeight != 256 {
		return Level{}, fmt.Errorf("tileWidth and tileHeight must be 256")
	}
	if m.MatrixWidth <= 0 || m.MatrixHeight <= 0 || m.MatrixWidth > math.MaxInt/256 || m.MatrixHeight > math.MaxInt/256 || int64(m.MatrixWidth) > math.MaxInt64/int64(m.MatrixHeight) {
		return Level{}, fmt.Errorf("matrixWidth and matrixHeight must be positive with representable pixel dimensions and tile count")
	}
	if !finite(m.CellSize) || m.CellSize <= 0 {
		return Level{}, fmt.Errorf("cellSize must be finite and positive")
	}
	// OGC standard pixel size is 0.28 mm. Allow one part per million
	// relative error for scale denominators rounded on export.
	scale := m.CellSize * metresPerUnit / 0.00028
	if !finite(scale) || !finite(m.ScaleDenominator) || m.ScaleDenominator <= 0 || math.Abs(m.ScaleDenominator-scale) > scale*1e-6 {
		return Level{}, fmt.Errorf("scaleDenominator must equal cellSize in metres / 0.00028 within one part per million")
	}
	x, y := m.PointOfOrigin[0], m.PointOfOrigin[1]
	span := m.CellSize * 256
	b := [4]float64{x, y - float64(m.MatrixHeight)*span, x + float64(m.MatrixWidth)*span, y}
	if !validBounds(b) || x+m.CellSize == x || y-m.CellSize == y || b[2]-m.CellSize == b[2] || b[1]+m.CellSize == b[1] {
		return Level{}, fmt.Errorf("cellSize and pointOfOrigin cannot represent finite, distinct pixel coordinates")
	}
	return Level{Zoom: z, Columns: m.MatrixWidth, Rows: m.MatrixHeight, CellSize: m.CellSize, Scale: m.ScaleDenominator, Bounds: b, spanX: span, spanY: span}, nil
}

func (l Level) x(i int) float64 { return l.Bounds[0] + float64(i)*l.spanX }
func (l Level) y(i int) float64 { return l.Bounds[3] - float64(i)*l.spanY }

func (l Level) TileBounds(col, row int) ([4]float64, error) {
	if col < 0 || row < 0 || col >= l.Columns || row >= l.Rows {
		return [4]float64{}, fmt.Errorf("tile (%d,%d) outside level %d", col, row, l.Zoom)
	}
	return [4]float64{l.x(col), l.y(row + 1), l.x(col + 1), l.y(row)}, nil
}

// Window uses inclusive tile indices. A rectangle touching a tile only at
// its edge excludes that tile. Searching actual grid lines avoids the loss
// of precision in subtracting a distant origin from nextafter(edge).
type Window struct{ Zoom, MinCol, MinRow, MaxCol, MaxRow int }

func (w Window) Count() int64 { return int64(w.MaxCol-w.MinCol+1) * int64(w.MaxRow-w.MinRow+1) }

func (l Level) Intersect(b [4]float64) (Window, bool) {
	if !validBounds(b) {
		return Window{}, false
	}
	w := Window{Zoom: l.Zoom,
		MinCol: sort.Search(l.Columns, func(i int) bool { return l.x(i+1) > b[0] }),
		MaxCol: sort.Search(l.Columns, func(i int) bool { return l.x(i) >= b[2] }) - 1,
		MinRow: sort.Search(l.Rows, func(i int) bool { return l.y(i+1) < b[3] }),
		MaxRow: sort.Search(l.Rows, func(i int) bool { return l.y(i) <= b[1] }) - 1,
	}
	return w, w.MinCol <= w.MaxCol && w.MinRow <= w.MaxRow
}

// Plan counts work before callers allocate chunks. A zero limit permits
// all representable totals. Sparse ranges require both endpoints to exist.
func (g *Grid) Plan(first, last int, b [4]float64, limit int64) ([]Window, int64, error) {
	if first > last || limit < 0 || !validBounds(b) {
		return nil, 0, fmt.Errorf("invalid zoom range, bounds or tile limit")
	}
	for _, z := range []int{first, last} {
		if _, ok := g.byZoom[z]; !ok {
			return nil, 0, fmt.Errorf("tile matrix %d does not exist", z)
		}
	}
	b = [4]float64{max(g.bounds[0], b[0]), max(g.bounds[1], b[1]), min(g.bounds[2], b[2]), min(g.bounds[3], b[3])}
	if !validBounds(b) {
		return nil, 0, nil
	}
	var windows []Window
	var total int64
	for _, z := range g.levels {
		if z < first || z > last {
			continue
		}
		w, ok := g.byZoom[z].Intersect(b)
		if !ok {
			continue
		}
		n := w.Count()
		if n > math.MaxInt64-total {
			return nil, 0, fmt.Errorf("tile count overflows int64")
		}
		total += n
		if limit > 0 && total > limit {
			return nil, 0, fmt.Errorf("tile count exceeds limit %d", limit)
		}
		windows = append(windows, w)
	}
	return windows, total, nil
}
