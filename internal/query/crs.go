package query

import (
	"strings"

	"github.com/tobilg/neoserver/internal/crs"
)

const (
	CRS84URI = crs.CRS84URI
)

// ParseCRS parses a CRS by reference URI or common shorthands into an SRID.
// We treat CRS84 as EPSG:4326 SRID for transformations, but keep the CRS84 URI for response metadata.
func ParseCRS(v string) (int, error) {
	v = strings.TrimSpace(v)
	// This legacy query entry point also accepts bare SRIDs and trailing slashes.
	if len(v) > 0 && v[0] >= '0' && v[0] <= '9' {
		v = "EPSG:" + v
	}
	if strings.HasPrefix(strings.ToLower(v), "http") {
		v = strings.TrimSuffix(v, "/")
	}
	return crs.Parse(v)
}

func CRSURIFromSRID(srid int) string {
	if srid == 4326 {
		// For GeoJSON axis order expectations, CRS84 is usually the best default.
		return CRS84URI
	}
	return crs.ToHTTPURI(srid)
}
