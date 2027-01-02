package crs

/*
#cgo pkg-config: gdal
#include <ogr_srs_api.h>
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// PROJVersion identifies the coordinate engine linked to GDAL, which may
// differ from the engine embedded in or installed alongside a database.
func PROJVersion() string {
	var major, minor, patch C.int
	C.OSRGetPROJVersion(&major, &minor, &patch)
	return fmt.Sprintf("%d.%d.%d", major, minor, patch)
}

// ControlPoints transforms small publication-time control sets in traditional
// XY. Strict mode disallows PROJ ballpark fallbacks. Compare against the
// default executor separately since it may choose a different operation.
func ControlPoints(source, target int, points [][2]float64, strict bool) ([][2]float64, error) {
	if len(points) == 0 || len(points) > 64 {
		return nil, fmt.Errorf("expected 1–64 control points")
	}
	for _, id := range []int{source, target} {
		if _, err := resolveEPSG(id); err != nil {
			return nil, err
		}
	}
	out := make([][2]float64, len(points))
	x, y := make([]float64, len(points)), make([]float64, len(points))
	for i, p := range points {
		if !finite(p[0]) || !finite(p[1]) {
			return nil, fmt.Errorf("invalid control point")
		}
		x[i], y[i] = p[0], p[1]
	}
	if source != target {
		refs := [2]C.OGRSpatialReferenceH{}
		for i, id := range []int{source, target} {
			ref := C.OSRNewSpatialReference(nil)
			if ref == nil {
				return nil, fmt.Errorf("cannot allocate spatial reference")
			}
			defer C.OSRDestroySpatialReference(ref)
			C.OSRSetAxisMappingStrategy(ref, C.OAMS_TRADITIONAL_GIS_ORDER)
			if C.OSRImportFromEPSG(ref, C.int(id)) != 0 {
				return nil, fmt.Errorf("cannot load EPSG:%d", id)
			}
			refs[i] = ref
		}
		opts := C.OCTNewCoordinateTransformationOptions()
		if opts == nil {
			return nil, fmt.Errorf("cannot allocate coordinate transformation options")
		}
		defer C.OCTDestroyCoordinateTransformationOptions(opts)
		if strict && C.OCTCoordinateTransformationOptionsSetBallparkAllowed(opts, 0) == 0 {
			return nil, fmt.Errorf("cannot disallow ballpark operation")
		}
		tr := C.OCTNewCoordinateTransformationEx(refs[0], refs[1], opts)
		if tr == nil {
			return nil, fmt.Errorf("no operation EPSG:%d to EPSG:%d, check installed datum grids", source, target)
		}
		defer C.OCTDestroyCoordinateTransformation(tr)
		if C.OCTTransform(tr, C.int(len(x)), (*C.double)(unsafe.Pointer(&x[0])), (*C.double)(unsafe.Pointer(&y[0])), nil) == 0 {
			return nil, fmt.Errorf("control transformation failed from EPSG:%d to EPSG:%d", source, target)
		}
	}
	for i := range x {
		if !finite(x[i]) || !finite(y[i]) {
			return nil, fmt.Errorf("nonfinite control result")
		}
		out[i] = [2]float64{x[i], y[i]}
	}
	return out, nil
}
