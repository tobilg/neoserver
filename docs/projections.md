# Projections and regional tile grids

A layer stored in longitude and latitude can serve surveys in EPSG:7791 while web maps keep using Web Mercator. For a single layer, edit **Target projection (optional)** and save. For several layers, set a workspace preference. Add a tile matrix set only if clients need tiles on a specific grid.

Existing publications keep their protocol defaults until you opt in. A projection change never rewrites source data.

| Decision | Where to configure it | What changes |
|---|---|---|
| Which coordinates are stored? | Source CRS metadata, native SRID or SQL view declaration | How neoserver interprets existing numbers. Correct this only when the declaration is wrong. |
| Which coordinates should be stored after import? | Import conversion (`target_srid`) | The imported data itself. Check the source CRS before converting. |
| Which projections may clients request? | Workspace projections, resource exceptions and protocol settings | Verified additional choices, subject to each service's rules. |
| Which projection should clients get by default? | Workspace preferred read projection or publication `target_crs` | Defaults for operations that allow a choice, including WFS GML. |
| Where are tiles cut? | Global tile matrix set and workspace OGC API Tiles settings | CRS, origin, resolution, tile sizes and matrix identifiers shared with WMTS and the cache. |
| May clients submit edited coordinates in another CRS? | Additional write projections on a physical PostGIS layer | Explicitly admitted WFS transaction inputs. Authorization and transaction settings still apply. |

## Publish a regional layer

1. Publish a source containing northern Italian features. Check the native CRS and extent in discovery. For a point stored as longitude 9°, latitude 45°, leave its storage CRS at EPSG:4326.
2. As workspace admin, open **Settings › Workspace projections**. Search for `7791` under **Preferred read projection**. To offer it only on request, add it to the additional read list instead. Search uses the local catalog and includes area and units. A match still needs verification on the source.
3. Choose **Review projections**. Inspect **Resources and exceptions** for inherited choices, publication targets and failed operations. Limit the additions on resources outside the area. Choose **Save projections**. Review checks have no effect on serving traffic until saved.
4. To change just one publication, open **Layers**, edit it, select **Target projection (optional)** and save. This also works when the workspace has no preference. Choose **Inherit** to remove the override. Coverages also accept a target. Raw WCS downloads still default to the source grid.
5. Check the collection metadata and WFS capabilities as the intended reader. The console’s curl, Python and JavaScript download examples include a verified target. MapLibre keeps its longitude/latitude default. Download a known point and check the values. The test point above should be near easting 500000 m, northing 4982950.4 m in EPSG:7791. For France, try EPSG:2154 with a point at longitude 3°, latitude 46.5° (700000 m, 6600000 m).

For an operation that permits a default, the order is an explicit supported request, a publication target, an eligible workspace preference, then the service's existing default. An unavailable inherited preference is skipped for that resource. If a promised publication target becomes unavailable, a request depending on it can fail. Check the review and request an explicit advertised alternative while fixing the source or clearing the target.

### Service behavior

| Service | How to use it |
|---|---|
| OGC API Features | Inspect collection `crs` and `storageCrs`. GeoJSON defaults to CRS84. Use `crs` for output, `bbox-crs` for bounding boxes and `filter-crs` for spatial filter literals. Check `Content-Crs` on projected responses. Only use projected JSON with clients that understand its CRS. |
| WFS 2.0 | Check each type's `DefaultCRS` and `OtherCRS`. Use `SRSNAME` to choose output. For types with an effective presentation target, `application/geo+json` defaults to CRS84. Use a common explicit CRS for a combined JSON collection. Input filters retain their own coordinate conventions. |
| WFS transactions | Read preferences never grant additional write inputs. Set `additional_write_crs` only for individual editable PostGIS tables and provide the input geometry's CRS explicitly. Verify a round trip before enabling a new input in production. Views remain read-only. |
| WMS 1.3.0 | Specify `CRS` and a matching `BBOX` for maps and feature info. Use the advertised axes. EPSG:4326 is latitude then longitude, CRS:84 longitude then latitude, EPSG:7791 easting then northing. Use a common projection for all layers in a group. MapML retains its limited CRS choices. |
| WCS 2.0.1 and 2.1 | Enable the [CRS extension](wcs.md#workspace-capabilities). Configure `allowed_subsetting_crs` and `allowed_output_crs` separately. Each coverage verifies these operations independently of vector read preferences. Use `SUBSETTINGCRS` for input and `OUTPUTCRS` for the output grid. Validate georeferencing and pixel values in the downloaded file. |
| OGC API Tiles and WMTS | The selected tile matrix set determines the output. Read each resource's tilesets or WMTS links for availability. A grid can be available for a regional portion of a larger dataset even when a whole-layer download in that CRS is unsuitable. |
| STAC | Keep search and geographic footprints in longitude/latitude. Projection metadata describes native data. A read target does not relocate an item. Check dateline-spanning footprints and exclude unsupported polar footprints. |

With the relevant services enabled, these example paths use the point layer `points7791` and a raster `terrain` in the workspace `demo`. Prefix each path with `/workspaces/demo/` under your server base URL.

```text
ogc/collections/points7791/items?crs=EPSG:7791&bbox-crs=EPSG:7791&bbox=464000,4972000,528000,5036000
wfs?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=points7791&SRSNAME=EPSG:7791
wms?SERVICE=WMS&VERSION=1.3.0&REQUEST=GetMap&LAYERS=points7791&STYLES=&CRS=EPSG:7791&BBOX=464000,4972000,528000,5036000&WIDTH=256&HEIGHT=256&FORMAT=image/png
wcs?SERVICE=WCS&VERSION=2.1.0&REQUEST=GetCoverage&COVERAGEID=terrain&FORMAT=image/tiff&OUTPUTCRS=EPSG:7791
```

## Configure through the management API

Use an authorized token and a workspace you administer. The example uses curl and jq. Keep existing overrides when replacing workspace settings.

```bash
API=http://localhost:9000/api/v1
WS=$API/workspaces/demo
AUTH="Authorization: Bearer $TOKEN"
JSON="Content-Type: application/json"
curl -fsS -H "$AUTH" "$WS/projections?q=7791"
curl -fsS -H "$AUTH" "$WS/settings/projections" |
  jq '{revision,additional_read_crs,resource_overrides,preferred_read_crs:"EPSG:7791"}' > proposed.json
curl -fsS -H "$AUTH" -H "$JSON" --data-binary @proposed.json "$WS/settings/projections/validate"
```

Review `resources[].plan`, `previous` and `issues`. The `blocking_issues` count covers all pages. Resolve those errors before saving. Read all pages using `offset` and `limit` (default 200, maximum 1000). For more than 100 resources or `Prefer: respond-async`, HTTP 202 includes an ID. Poll `GET $WS/settings/projections/validations/{id}` as the same principal until HTTP 200, or cancel with DELETE. Validation has a two-minute deadline. Completed results expire after five minutes and do not survive restart. Honor `Retry-After` on a busy server.

After review, apply the same proposal. The server verifies it again. A 409 means the catalog changed, so fetch, merge and review again. A 422 indicates a setting that needs correction.

```bash
curl -fsS -X PUT -H "$AUTH" -H "$JSON" --data-binary @proposed.json "$WS/settings/projections"
```

The workspace PUT replaces the settings. A resource override uses the stable resource `id` returned by the review and a `kind` of `layer`, `coverage` or `group`. For example, to restrict a layer's read additions to EPSG:7791 and explicitly enable that transaction input, include this entry in `resource_overrides` after substituting its real ID.

```json
{
  "kind": "layer",
  "id": "197a5b32-50e6-45a9-a748-973d2863fc79",
  "additional_read_crs": ["EPSG:7791"],
  "additional_write_crs": ["EPSG:7791"]
}
```

Omit the read list on an override to inherit. An empty list excludes all additions. Include any explicit publication target in the permitted list or clear it first. Write inputs have no inherited additions. Lists accept up to 32 entries each. Resource exceptions leave the original service choices and access rules intact.

On layer or coverage creation or update under `$WS/services/{service}/layers` or `coverages`, include `"target_crs":"EPSG:7791"` with the publication fields. On update, omission preserves the target and `"target_crs":null` restores inheritance. Empty strings are rejected. The effective `projection` in the response is computed. Changing these settings does not require the legacy `CrsAllowed` configuration field.

## Add a regional grid

A **tile matrix set** is a layout for tiles. A **datum grid** is a file a transformation engine may need for accuracy. Registering a tile matrix set cannot supply a missing datum file. An EPSG code alone does not determine the tiling scheme.

1. As super admin, open the server tile matrix sets, choose **Define grid** or **Import JSON**, then **Validate grid**. Inspect the footprint, sample tile, affected workspaces and active jobs. Choose **Save grid**.
2. As workspace admin, select the grid in OGC API Tiles settings, retaining any built-ins still needed. Enable map tiles for WMTS and vector tiles for MVT. Enable WMTS separately. Check each published resource's supported combinations.
3. Preview a known tile in the tile inspector. Use a client with the correct CRS definition, origin, matrix identifiers and resolutions. For clients expecting global XYZ or TileJSON, keep WebMercatorQuad available.
4. In **Operate › Caching**, estimate the job, check the selected levels and tile count, then seed. Start with one level and a small area.

For a reproducible example use [Italy7791](../testing/fixtures/projections/Italy7791.json) or [France2154](../testing/fixtures/projections/France2154.json). Both are **synthetic grids** with levels 0 and 2. Obtain the actual matrix definition from the grid provider for production. From the repository root, using the API variables above with a super-admin token, validate the example and create it only if the ID is unused.

```bash
GRID=testing/fixtures/projections/Italy7791.json
curl -fsS -H "$AUTH" -H "$JSON" --data-binary @"$GRID" "$API/tile-matrix-sets/validate"
curl -fsS -X PUT -H "$AUTH" -H "$JSON" --data-binary @"$GRID" "$API/tile-matrix-sets/Italy7791?revision=0"
curl -fsS -H "$AUTH" "$WS/tile-matrix-sets?available=true"
```

Include `Italy7791` in `settings.tile_matrix_sets` when updating [OGC API Tiles settings](ogc-api-tiles.md). The point above lies in row 1, column 1 at level 2. The same 256-pixel image footprint is used in the WMS example.

```text
ogc-tiles/collections/points7791/tiles/Italy7791/2/1/1
ogc-tiles/collections/points7791/map/tiles/Italy7791/2/1/1
wmts/1.0.0/points7791/default/Italy7791/2/1/1.png
```

### Grid limits and updates

- New definitions use a projected east/north CRS in metres, a finite top-left origin, 256 × 256 pixels and positive matrix dimensions. Rows increase southward and columns eastward. Each level has one resolution and a scale denominator equal to cell size in metres divided by 0.00028, within one part per million.
- Matrix IDs are unique decimal strings from `0` to `24`, without leading zeros, within configured server zoom limits. Missing levels are allowed. A shared footprint is inferred when all levels agree. Otherwise provide a `boundingBox` in the same CRS covered by every level.
- Built-in WebMercatorQuad and WorldCRS84Quad are immutable. Legacy definitions can remain readable even when they fall outside the new submission profile. New regional definitions exclude geographic grids, north/east axis order, feet, rotated grids and variable-width rows.
- Before replacing an in-use grid, review the impact and finish or cancel dependent jobs. Supply the returned `revision` and `impact_token` with `confirm_in_use=true` as PUT query parameters. If a workspace, active job or grid definition changes, repeat validation and review the new impact before retrying. Deselect it everywhere before deleting. For a gradual transition, create a second ID and move clients first.
- Send a [job request](tile-cache.md#seed-reseed-and-truncate-jobs) to `POST $WS/tile-cache/jobs/estimate`. Include the returned `grid_digest` and `transform_revision` when submitting the job to guard against a change since review. After a grid or transformation change, re-estimate and replan stale jobs. Older custom-grid jobs without a pinned grid require replanning. Changes to a download default alone do not require reseeding unchanged tiles.

## Source and deployment requirements

For files without a known CRS, declare the actual source SRID before reading coordinates, including when you want ordinary longitude and latitude. In the import editor, check the detected CRS and source extent. To correct conflicting metadata, confirm the override for that layer. API clients must set `confirm_source_override` to `true` on the corresponding import layer when `source_srid` differs from the detected code. Changing the declaration alone leaves the numbers unchanged. Set `target_srid` to convert them during import.

When filtering across nonlinear projections, the server subdivides query boundaries before transforming them into the source CRS. It uses a 1 cm midpoint tolerance and a 16,384-vertex limit per literal. Split very large or discontinuous search areas into smaller queries if the boundary cannot be represented within this limit.


Projection selection accepts active horizontal two-dimensional EPSG definitions available locally, plus OGC:CRS84. Use `EPSG:7791`, `urn:ogc:def:crs:EPSG::7791` or `http://www.opengis.net/def/crs/EPSG/0/7791`. Geographic coordinates must use degrees. Axes must be east/north or north/east, with known units and area of use. Uploaded WKT, PROJ pipelines, vertical or compound CRSs and coordinate-epoch selection are outside this interface.

| Source | Execution and limits |
|---|---|
| PostGIS vector | Database transforms, including SQL view reads. Only physical editable layers qualify for additional transaction inputs. |
| DuckDB and GeoParquet | DuckDB spatial executes vector transforms, including DuckDB SQL views. Declare a missing native SRID correctly. Check GeoParquet metadata before publication. |
| Vector files (`vectorfile`) | Check the file or selected layer’s CRS. DuckDB spatial executes the vector queries. For local GeoJSON, an absent CRS defaults to longitude/latitude. Null, unsupported or oversized legacy CRS declarations need review. Conversion during managed import is separate from publication. |
| PostGIS raster, raster files and raster mosaics | Raster projection uses GDAL. Check footprint, nodata and resampling. Multidimensional sources retain their nonspatial axes. Mosaic granules must satisfy the source's compatibility rules. |
| MBTiles and PMTiles | Immutable archives serve their existing tile layout and bytes. Rebuild an archive externally or publish the underlying source to obtain another projection. |

Validation checks additional combinations using the source engine and reference control points in both directions. Known bounds are checked against the area of use. Without bounds, controls use the interior of the shared area, so verify your actual data separately. Operations must agree with non-ballpark controls within 0.05 m. This threshold measures agreement between engines. It makes no claim about survey accuracy.

### Why the same EPSG pair can differ

DuckDB spatial has its own PROJ database. PostGIS uses the database host's installation. GDAL uses the server's libraries and accessible datum files. Versions, data files and operation selection can change the result. Mounting a grid for GDAL does not automatically make it available to the other engines.

For example, on one installation using DuckDB 1.5.5 spatial and GDAL 3.13.3 with PROJ 9.9.0, a 4326 → 27700 control at longitude −0.1°, latitude 51.5° differed by 1.771 m. A 4326 → 2263 interior control differed by about 0.094 m after unit conversion. Both exceeded the agreement threshold on that installation. These differences are environment-specific. Neoserver reports them and excludes unverified additions. It applies no corrective offsets.

### Troubleshooting and rollback

- **Missing choice or failed verification.** Check the native SRID, actual extent, source connectivity, installed [datum grids](deployment.md#datum-shift-grids) and engine versions. Revalidate after deployment changes. Use a verified alternative if engines disagree. Avoid changing the native SRID to make a check pass.
- **Unexpected coordinates.** Check the response CRS, axis order, units and any explicit input CRS. Compare a known point across services. For rasters, compare pixel centers and check the interpolation method.
- **Empty tile or missing layer.** Verify that the client requested an existing level in row/column order, that the grid covers the data, that all group members qualify and that the caller can see the publication. Inspect workspace projection issues and both server and workspace service switches.
- **Slow setup.** Start with a small set of projections. Review verifies configured combinations and coalesces identical checks within a service. Normal requests use the published decisions. Use bounded [cache jobs](tile-cache.md) and check [server limits](performance.md) before increasing the area or zoom range.
- **Upgrade.** Stop writers and back up the encrypted catalog, key and related state following [deployment and recovery](deployment.md). Schema 29 adds optional publication targets and workspace settings to schema 28. Test a disposable copy before upgrading and check discovery, a known feature and a representative tile.
- **Rollback.** For a settings rollback, cancel dependent jobs, remove grid selections and extra write inputs, clear publication targets and restore the previous workspace settings. For a binary downgrade, restore the compatible pre-upgrade catalog and matching state, rebuilding derived caches as needed. Reconcile external writes and imported files separately.
