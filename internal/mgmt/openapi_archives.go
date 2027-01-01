package mgmt

import "github.com/getkin/kin-openapi/openapi3"

func archiveSchemas(s openapi3.Schemas) {
	str := func() *openapi3.SchemaRef { return &openapi3.SchemaRef{Value: openapi3.NewStringSchema()} }
	integer := func() *openapi3.SchemaRef { return &openapi3.SchemaRef{Value: openapi3.NewIntegerSchema()} }
	boolean := func() *openapi3.SchemaRef { return &openapi3.SchemaRef{Value: openapi3.NewBoolSchema()} }
	strings := func() *openapi3.SchemaRef {
		return &openapi3.SchemaRef{Value: openapi3.NewArraySchema().WithItems(openapi3.NewStringSchema())}
	}
	coords := func() *openapi3.SchemaRef {
		return &openapi3.SchemaRef{Value: openapi3.NewArraySchema().WithItems(openapi3.NewFloat64Schema())}
	}
	s["ArchiveLayer"] = schemaObject(openapi3.Schemas{"id": str(), "description": str(), "minzoom": integer(), "maxzoom": integer(), "fields": {Value: openapi3.NewObjectSchema().WithAdditionalProperties(openapi3.NewStringSchema())}}, "id", "fields")
	s["ArchiveMetadata"] = schemaObject(openapi3.Schemas{"format": str(), "tile_matrix_set": str(), "minzoom": integer(), "maxzoom": integer(), "bounds": coords(), "center": coords(), "vector_layers": schemaArray("ArchiveLayer"), "warnings": strings(), "attribution": str()}, "format", "tile_matrix_set", "minzoom", "maxzoom", "bounds")
	fields := openapi3.Schemas{"public_id": str(), "enabled": boolean(), "public": boolean(), "allowed_roles": strings(), "title": str(), "description": str()}
	s["TileArchiveInput"] = schemaObject(fields, "public_id", "public", "allowed_roles")
	output := openapi3.Schemas{"id": str(), "service_id": str(), "workspace_id": str(), "metadata": schemaRef("ArchiveMetadata"), "generation": integer()}
	for name, f := range fields {
		output[name] = f
	}
	s["TileArchive"] = schemaObject(output, "id", "service_id", "workspace_id", "metadata", "generation", "public_id", "enabled", "public", "allowed_roles", "title", "description")
}

func archivePaths(paths *openapi3.Paths, params PathParams) {
	op := func(id, summary, status, model string, body bool) *openapi3.Operation {
		response := noContentResp()
		if model != "" {
			response = jsonResp(summary, schemaRef(model))
		}
		operation := &openapi3.Operation{Tags: []string{"Tile archives"}, OperationID: id, Summary: summary, Parameters: openapi3.Parameters{params.Workspace, params.Service}, Responses: mkResponses(map[string]*openapi3.ResponseRef{
			status: response, "400": errResp(400, "Invalid archive or input"), "404": errResp(404, "Unknown service or publication"), "409": errResp(409, "Publication conflict"), "503": errResp(503, "Archive unavailable"),
		})}
		if body {
			operation.RequestBody = jsonBody("Publication and audience", schemaRef("TileArchiveInput"))
		}
		return operation
	}
	base := "/workspaces/{workspace}/services/{service}/"
	paths.Set(base+"discover-tiles", &openapi3.PathItem{Post: op("discoverTiles", "Inspect a PMTiles or MBTiles archive", "200", "ArchiveMetadata", false)})
	paths.Set(base+"tile-archive", &openapi3.PathItem{
		Get:    op("getTileArchive", "Read tile publication", "200", "TileArchive", false),
		Post:   op("createTileArchive", "Publish tile archive", "201", "TileArchive", true),
		Put:    op("updateTileArchive", "Replace tile publication settings", "200", "TileArchive", true),
		Delete: op("deleteTileArchive", "Unpublish without deleting the archive", "204", "", false),
	})
	paths.Set(base+"tile-archive/refresh", &openapi3.PathItem{Post: op("refreshTileArchive", "Reopen and validate tile archive", "200", "TileArchive", false)})
}
