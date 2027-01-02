// Package projection defines the shared CRS publication contract. It has no
// dependency on native libraries, protocol handlers or the catalog.
package projection

import (
	"context"
	"errors"
	"slices"
)

// Descriptor keeps the wire identity distinct from the numerical transform
// code. CRS84 and EPSG:4326 share an SRID but have different axis order.
type Descriptor struct {
	Code          string     `json:"code"` // EPSG:NNNN or OGC:CRS84
	SRID          int        `json:"srid"`
	URI           string     `json:"uri"`
	Name          string     `json:"name"`
	Unit          string     `json:"unit"`
	Geographic    bool       `json:"geographic"`
	SwapXY        bool       `json:"swap_xy"`
	MetresPerUnit float64    `json:"metres_per_unit"` // projected linear units
	Area          string     `json:"area,omitempty"`
	Bounds        [4]float64 `json:"bounds"` // area of use in CRS84
}

type Override struct {
	Kind               string    `json:"kind"` // layer, coverage or group
	ID                 string    `json:"id"`
	AdditionalReadCRS  *[]string `json:"additional_read_crs,omitempty"` // nil inherits, empty opts out
	AdditionalWriteCRS []string  `json:"additional_write_crs,omitempty"`
}

type Settings struct {
	Revision          int64      `json:"revision"`
	PreferredReadCRS  string     `json:"preferred_read_crs,omitempty"`
	AdditionalReadCRS []string   `json:"additional_read_crs,omitempty"`
	ResourceOverrides []Override `json:"resource_overrides,omitempty"`
}

// Probe is a source-specific check in native XY coordinates. Implementations
// must use the same execution engine as the real transformation.
type Probe struct {
	Source, Target int
	Bounds         [4]float64
	Write          bool
	Coverage       bool // PostGIS raster rendering uses GDAL, unlike vector SQL
}

type Verifier interface {
	VerifyProjection(context.Context, Probe) (fingerprint string, err error)
}

// WCSOperations contains independently verified non-native WCS allowlist entries.
type WCSOperations struct {
	Subsetting, Output []int
}

// Plan is immutable after publication. A nil plan keeps legacy behavior.
// Read and Write are verified additions to the protocol's existing choices.
// Grids holds independently verified tile-only outputs. Failed targets stay
// visible to administrators and must never silently change output defaults.
type Plan struct {
	WCS             *WCSOperations `json:"-"`
	Native          int            `json:"native_srid,omitempty"`
	TargetCode      string         `json:"target_crs,omitempty"`
	Target          int            `json:"target_srid,omitempty"`
	Origin          string         `json:"origin,omitempty"` // layer, coverage, workspace, group
	Read            []int          `json:"read,omitempty"`
	Write           []int          `json:"write,omitempty"`
	Grids           []int          `json:"grids,omitempty"`
	Issues          []Issue        `json:"issues,omitempty"`
	GridFingerprint string         `json:"grid_fingerprint,omitempty"`
	Fingerprint     string         `json:"fingerprint,omitempty"`
}

// HasReadPolicy distinguishes explicit feature read choices from decisions
// made solely for grids, coverage operations or transaction inputs. An added
// output never changes the interpretation of a client's input coordinates.
func (p *Plan) HasReadPolicy() bool {
	if p == nil {
		return false
	}
	if p.TargetCode != "" || p.Target != 0 || len(p.Read) != 0 {
		return true
	}
	for _, issue := range p.Issues {
		if issue.Operation == "read" || issue.Operation == "target" {
			return true
		}
	}
	return false
}

type Issue struct {
	Code      string `json:"code"`
	CRS       string `json:"crs,omitempty"`
	Operation string `json:"operation"`
	Message   string `json:"message"`
}

func (p *Plan) AllowsRead(srid int) bool  { return p != nil && slices.Contains(p.Read, srid) }
func (p *Plan) AllowsWrite(srid int) bool { return p != nil && slices.Contains(p.Write, srid) }
func (p *Plan) AllowsGrid(srid int) bool {
	return srid == 3857 || srid == 4326 || (p != nil && slices.Contains(p.Grids, srid))
}
func (p *Plan) DefaultSRID(fallback int) (int, error) {
	if p != nil && p.TargetCode != "" && p.Target == 0 {
		return 0, ErrUnavailable
	}
	if p == nil || p.Target == 0 {
		return fallback, nil
	}
	if !p.AllowsRead(p.Target) {
		return 0, ErrUnavailable
	}
	return p.Target, nil
}

var ErrUnavailable = errors.New("configured target projection is unavailable")
