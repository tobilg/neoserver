package mgmt

import "github.com/getkin/kin-openapi/openapi3"

func targetSchema() *openapi3.SchemaRef {
	s := openapi3.NewStringSchema()
	s.Nullable = true
	s.MinLength = 1
	s.Description = "Optional presentation CRS such as EPSG:7791. Omit to keep the current choice on update. Send null to inherit. Stored coordinates do not change."
	return &openapi3.SchemaRef{Value: s}
}

func projectionSchemas(s openapi3.Schemas) {
	str := &openapi3.SchemaRef{Value: openapi3.NewStringSchema()}
	num := &openapi3.SchemaRef{Value: openapi3.NewInt64Schema()}
	flag := &openapi3.SchemaRef{Value: openapi3.NewBoolSchema()}
	strings := &openapi3.SchemaRef{Value: openapi3.NewArraySchema().WithItems(openapi3.NewStringSchema())}
	integers := &openapi3.SchemaRef{Value: openapi3.NewArraySchema().WithItems(openapi3.NewIntegerSchema())}
	bounds := &openapi3.SchemaRef{Value: openapi3.NewArraySchema().WithItems(openapi3.NewFloat64Schema())}
	s["ImportLayerPlan"].Value.Properties["confirm_source_override"] = flag
	s["ProjectionDescriptor"] = schemaObject(openapi3.Schemas{
		"code": str, "srid": num, "uri": str, "name": str, "unit": str, "geographic": flag, "swap_xy": flag, "metres_per_unit": {Value: openapi3.NewFloat64Schema()}, "area": str, "bounds": bounds,
	}, "code", "srid", "uri", "name", "unit", "geographic", "swap_xy", "metres_per_unit", "bounds")
	s["ProjectionSearch"] = schemaObject(openapi3.Schemas{"items": schemaArray("ProjectionDescriptor")}, "items")
	s["ProjectionOverride"] = schemaObject(openapi3.Schemas{"id": str, "kind": {Value: openapi3.NewStringSchema().WithEnum("layer", "coverage", "group")}, "additional_read_crs": strings, "additional_write_crs": strings}, "kind", "id")
	s["ProjectionIssue"] = schemaObject(openapi3.Schemas{"code": str, "crs": str, "operation": str, "message": str}, "code", "operation", "message")
	s["ProjectionPlan"] = schemaObject(openapi3.Schemas{
		"native_srid": num, "target_srid": num, "target_crs": str, "origin": str, "read": integers, "write": integers, "grids": integers, "issues": schemaArray("ProjectionIssue"), "fingerprint": str, "grid_fingerprint": str,
	})
	s["ProjectionResource"] = schemaObject(openapi3.Schemas{"id": str, "kind": str, "public_id": str, "plan": schemaRef("ProjectionPlan"), "previous": schemaRef("ProjectionPlan")}, "id", "kind", "public_id")
	settings := openapi3.Schemas{"revision": num, "preferred_read_crs": str, "additional_read_crs": strings, "resource_overrides": schemaArray("ProjectionOverride")}
	s["ProjectionSettings"] = schemaObject(settings, "revision")
	review := openapi3.Schemas{"blocking_issues": num, "resources": schemaArray("ProjectionResource"), "issues": num, "total": num}
	for k, v := range settings {
		review[k] = v
	}
	s["ProjectionReview"] = schemaObject(review, "revision", "resources", "issues", "total")
	s["ProjectionValidation"] = schemaObject(openapi3.Schemas{"id": str, "status": str, "completed": num, "total": num}, "id", "status")
	s["GridReview"] = schemaObject(openapi3.Schemas{"definition": schemaRef("TileMatrixSetDefinition"), "revision": num, "workspaces": strings, "active_jobs": strings, "impact_token": str, "sample_bounds": bounds}, "definition", "revision", "workspaces", "active_jobs", "sample_bounds")
	s["TileLevelEstimate"] = schemaObject(openapi3.Schemas{"zoom": num, "tiles": num}, "zoom", "tiles")
	s["TileEstimate"] = schemaObject(openapi3.Schemas{"grid_digest": str, "transform_revision": str, "total_tiles": num, "levels": schemaArray("TileLevelEstimate"), "bounds": bounds}, "total_tiles", "levels", "bounds")
	for _, name := range []string{"Layer", "Coverage", "CoverageCreate", "CoverageUpdate", "ImportLayerPlan"} {
		s[name].Value.Properties["target_crs"] = targetSchema()
	}
	for _, name := range []string{"Layer", "Coverage"} {
		s[name].Value.Properties["projection"] = schemaRef("ProjectionPlan")
	}
	for _, key := range []string{"grid_digest", "transform_revision"} {
		s["TileCacheJobRequest"].Value.Properties[key] = str
	}
	s["DiscoveredLayer"].Value.Properties["crs_origin"] = str
}

func projectionPaths(paths *openapi3.Paths, p PathParams) {
	param := func(name string, s *openapi3.Schema) *openapi3.ParameterRef {
		return &openapi3.ParameterRef{Value: &openapi3.Parameter{Name: name, In: "query", Schema: &openapi3.SchemaRef{Value: s}}}
	}
	paged := func() openapi3.Parameters {
		return openapi3.Parameters{p.Workspace, param("offset", openapi3.NewIntegerSchema()), param("limit", openapi3.NewIntegerSchema())}
	}
	op := func(id, summary, input, output string, args openapi3.Parameters) *openapi3.Operation {
		res := map[string]*openapi3.ResponseRef{
			"409": errResp(409, "Catalog changed or a dependency is in use"), "422": errResp(422, "Invalid or unavailable projection, grid or job"), "503": errResp(503, "Busy or unavailable"),
		}
		if output == "" {
			res["204"] = noContentResp()
		} else {
			res["200"] = jsonResp(summary, schemaRef(output))
		}
		if id == "validateProjections" || id == "getProjectionValidation" {
			res["202"] = jsonResp("Validation pending", schemaRef("ProjectionValidation"))
		}
		a := &openapi3.Operation{Tags: []string{"Projections"}, Summary: summary, OperationID: id, Parameters: args, Responses: mkResponses(res)}
		if input != "" {
			a.RequestBody = jsonBody(summary, schemaRef(input))
		}
		return a
	}
	const root = "/workspaces/{workspace}"
	const settings = root + "/settings/projections"
	paths.Set(root+"/projections", &openapi3.PathItem{Get: op("searchProjections", "Search installed horizontal CRSs", "", "ProjectionSearch", append(paged(), param("q", openapi3.NewStringSchema())))})
	paths.Set(settings, &openapi3.PathItem{Get: op("getProjectionSettings", "List projection settings and effective resource plans", "", "ProjectionReview", paged()), Put: op("updateProjectionSettings", "Apply projection settings at the reviewed revision", "ProjectionSettings", "ProjectionReview", paged())})
	paths.Set(settings+"/validate", &openapi3.PathItem{Post: op("validateProjections", "Preview projection changes", "ProjectionSettings", "ProjectionReview", paged())})
	token := &openapi3.ParameterRef{Value: &openapi3.Parameter{Name: "validation", In: "path", Required: true, Schema: &openapi3.SchemaRef{Value: openapi3.NewStringSchema()}}}
	paths.Set(settings+"/validations/{validation}", &openapi3.PathItem{Get: op("getProjectionValidation", "Check a pending projection validation", "", "ProjectionReview", append(paged(), token)), Delete: op("cancelProjectionValidation", "Cancel or dismiss a projection validation", "", "", openapi3.Parameters{p.Workspace, token})})
	paths.Set("/tile-matrix-sets/validate", &openapi3.PathItem{Post: op("validateTileMatrixSet", "Normalize a tile grid and list affected workspaces", "TileMatrixSetDefinition", "GridReview", nil)})
	paths.Set(root+"/tile-cache/jobs/estimate", &openapi3.PathItem{Post: op("estimateTileCacheJob", "Estimate tiles per matrix level", "TileCacheJobRequest", "TileEstimate", openapi3.Parameters{p.Workspace})})

	const services = root + "/services/{service}"
	for _, operation := range []*openapi3.Operation{
		paths.Value(services + "/layers").Post, paths.Value(services + "/layers/{layer}").Put,
		paths.Value(services + "/coverages").Post, paths.Value(services + "/coverages/{coverage}").Put,
		paths.Value(root + "/settings/ogc-tiles").Put,
	} {
		operation.Responses.Set("409", errResp(409, "Publication conflict or stale projection review"))
		operation.Responses.Set("422", errResp(422, "Unsupported target projection or grid"))
	}
	paths.Value(root+"/settings/wcs").Put.Responses.Set("422", errResp(422, "Unknown horizontal CRS"))
	choices := paths.Value(root + "/tile-matrix-sets").Get
	choices.Summary = "List enabled grids or all available workspace choices"
	choices.Parameters = append(choices.Parameters, param("available", openapi3.NewBoolSchema()))
	put := paths.Value("/tile-matrix-sets/{tileMatrixSet}").Put
	put.Parameters = append(put.Parameters, param("revision", openapi3.NewInt64Schema()), param("confirm_in_use", openapi3.NewBoolSchema()), param("impact_token", openapi3.NewStringSchema()))
	put.Responses.Set("409", errResp(409, "Grid in use or stale revision"))
	put.Responses.Set("422", errResp(422, "Invalid grid"))
}
