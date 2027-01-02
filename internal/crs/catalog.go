package crs

/*
#cgo pkg-config: gdal
#include <ogr_srs_api.h>
static OSRCRSInfo **epsgList(int *n) {
 return OSRGetCRSInfoListFromDatabase("EPSG", NULL, n);
}
*/
import "C"

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/tobilg/neoserver/internal/projection"
)

// Only the installed catalog can populate this cache. Native handles and
// user-supplied strings never survive a lookup.
type catalogEntry struct {
	id         int
	name       string
	descriptor func() (projection.Descriptor, error)
}

// The two built-in grids must not force a full EPSG enumeration on a
// legacy workspace. Share their lazy descriptors with the search index.
func lazyDescriptor(id int) func() (projection.Descriptor, error) {
	return sync.OnceValues(func() (projection.Descriptor, error) { return describe(id) })
}

var (
	wgs84       = lazyDescriptor(4326)
	webMercator = lazyDescriptor(3857)
)

func builtInDescriptor(id int) func() (projection.Descriptor, error) {
	switch id {
	case 4326:
		return wgs84
	case 3857:
		return webMercator
	default:
		return nil
	}
}

var catalog = sync.OnceValues(func() ([]catalogEntry, error) {
	var count C.int
	rows := C.epsgList(&count)
	if rows == nil {
		return nil, errors.New("local EPSG catalog unavailable")
	}
	defer C.OSRDestroyCRSInfoList(rows)
	entries := make([]catalogEntry, 0, count)
	for _, r := range unsafe.Slice(rows, int(count)) {
		if r.bDeprecated != 0 || (r.eType != C.OSR_CRS_TYPE_GEOGRAPHIC_2D && r.eType != C.OSR_CRS_TYPE_PROJECTED) {
			continue
		}
		id, err := strconv.Atoi(C.GoString(r.pszCode))
		if err != nil || id <= 0 {
			continue
		}
		name := strings.ToLower(C.GoString(r.pszName))
		descriptor := builtInDescriptor(id)
		if descriptor == nil {
			descriptor = lazyDescriptor(id)
		}
		entries = append(entries, catalogEntry{id, name, descriptor})
	}
	slices.SortFunc(entries, func(a, b catalogEntry) int { return cmp.Compare(a.id, b.id) })
	if len(entries) == 0 {
		return nil, errors.New("empty local EPSG catalog")
	}
	return entries, nil
})

func describe(id int) (projection.Descriptor, error) {
	var d projection.Descriptor
	ref := C.OSRNewSpatialReference(nil)
	if ref == nil {
		return d, errors.New("cannot allocate spatial reference")
	}
	defer C.OSRDestroySpatialReference(ref)
	if C.OSRImportFromEPSG(ref, C.int(id)) != 0 || C.OSRGetAxesCount(ref) != 2 {
		return d, fmt.Errorf("EPSG:%d requires a horizontal two-dimensional definition", id)
	}
	var first, second C.OGRAxisOrientation
	C.OSRGetAxis(ref, nil, 0, &first)
	C.OSRGetAxis(ref, nil, 1, &second)
	swap := first == C.OAO_North && second == C.OAO_East
	if !swap && !(first == C.OAO_East && second == C.OAO_North) {
		return d, fmt.Errorf("EPSG:%d has unsupported axis directions", id)
	}
	var unit *C.char
	geo := C.OSRIsGeographic(ref) != 0
	var factor float64
	if geo {
		// Traditional XY coordinates and longitude wrapping use degrees.
		if radians := float64(C.OSRGetAngularUnits(ref, &unit)); math.Abs(radians-math.Pi/180) > 1e-14 || !finite(radians) {
			return d, fmt.Errorf("EPSG:%d requires angular units in degrees", id)
		}
		factor = float64(C.OSRGetSemiMajor(ref, nil)) * math.Pi / 180
	} else {
		factor = float64(C.OSRGetLinearUnits(ref, &unit))
	}
	if !finite(factor) || factor <= 0 || unit == nil || C.GoString(unit) == "" || C.GoString(unit) == "unknown" {
		return d, fmt.Errorf("EPSG:%d has unsupported units", id)
	}
	var area *C.char
	var bounds [4]C.double
	if C.OSRGetAreaOfUse(ref, &bounds[0], &bounds[1], &bounds[2], &bounds[3], &area) == 0 {
		return d, fmt.Errorf("EPSG:%d has no known area of use", id)
	}
	d = projection.Descriptor{Code: ToEPSG(id), SRID: id, URI: ToHTTPURI(id), Name: C.GoString(C.OSRGetName(ref)), Geographic: geo, SwapXY: swap, Unit: C.GoString(unit), MetresPerUnit: factor, Area: C.GoString(area)}
	for i, v := range bounds {
		d.Bounds[i] = float64(v)
	}
	return d, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Resolve returns authority metadata, without asserting an operation is
// available. For angular units the scale is measured at the equator.
func Resolve(value string) (projection.Descriptor, error) {
	id, lonFirst, err := parseIdentity(value)
	if err != nil {
		return projection.Descriptor{}, err
	}
	d, err := resolveEPSG(id)
	if err == nil && lonFirst {
		d.Code = "OGC:CRS84"
		d.URI = CRS84URI
		d.Name = "WGS 84 (CRS84)"
		d.SwapXY = false
	}
	return d, err
}

func resolveEPSG(id int) (projection.Descriptor, error) {
	if lookup := builtInDescriptor(id); lookup != nil {
		return lookup()
	}
	entries, err := catalog()
	if err != nil {
		return projection.Descriptor{}, err
	}
	i, found := slices.BinarySearchFunc(entries, id, func(e catalogEntry, id int) int { return cmp.Compare(e.id, id) })
	if !found {
		return projection.Descriptor{}, fmt.Errorf("EPSG:%d is not an active horizontal CRS in the local catalog", id)
	}
	return entries[i].descriptor()
}

// Search returns stable, bounded pages. An identifier is an exact lookup,
// while a name is matched case-insensitively with exact names first.
func Search(q string, offset, limit int) ([]projection.Descriptor, error) {
	if offset < 0 || limit < 1 || len(q) > 256 {
		return nil, errors.New("invalid CRS search parameters")
	}
	limit = min(limit, 20)
	out := make([]projection.Descriptor, 0, limit)
	entries, err := catalog()
	if err != nil {
		return nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if _, err := strconv.ParseUint(q, 10, 32); err == nil {
		q = "EPSG:" + q
	}
	if _, err := Parse(q); err == nil {
		if d, err := Resolve(q); err == nil && offset == 0 {
			out = append(out, d)
		}
		return out, nil
	}
	for _, exact := range []bool{true, false} {
		for _, e := range entries {
			if (q == e.name) != exact || !strings.Contains(e.name, q) {
				continue
			}
			d, err := e.descriptor()
			if err != nil {
				continue
			}
			if offset > 0 {
				offset--
				continue
			}
			out = append(out, d)
			if len(out) == limit {
				return out, nil
			}
		}
	}
	return out, nil
}
