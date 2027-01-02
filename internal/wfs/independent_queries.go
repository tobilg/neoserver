package wfs

import (
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/http"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/workspace"
)

// Separate XML Query elements are independent requests, unlike a join
// within one Query. They share the request's paging and response budgets.
func (h *workspaceHandler) handleIndependentQueries(w http.ResponseWriter, r *http.Request, ws *workspace.Workspace, root *GetFeatureRequest) {
	if len(root.TypeNames) > 0 || root.StoredQueryID != "" || root.BBox != nil || root.Filter != "" || len(root.PropertyName)+len(root.ResourceID)+len(root.SortBy) > 0 || root.SrsName != "" || root.Count < 0 || root.StartIndex < 0 {
		WriteException(w, ExceptionInvalidParameterValue, "Query", "Specify each selection in its own Query element.")
		return
	}
	type part struct {
		layer   *workspace.Layer
		service *workspace.Service
		info    *datasource.LayerInfo
		req     *GetFeatureRequest
		params  datasource.QueryParams
		matched int
		rows    [][]byte
	}
	parts := make([]part, len(root.queries))
	ctx := r.Context()
	// Resolve visibility for every publication before opening a source.
	for i := range parts {
		layer, svc, err := h.authorizeFeatureQuery(r, ws, &root.queries[i])
		if err != nil {
			WriteExceptionFromError(w, err)
			return
		}
		parts[i] = part{layer: layer, service: svc}
	}
	jsonOutput := isJSONOutput(root.OutputFormat)
	if !isGMLOutput(root.OutputFormat) && !jsonOutput {
		WriteException(w, ExceptionOperationNotSupported, "outputFormat", "Multiple queries require GML or JSON.")
		return
	}
	for i := range parts {
		p := &parts[i]
		info, err := p.layer.FeatureInfo(ctx, p.service.DataSource)
		if err != nil {
			h.writeInternalError(w, "Failed to get layer info", err)
			return
		}
		p.info = info
		child := root.queries[i]
		child.OutputFormat, child.Version, child.ResultType = root.OutputFormat, root.Version, root.ResultType
		p.req, err = resolveRead(&child, p.layer, info.SRID)
		if err != nil {
			WriteExceptionFromError(w, err)
			return
		}
		if jsonOutput && (p.req.SRID != parts[0].req.SRID || (p.req.SrsName == crs84URN) != (parts[0].req.SrsName == crs84URN)) {
			WriteException(w, ExceptionInvalidParameterValue, "srsName", "Choose one common CRS for JSON output.")
			return
		}
		p.params, err = h.buildQueryParams(p.req, info, p.req.SRID, p.req.TypeNames[0])
		if err != nil {
			WriteExceptionFromError(w, err)
			return
		}
	}
	remaining, offset, total, returned := root.Count, root.StartIndex, 0, 0
	budget := h.cfg.WFS.MaxOutputBytes
	for i := range parts {
		p := &parts[i]
		count, err := h.countPublication(ctx, ws, p.layer, p.service, p.params, "")
		if err != nil || count < 0 || count > math.MaxInt-total {
			h.writeInternalError(w, "Count failed", err)
			return
		}
		p.matched = count
		total += count
		if root.ResultType == ResultTypeHits || remaining == 0 {
			continue
		}
		if offset >= count {
			offset -= count
			continue
		}
		if h.cfg.WFS.MaxOutputBytes > 0 && budget <= 0 {
			writePageLimit(w)
			return
		}
		p.params.Offset, p.params.Limit = offset, min(remaining, count-offset)
		offset = 0
		rows, _, err := p.layer.QueryFeaturePage(ctx, p.service.DataSource, p.params, budget, p.params.Limit)
		if errors.Is(err, workspace.ErrFeaturePageTooLarge) {
			writePageLimit(w)
			return
		}
		if err != nil {
			h.writeInternalError(w, "Query failed", err)
			return
		}
		for _, row := range rows {
			p.rows = append(p.rows, row)
			budget -= int64(len(row))
		}
		returned += len(rows)
		remaining -= len(rows)
	}
	out := newBufferedResponse()
	out.limit = h.cfg.WFS.MaxOutputBytes
	if jsonOutput && root.ResultType != ResultTypeHits {
		var rows [][]byte
		for _, p := range parts {
			rows = append(rows, p.rows...)
			p.req.jsonCRS(out)
		}
		WriteGeoJSONFeatureCollection(out, rows, total)
	} else {
		out.Header().Set("Content-Type", "application/gml+xml; version=3.2; charset=utf-8")
		fmt.Fprintf(out, `%s<wfs:FeatureCollection xmlns:wfs="%s" timeStamp="%s" numberMatched="%d" numberReturned="%d">`, xml.Header, NSWfs, nowISO8601(), total, returned)
		for _, p := range parts {
			if root.ResultType == ResultTypeHits {
				break
			}
			inner := newBufferedResponse()
			inner.limit = out.limit
			name := publishedFeatureTypeName(p.layer.PublicID, h.cfg.WFS.AppNamespacePrefix)
			p.req.Count, p.req.StartIndex = p.params.Limit, p.params.Offset
			WriteGMLFeatureCollectionMatched(inner, p.info, p.rows, fmt.Sprint(p.matched), p.params.Offset, p.params.Limit, h.cfg.WFS.AppNamespace, h.cfg.WFS.AppNamespacePrefix, p.req.SRID, h.workspaceBaseURL(r, ws.Name), name, p.req)
			if inner.overflow {
				writePageLimit(w)
				return
			}
			if inner.statusCode() != http.StatusOK {
				copyResponse(w, inner.header, inner.statusCode(), inner.body.Bytes())
				return
			}
			fmt.Fprintf(out, "<wfs:member>%s</wfs:member>", inner.body.Bytes()[len(xml.Header):])
			if out.overflow {
				writePageLimit(w)
				return
			}
		}
		fmt.Fprint(out, "</wfs:FeatureCollection>")
	}
	if out.overflow {
		writePageLimit(w)
		return
	}
	copyResponse(w, out.header, out.statusCode(), out.body.Bytes())
}
