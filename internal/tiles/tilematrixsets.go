package tiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/tilegrid"
	"github.com/tobilg/neoserver/internal/workspace"
)

// TileMatrixSetID constants for supported tile matrix sets.
const (
	TMSWebMercatorQuad = "WebMercatorQuad"
	TMSWorldCRS84Quad  = "WorldCRS84Quad"
)

var customTileMatrixSets = struct {
	sync.RWMutex
	items map[string]*TileMatrixSetDefinition
}{items: make(map[string]*TileMatrixSetDefinition)}

// ReplaceCustomTileMatrixSets atomically replaces the process-wide custom grid
// registry. Definitions are cloned so management requests cannot mutate grids
// currently used by renderers.
func ReplaceCustomTileMatrixSets(definitions []*TileMatrixSetDefinition) error {
	publish, err := PrepareCustomTileMatrixSets(definitions)
	if err != nil {
		return err
	}
	publish()
	return nil
}

// PrepareCustomTileMatrixSets validates and clones the complete registry.
// Publication performs only the atomic swap, so it cannot fail after commit.
func PrepareCustomTileMatrixSets(definitions []*TileMatrixSetDefinition) (publish func(), err error) {
	next := make(map[string]*TileMatrixSetDefinition, len(definitions))
	for _, definition := range definitions {
		if definition == nil {
			return nil, fmt.Errorf("tile matrix set is required")
		}
		if next[definition.ID] != nil {
			return nil, fmt.Errorf("duplicate tile matrix set %q", definition.ID)
		}
		if definition.ID == TMSWebMercatorQuad || definition.ID == TMSWorldCRS84Quad {
			return nil, fmt.Errorf("built-in tile matrix set %q cannot be replaced", definition.ID)
		}
		candidate := *definition
		if err := NormalizeTileMatrixSet(&candidate); err != nil {
			// Existing custom grids used a less restrictive profile. Keep them
			// readable but never guess a safe extent for a maintenance job.
			if validateLegacy(definition) != nil {
				return nil, fmt.Errorf("tile matrix set %q: %w", definition.ID, err)
			}
			candidate = *cloneTileMatrixSet(definition)
			candidate.srid = crs.MustParse(candidate.CRS)
			candidate.grid = nil
			if err := setTileMatrixSetCacheDigest(&candidate); err != nil {
				return nil, fmt.Errorf("digest tile matrix set %q: %w", candidate.ID, err)
			}
		}
		next[candidate.ID] = &candidate
	}
	return func() {
		customTileMatrixSets.Lock()
		customTileMatrixSets.items = next
		customTileMatrixSets.Unlock()
	}, nil
}

func setTileMatrixSetCacheDigest(definition *TileMatrixSetDefinition) error {
	canonical, err := json.Marshal(definition)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(canonical)
	definition.cacheDigest = hex.EncodeToString(digest[:])
	return nil
}

func cloneTileMatrixSet(definition *TileMatrixSetDefinition) *TileMatrixSetDefinition {
	copy := *definition
	copy.OrderedAxes = append([]string(nil), definition.OrderedAxes...)
	copy.TileMatrices = append([]TileMatrix(nil), definition.TileMatrices...)
	for i := range copy.TileMatrices {
		copy.TileMatrices[i].PointOfOrigin = append([]float64(nil), copy.TileMatrices[i].PointOfOrigin...)
	}
	if definition.BoundingBox != nil {
		bbox := *definition.BoundingBox
		bbox.LowerCorner = append([]float64(nil), bbox.LowerCorner...)
		bbox.UpperCorner = append([]float64(nil), bbox.UpperCorner...)
		copy.BoundingBox = &bbox
	}
	return &copy
}

func validateLegacy(definition *TileMatrixSetDefinition) error {
	if definition == nil || strings.TrimSpace(definition.ID) == "" {
		return errorsNew("tile matrix set id is required")
	}
	if definition.CRS != CRS3857URI && definition.CRS != CRS4326URI {
		return fmt.Errorf("unsupported tile matrix set CRS %q", definition.CRS)
	}
	if len(definition.TileMatrices) == 0 || len(definition.TileMatrices) > 64 {
		return errorsNew("tile matrix set must contain between 1 and 64 matrices")
	}
	seen := make(map[string]bool, len(definition.TileMatrices))
	for _, matrix := range definition.TileMatrices {
		if strings.TrimSpace(matrix.ID) == "" || seen[matrix.ID] {
			return errorsNew("tile matrix ids must be non-empty and unique")
		}
		zoom, err := strconv.Atoi(matrix.ID)
		if err != nil || zoom < 0 || strconv.Itoa(zoom) != matrix.ID {
			return fmt.Errorf("tile matrix id %q must be a canonical non-negative integer", matrix.ID)
		}
		seen[matrix.ID] = true
		if matrix.CellSize <= 0 || math.IsNaN(matrix.CellSize) || math.IsInf(matrix.CellSize, 0) ||
			matrix.ScaleDenominator <= 0 || matrix.TileWidth <= 0 || matrix.TileHeight <= 0 ||
			matrix.MatrixWidth <= 0 || matrix.MatrixHeight <= 0 || len(matrix.PointOfOrigin) != 2 {
			return fmt.Errorf("invalid tile matrix %q", matrix.ID)
		}
		if matrix.CornerOfOrigin != "" && matrix.CornerOfOrigin != "topLeft" {
			return fmt.Errorf("tile matrix %q must use topLeft origin", matrix.ID)
		}
	}
	return nil
}

func errorsNew(message string) error { return fmt.Errorf("%s", message) }

// CRS URIs
const (
	CRS3857URI = "http://www.opengis.net/def/crs/EPSG/0/3857"
	CRS4326URI = "http://www.opengis.net/def/crs/OGC/1.3/CRS84"
)

// TileMatrixSet URIs
const (
	TMSWebMercatorQuadURI = "http://www.opengis.net/def/tilematrixset/OGC/1.0/WebMercatorQuad"
	TMSWorldCRS84QuadURI  = "http://www.opengis.net/def/tilematrixset/OGC/1.0/WorldCRS84Quad"
)

// Constants for WebMercatorQuad
const (
	WebMercatorOriginX     = -20037508.3427892
	WebMercatorOriginY     = 20037508.3427892
	WebMercatorExtent      = 20037508.3427892 * 2
	WebMercatorTileSize    = 256
	WebMercatorScaleDenom0 = 559082264.028717
	WebMercatorCellSize0   = 156543.033928041
)

// Constants for WorldCRS84Quad
const (
	CRS84OriginX     = -180.0
	CRS84OriginY     = 90.0
	CRS84TileSize    = 256
	CRS84ScaleDenom0 = 279541132.014358
	CRS84CellSize0   = 0.703125
)

// NormalizeTileMatrixSet validates a newly submitted definition and writes
// canonical values only after the entire grid compiles successfully.
func NormalizeTileMatrixSet(def *TileMatrixSetDefinition) error {
	if def == nil {
		return fmt.Errorf("tile matrix set is required")
	}
	if def.ID == TMSWebMercatorQuad || def.ID == TMSWorldCRS84Quad {
		return fmt.Errorf("built-in tile matrix sets are immutable")
	}
	d := cloneTileMatrixSet(def)
	desc, err := crs.Resolve(d.CRS)
	if err != nil {
		return fmt.Errorf("crs: %w", err)
	}
	if desc.SwapXY || desc.Geographic || desc.MetresPerUnit != 1 {
		return fmt.Errorf("crs must be a projected east/north CRS in metres")
	}
	d.CRS, d.srid = desc.URI, desc.SRID
	if len(d.OrderedAxes) != 0 && !slices.Equal(d.OrderedAxes, []string{"E", "N"}) && !slices.Equal(d.OrderedAxes, []string{"X", "Y"}) && !slices.Equal(d.OrderedAxes, []string{"Easting", "Northing"}) {
		return fmt.Errorf("orderedAxes must be east then north")
	}
	d.OrderedAxes = []string{"E", "N"}
	var bounds *[4]float64
	if box := d.BoundingBox; box != nil {
		if len(box.LowerCorner) != 2 || len(box.UpperCorner) != 2 {
			return fmt.Errorf("boundingBox requires two coordinates per corner")
		}
		if box.CRS != "" {
			other, err := crs.Resolve(box.CRS)
			if err != nil || other.URI != d.CRS {
				return fmt.Errorf("boundingBox.crs must match crs")
			}
		}
		bounds = &[4]float64{box.LowerCorner[0], box.LowerCorner[1], box.UpperCorner[0], box.UpperCorner[1]}
	}
	d.grid, err = tilegrid.Compile(d.ID, d.TileMatrices, bounds, tilegrid.MaxZoom)
	if err != nil {
		return err
	}
	b := d.grid.Bounds()
	d.BoundingBox = &BoundingBox{CRS: d.CRS, LowerCorner: b[:2:2], UpperCorner: b[2:]}
	for i := range d.TileMatrices {
		d.TileMatrices[i].CornerOfOrigin = "topLeft"
	}
	slices.SortFunc(d.TileMatrices, func(a, b TileMatrix) int {
		x, _ := strconv.Atoi(a.ID)
		y, _ := strconv.Atoi(b.ID)
		return x - y
	})
	if err := setTileMatrixSetCacheDigest(d); err != nil {
		return err
	}
	*def = *d
	return nil
}

func ValidateTileMatrixSetDefinition(def *TileMatrixSetDefinition) error {
	if def == nil {
		return fmt.Errorf("tile matrix set is required")
	}
	copy := *def
	return NormalizeTileMatrixSet(&copy)
}

var builtins = map[string]*TileMatrixSetDefinition{
	TMSWebMercatorQuad: compileBuiltin(getWebMercatorQuad(), 3857),
	TMSWorldCRS84Quad:  compileBuiltin(getWorldCRS84Quad(), 4326),
}

func compileBuiltin(d *TileMatrixSetDefinition, srid int) *TileMatrixSetDefinition {
	d.srid = srid
	if err := setTileMatrixSetCacheDigest(d); err != nil {
		panic(err)
	}
	var err error
	if srid == 3857 {
		// Retain the published JSON and digest, but use the exact same world
		// span as webMercatorTileBBox for half-open seed planning.
		matrices := slices.Clone(d.TileMatrices)
		for i := range matrices {
			matrices[i].CellSize = WebMercatorExtent / float64(matrices[i].MatrixWidth) / 256
		}
		d.grid, err = tilegrid.Compile(d.ID, matrices, nil, 24)
	} else {
		d.grid, err = tilegrid.CompileCRS84(d.ID, d.TileMatrices, nil, 24)
	}
	if err != nil {
		panic(err)
	}
	return d
}

// lookupDefinition returns a shared immutable snapshot. Only expose copies
// of the wire object outside this package.
func lookupDefinition(id string) (*TileMatrixSetDefinition, error) {
	if d := builtins[id]; d != nil {
		return d, nil
	}
	customTileMatrixSets.RLock()
	d := customTileMatrixSets.items[id]
	customTileMatrixSets.RUnlock()
	if d == nil {
		return nil, fmt.Errorf("unknown tile matrix set: %s", id)
	}
	return d, nil
}

func GetTileMatrixSetDefinition(id string) (*TileMatrixSetDefinition, error) {
	d, err := lookupDefinition(id)
	if err != nil {
		return nil, err
	}
	return cloneTileMatrixSet(d), nil
}

// GetTileGrid pins geometry, CRS and digest to one registry generation.
func GetTileGrid(id string) (*tilegrid.Grid, int, string, error) {
	d, err := lookupDefinition(id)
	if err != nil {
		return nil, 0, "", err
	}
	if d.grid == nil {
		return nil, 0, "", fmt.Errorf("legacy tile matrix set %q cannot be seeded safely; validate and save a replacement grid", id)
	}
	return d.grid, d.srid, d.cacheDigest, nil
}

// GetSupportedTileMatrixSets returns all supported tile matrix sets.
func GetSupportedTileMatrixSets() []TileMatrixSetItem {
	items := []TileMatrixSetItem{
		{
			ID:    TMSWebMercatorQuad,
			Title: "Google Maps Compatible for the World",
			URI:   TMSWebMercatorQuadURI,
			CRS:   CRS3857URI,
		},
		{
			ID:    TMSWorldCRS84Quad,
			Title: "CRS84 for the World",
			URI:   TMSWorldCRS84QuadURI,
			CRS:   CRS4326URI,
		},
	}
	customTileMatrixSets.RLock()
	for _, definition := range customTileMatrixSets.items {
		items = append(items, TileMatrixSetItem{ID: definition.ID, Title: definition.Title, URI: definition.URI, CRS: definition.CRS})
	}
	customTileMatrixSets.RUnlock()
	sort.Slice(items[2:], func(i, j int) bool { return items[i+2].ID < items[j+2].ID })
	return items
}

// getWebMercatorQuad returns the WebMercatorQuad tile matrix set definition.
func getWebMercatorQuad() *TileMatrixSetDefinition {
	matrices := make([]TileMatrix, 25) // Zoom levels 0-24

	for z := 0; z <= 24; z++ {
		scale := 1 << z // 2^z
		matrices[z] = TileMatrix{
			ID:               fmt.Sprintf("%d", z),
			ScaleDenominator: WebMercatorScaleDenom0 / float64(scale),
			CellSize:         WebMercatorCellSize0 / float64(scale),
			CornerOfOrigin:   "topLeft",
			PointOfOrigin:    []float64{WebMercatorOriginX, WebMercatorOriginY},
			TileWidth:        WebMercatorTileSize,
			TileHeight:       WebMercatorTileSize,
			MatrixWidth:      scale,
			MatrixHeight:     scale,
		}
	}

	return &TileMatrixSetDefinition{
		ID:                TMSWebMercatorQuad,
		Title:             "Google Maps Compatible for the World",
		Description:       "The widely used 'Web Mercator' tile matrix set, compatible with Google Maps, Bing Maps, OpenStreetMap, and many other services.",
		URI:               TMSWebMercatorQuadURI,
		CRS:               CRS3857URI,
		OrderedAxes:       []string{"X", "Y"},
		WellKnownScaleSet: "http://www.opengis.net/def/wkss/OGC/1.0/GoogleMapsCompatible",
		BoundingBox: &BoundingBox{
			CRS:         CRS3857URI,
			LowerCorner: []float64{-20037508.3427892, -20037508.3427892},
			UpperCorner: []float64{20037508.3427892, 20037508.3427892},
		},
		TileMatrices: matrices,
	}
}

// getWorldCRS84Quad returns the WorldCRS84Quad tile matrix set definition.
func getWorldCRS84Quad() *TileMatrixSetDefinition {
	matrices := make([]TileMatrix, 25) // Zoom levels 0-24

	for z := 0; z <= 24; z++ {
		scale := 1 << z    // 2^z
		width := scale * 2 // 2 tiles wide at zoom 0
		height := scale

		matrices[z] = TileMatrix{
			ID:               fmt.Sprintf("%d", z),
			ScaleDenominator: CRS84ScaleDenom0 / float64(scale),
			CellSize:         CRS84CellSize0 / float64(scale),
			CornerOfOrigin:   "topLeft",
			PointOfOrigin:    []float64{CRS84OriginX, CRS84OriginY},
			TileWidth:        CRS84TileSize,
			TileHeight:       CRS84TileSize,
			MatrixWidth:      width,
			MatrixHeight:     height,
		}
	}

	return &TileMatrixSetDefinition{
		ID:                TMSWorldCRS84Quad,
		Title:             "CRS84 for the World",
		Description:       "The tile matrix set for the World using CRS84 (WGS84 geographic coordinate system with longitude/latitude axes).",
		URI:               TMSWorldCRS84QuadURI,
		CRS:               CRS4326URI,
		OrderedAxes:       []string{"Lon", "Lat"},
		WellKnownScaleSet: "http://www.opengis.net/def/wkss/OGC/1.0/GoogleCRS84Quad",
		BoundingBox: &BoundingBox{
			CRS:         CRS4326URI,
			LowerCorner: []float64{-180, -90},
			UpperCorner: []float64{180, 90},
		},
		TileMatrices: matrices,
	}
}

// TileBounds holds the bounding box coordinates for a tile.
type TileBounds struct {
	MinX float64
	MinY float64
	MaxX float64
	MaxY float64
}

// GridSnapshot keeps validation, rendering and cache keys on one immutable
// registry generation even if the global definition changes during a read.
type GridSnapshot struct{ definition *TileMatrixSetDefinition }

func Snapshot(id string) GridSnapshot {
	d, _ := lookupDefinition(id)
	return GridSnapshot{definition: d}
}

func (g GridSnapshot) resolve(id string) (*TileMatrixSetDefinition, error) {
	if g.definition == nil {
		return lookupDefinition(id)
	}
	if g.definition.ID != id {
		return nil, fmt.Errorf("tile matrix set changed")
	}
	return g.definition, nil
}

func (g GridSnapshot) Digest() string {
	if g.definition == nil {
		return ""
	}
	return g.definition.cacheDigest
}

func (g GridSnapshot) SRID() int {
	if g.definition == nil {
		return 0
	}
	return g.definition.srid
}

func (g GridSnapshot) Allows(r *workspace.PublishedResource) bool {
	if g.definition == nil || r == nil {
		return false
	}
	if r.Archive != nil {
		return g.definition.ID == r.Archive.Metadata.Matrix
	}
	if !r.ProjectionPlan().AllowsGrid(g.SRID()) {
		return false
	}
	return g.definition.ID == TMSWebMercatorQuad || g.definition.ID == TMSWorldCRS84Quad || g.IntersectsResource(r)
}

func (g GridSnapshot) Level(z int) (tilegrid.Level, bool) {
	if g.definition == nil || g.definition.grid == nil {
		return tilegrid.Level{}, false
	}
	return g.definition.grid.Lookup(z)
}

func (g GridSnapshot) Matrix(z int) (TileMatrix, bool) {
	if g.definition != nil {
		if m := matrixForZoom(g.definition, z); m != nil {
			result := *m
			result.PointOfOrigin = slices.Clone(m.PointOfOrigin)
			return result, true
		}
	}
	return TileMatrix{}, false
}

func (g GridSnapshot) Bounds(z, x, y int) (*TileBounds, error) {
	if g.definition == nil {
		return nil, fmt.Errorf("unknown tile matrix set")
	}
	return g.definition.bounds(z, x, y)
}

// TileBBox calculates the bounding box for a tile in the tile matrix set's native CRS.
func TileBBox(tms string, z, x, y int) (*TileBounds, error) {
	return Snapshot(tms).Bounds(z, x, y)
}

func (definition *TileMatrixSetDefinition) bounds(z, x, y int) (*TileBounds, error) {
	tms := definition.ID
	switch tms {
	case TMSWebMercatorQuad:
		return webMercatorTileBBox(z, x, y), nil
	case TMSWorldCRS84Quad:
		return worldCRS84TileBBox(z, x, y), nil
	default:
		if definition.grid != nil {
			level, ok := definition.grid.Lookup(z)
			if !ok {
				return nil, fmt.Errorf("unknown tile matrix %d for %s", z, tms)
			}
			b, err := level.TileBounds(x, y)
			if err != nil {
				return nil, err
			}
			return &TileBounds{b[0], b[1], b[2], b[3]}, nil
		}
		matrix := matrixForZoom(definition, z)
		if matrix == nil {
			return nil, fmt.Errorf("unknown tile matrix %d for %s", z, tms)
		}
		width := float64(matrix.TileWidth) * matrix.CellSize
		height := float64(matrix.TileHeight) * matrix.CellSize
		minX := matrix.PointOfOrigin[0] + float64(x)*width
		maxY := matrix.PointOfOrigin[1] - float64(y)*height
		return &TileBounds{MinX: minX, MinY: maxY - height, MaxX: minX + width, MaxY: maxY}, nil
	}
}

// TileBBoxWGS84 calculates the bounding box for a tile in WGS84 (EPSG:4326).
func TileBBoxWGS84(tms string, z, x, y int) (*TileBounds, error) {
	switch tms {
	case TMSWebMercatorQuad:
		return webMercatorTileBBoxWGS84(z, x, y), nil
	case TMSWorldCRS84Quad:
		return worldCRS84TileBBox(z, x, y), nil // Already in WGS84
	default:
		definition, err := lookupDefinition(tms)
		if err != nil {
			return nil, err
		}
		bounds, err := definition.bounds(z, x, y)
		if err != nil {
			return nil, err
		}
		if definition.srid == 4326 {
			return bounds, nil
		}
		if definition.srid == 3857 {
			return mercatorBoundsToWGS84(bounds), nil
		}
		b, err := crs.TransformBounds([4]float64{bounds.MinX, bounds.MinY, bounds.MaxX, bounds.MaxY}, definition.srid, 4326)
		if err != nil {
			return nil, err
		}
		return &TileBounds{b[0], b[1], b[2], b[3]}, nil
	}
}

func matrixForZoom(definition *TileMatrixSetDefinition, z int) *TileMatrix {
	wanted := strconv.Itoa(z)
	for i := range definition.TileMatrices {
		if definition.TileMatrices[i].ID == wanted {
			return &definition.TileMatrices[i]
		}
	}
	return nil
}

func mercatorBoundsToWGS84(bounds *TileBounds) *TileBounds {
	toLon := func(x float64) float64 { return x / WebMercatorOriginX * -180 }
	toLat := func(y float64) float64 {
		return (2*math.Atan(math.Exp(y/6378137)) - math.Pi/2) * 180 / math.Pi
	}
	return &TileBounds{MinX: toLon(bounds.MinX), MinY: toLat(bounds.MinY), MaxX: toLon(bounds.MaxX), MaxY: toLat(bounds.MaxY)}
}

// webMercatorTileBBox calculates the bounding box for a WebMercatorQuad tile.
func webMercatorTileBBox(z, x, y int) *TileBounds {
	n := float64(int(1) << z)
	tileSize := WebMercatorExtent / n

	minX := WebMercatorOriginX + float64(x)*tileSize
	maxX := minX + tileSize
	maxY := WebMercatorOriginY - float64(y)*tileSize
	minY := maxY - tileSize

	return &TileBounds{
		MinX: minX,
		MinY: minY,
		MaxX: maxX,
		MaxY: maxY,
	}
}

// webMercatorTileBBoxWGS84 calculates the WGS84 bounding box for a WebMercatorQuad tile.
func webMercatorTileBBoxWGS84(z, x, y int) *TileBounds {
	n := float64(int(1) << z)

	// Calculate longitude
	minLon := float64(x)/n*360.0 - 180.0
	maxLon := float64(x+1)/n*360.0 - 180.0

	// Calculate latitude (Web Mercator uses inverted Y)
	minLat := math.Atan(math.Sinh(math.Pi*(1-2*float64(y+1)/n))) * 180.0 / math.Pi
	maxLat := math.Atan(math.Sinh(math.Pi*(1-2*float64(y)/n))) * 180.0 / math.Pi

	return &TileBounds{
		MinX: minLon,
		MinY: minLat,
		MaxX: maxLon,
		MaxY: maxLat,
	}
}

// worldCRS84TileBBox calculates the bounding box for a WorldCRS84Quad tile.
func worldCRS84TileBBox(z, x, y int) *TileBounds {
	scale := 1 << z
	tileWidth := 360.0 / float64(scale*2) // 2 tiles wide at zoom 0
	tileHeight := 180.0 / float64(scale)

	minLon := CRS84OriginX + float64(x)*tileWidth
	maxLon := minLon + tileWidth
	maxLat := CRS84OriginY - float64(y)*tileHeight
	minLat := maxLat - tileHeight

	return &TileBounds{
		MinX: minLon,
		MinY: minLat,
		MaxX: maxLon,
		MaxY: maxLat,
	}
}

// ValidateTileCoords validates that tile coordinates are within valid range.
func ValidateTileCoords(tms string, z, x, y int) error {
	return Snapshot(tms).Validate(z, x, y)
}

func (g GridSnapshot) Validate(z, x, y int) error {
	definition := g.definition
	if definition == nil {
		return fmt.Errorf("unknown tile matrix set")
	}
	tms := definition.ID
	if z < 0 || z > 24 {
		return fmt.Errorf("zoom level %d out of range [0, 24]", z)
	}

	switch tms {
	case TMSWebMercatorQuad:
		max := 1 << z
		if x < 0 || x >= max {
			return fmt.Errorf("x coordinate %d out of range [0, %d)", x, max)
		}
		if y < 0 || y >= max {
			return fmt.Errorf("y coordinate %d out of range [0, %d)", y, max)
		}
	case TMSWorldCRS84Quad:
		maxX := (1 << z) * 2
		maxY := 1 << z
		if x < 0 || x >= maxX {
			return fmt.Errorf("x coordinate %d out of range [0, %d)", x, maxX)
		}
		if y < 0 || y >= maxY {
			return fmt.Errorf("y coordinate %d out of range [0, %d)", y, maxY)
		}
	default:
		matrix := matrixForZoom(definition, z)
		if matrix == nil {
			return fmt.Errorf("tile matrix %d does not exist in %s", z, tms)
		}
		if x < 0 || x >= matrix.MatrixWidth || y < 0 || y >= matrix.MatrixHeight {
			return fmt.Errorf("tile coordinate (%d,%d) is outside matrix %s", x, y, matrix.ID)
		}
	}

	return nil
}

// GetTMSSRID returns the SRID for a tile matrix set.
func GetTMSSRID(tms string) int {
	d, err := lookupDefinition(tms)
	if err != nil {
		return 0
	}
	return d.srid
}
