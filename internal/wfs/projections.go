package wfs

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/workspace"
)

const crs84URN = "urn:ogc:def:crs:OGC:1.3:CRS84"

// These four SRIDs were accepted by GetFeature before configurable CRSs.
var legacyReads = []int{4326, 3857, 32632, 32633}

func supportsRead(plan *projection.Plan, native, srid int) bool {
	return srid == native || slices.Contains(legacyReads, srid) || plan.AllowsRead(srid)
}

func unsupportedRead(locator string) error {
	return &RequestError{Code: ExceptionInvalidParameterValue, Locator: locator, Message: "Unsupported CRS for this feature type."}
}

// resolveRead uses a request copy. Filter and BBOX coordinates retain their
// input conventions when the default output changes.
func resolveRead(req *GetFeatureRequest, layer *workspace.Layer, native int) (*GetFeatureRequest, error) {
	result := *req
	p := layer.Projection
	if native <= 0 {
		return nil, &RequestError{Code: ExceptionOperationProcessingFailed, Locator: "srsName", Message: "Source CRS unavailable for this feature type."}
	}
	if req.plan == nil {
		result.filterSRID = req.SRID
		if result.filterSRID == 0 {
			result.filterSRID = native
		}
	}
	if p.HasReadPolicy() {
		result.plan = p
	}
	if p.HasReadPolicy() && req.BBoxSRID != 0 && !supportsRead(p, native, req.BBoxSRID) {
		return nil, unsupportedRead("bbox")
	}
	if req.SRID != 0 {
		if !supportsRead(p, native, req.SRID) {
			return nil, unsupportedRead("srsName")
		}
		if req.SRID == 4326 {
			if crs.IsCRS84(req.SrsName) {
				result.SrsName = crs84URN
			}
		}
		return &result, nil
	}
	if p != nil && p.TargetCode != "" && strings.EqualFold(req.OutputFormat, "application/geo+json") {
		result.SRID, result.SrsName = 4326, crs84URN
		return &result, nil
	}
	srid, err := p.DefaultSRID(native)
	if err != nil {
		return nil, &RequestError{Code: ExceptionOperationProcessingFailed, Locator: "srsName", Message: "Default projection unavailable. Request an explicit supported CRS."}
	}
	result.SRID = srid
	if p != nil && p.Target != 0 {
		result.SrsName = crs.ToURN(srid)
		if p.TargetCode == "OGC:CRS84" {
			result.SrsName = crs84URN
		}
	}
	return &result, nil
}

func (req *GetFeatureRequest) jsonCRS(w http.ResponseWriter) {
	if req.plan == nil || !isJSONOutput(req.OutputFormat) || req.ResultType == ResultTypeHits {
		return
	}
	uri := crs.ToHTTPURI(req.SRID)
	if req.SrsName == crs84URN {
		uri = crs.CRS84URI
	}
	w.Header().Set("Content-Crs", "<"+uri+">")
}

func isCRS84(requests []*GetFeatureRequest) bool {
	return len(requests) > 0 && requests[0] != nil && requests[0].SrsName == crs84URN
}

// featureTypeCRSs is snapshot-only. A missing promised target must not be
// advertised as a working default, even if explicit legacy reads still work.
func featureTypeCRSs(layer *workspace.Layer, legacy string) (string, []string, error) {
	p := layer.Projection
	if !p.HasReadPolicy() {
		return legacy, []string{crs.ToURN(3857)}, nil
	}
	native := p.Native
	if native <= 0 {
		return "", nil, projection.ErrUnavailable
	}
	srid, err := p.DefaultSRID(native)
	if err != nil {
		return "", nil, err
	}
	primary := crs.ToURN(srid)
	if p.TargetCode == "OGC:CRS84" {
		primary = crs84URN
	}
	var other []string
	add := func(id int) {
		value := crs.ToURN(id)
		if value != primary && !slices.Contains(other, value) {
			other = append(other, value)
		}
	}
	add(native)
	for _, id := range legacyReads {
		add(id)
	}
	for _, id := range p.Read {
		add(id)
	}
	return primary, other, nil
}

func projectionCacheKey(req *GetFeatureRequest) string {
	if req.plan == nil {
		return req.SrsName
	}
	return fmt.Sprintf("%s|%d|%s", req.SrsName, req.SRID, req.plan.Fingerprint)
}
