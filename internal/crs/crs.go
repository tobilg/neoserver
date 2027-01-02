// Package crs provides unified CRS/SRS parsing utilities for geospatial services.
// It supports multiple CRS formats used in OGC standards (WMS, WFS, OGC API Features).
package crs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// DefaultSRID is the default SRID (WGS84).
const DefaultSRID = 4326

const CRS84URI = "http://www.opengis.net/def/crs/OGC/1.3/CRS84"

// Retain historic EPSG registry versions accepted by WMS clients. The
// authority and code always refer to the installed, local EPSG catalog.
var epsgURN = regexp.MustCompile(`^URN:(?:X-)?OGC:DEF:CRS:EPSG:(?:[0-9]+(?:[.][0-9]+)*)?:([1-9][0-9]{0,8})$`)

// Parse checks identifier syntax. For publication use Resolve, which also
// validates the definition and distinguishes CRS84 from EPSG:4326.
func Parse(value string) (int, error) {
	id, _, err := parseIdentity(value)
	return id, err
}

func parseIdentity(value string) (int, bool, error) {
	if len(value) > 256 {
		return 0, false, fmt.Errorf("CRS identifier too long")
	}
	v := strings.ToUpper(strings.TrimSpace(value))
	switch v {
	case "CRS:84", "CRS84", "OGC:CRS84", "URN:OGC:DEF:CRS:OGC:1.3:CRS84", "URN:OGC:DEF:CRS:OGC::CRS84",
		"HTTP://WWW.OPENGIS.NET/DEF/CRS/OGC/1.3/CRS84", "HTTPS://WWW.OPENGIS.NET/DEF/CRS/OGC/1.3/CRS84":
		return DefaultSRID, true, nil
	}
	for _, prefix := range []string{"EPSG:", "HTTP://WWW.OPENGIS.NET/DEF/CRS/EPSG/0/", "HTTPS://WWW.OPENGIS.NET/DEF/CRS/EPSG/0/"} {
		if code, ok := strings.CutPrefix(v, prefix); ok {
			if len(code) > 0 && len(code) <= 9 && code[0] >= '1' && code[0] <= '9' {
				if id, err := strconv.Atoi(code); err == nil {
					return id, false, nil
				}
			}
			break
		}
	}
	if match := epsgURN.FindStringSubmatch(v); match != nil {
		id, _ := strconv.Atoi(match[1])
		return id, false, nil
	}
	return 0, false, fmt.Errorf("unsupported CRS identifier %q", value)
}

// MustParse extracts the SRID from a CRS string, returning 0 on failure.
// This is useful when error handling is not needed.
func MustParse(crs string) int {
	srid, _ := Parse(crs)
	return srid
}

// ToURN converts an SRID to a URN format CRS string.
// Returns the standard OGC URN format: urn:ogc:def:crs:EPSG::XXXX
func ToURN(srid int) string {
	return fmt.Sprintf("urn:ogc:def:crs:EPSG::%d", srid)
}

// ToEPSG converts an SRID to a simple EPSG format CRS string.
// Returns the format: EPSG:XXXX
func ToEPSG(srid int) string {
	return fmt.Sprintf("EPSG:%d", srid)
}

// ToHTTPURI converts an SRID to an HTTP URI format CRS string.
// Returns the format: http://www.opengis.net/def/crs/EPSG/0/XXXX
func ToHTTPURI(srid int) string {
	return fmt.Sprintf("http://www.opengis.net/def/crs/EPSG/0/%d", srid)
}

// IsLatLonOrder returns true if the given CRS uses lat/lon (northing/easting) axis order.
// EPSG:4326 uses lat/lon order per the OGC standard.
// CRS:84 uses lon/lat order.
func IsLatLonOrder(value string) bool {
	d, err := Resolve(value)
	return err == nil && d.SwapXY
}

// IsCRS84 identifies all recognized longitude-first spellings without a catalog lookup.
func IsCRS84(value string) bool {
	_, xy, _ := parseIdentity(value)
	return xy
}
