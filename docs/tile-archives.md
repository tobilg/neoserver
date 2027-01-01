# Publish existing tile archives

Use a tile archive when clients need the same prebuilt map or vector tiles. Register one file per store and publish a single collection from it. The collection ID is independent of the store name and the vector layer names inside the tiles.

| Store type | Locations | Accepted content |
| --- | --- | --- |
| `mbtiles` | Local regular file | Read-only SQLite with MBTiles 1.3-compatible metadata and tiles tables or views, TMS rows and a coordinate index recommended |
| `pmtiles` | Local regular file, HTTPS, S3 | PMTiles v3 with uncompressed or gzip directories, metadata and tiles |

Both readers support WebMercatorQuad and one native format per archive. Choose MVT with declared, unique `vector_layers` IDs or 256 × 256 PNG, JPEG or WebP. MBTiles accepts gzip or raw vector tiles. The server validates a sample on open and checks each requested tile. Missing MBTiles bounds default to the Web Mercator world. The advertised zoom range is the intersection of the archive, server settings and the built-in matrix set (through zoom 24).

Archives work independently of STAC, WMS, WFS, WCS, imports and cache seeding. Archive contents remain external. There is no file download, export, feature query, style rendering, reprojection, layer group or workspace map composition for these collections.

## Publish from the console

1. Place an immutable file under an allowed path, for example `./data/sources/city.pmtiles`. Give the neoserver process read access. For containers, mount the directory read-only and use the path inside the container.
2. Enable [OGC API – Tiles](ogc-api-tiles.md) or [WMTS](wmts.md) globally and for the workspace. In the workspace tile settings enable WebMercatorQuad and the archive's media type under vector or map tiles. WMTS has its own vector opt-in and can run alone.
3. In **Stores**, create a PMTiles or MBTiles store. Test the connection and save it. Choose **Publish tiles**, inspect the format, bounds, zoom and layer names, and enter a unique public ID. Disabled publications also reserve their IDs.
4. Choose an audience and publish. **Selected workspace roles** restricts the entire archive. **Everyone with endpoint access** can include anonymous users. Public access ignores the role list. The endpoint still enforces its authentication settings. Super administrators can read restricted archives.
5. Open **Manage tiles** to edit the publication, inspect changes, refresh or unpublish. Preview uses TileJSON and requires OGC API – Tiles. For WMTS alone, open GetCapabilities in a WMTS client.

**All source layers and attributes in an MVT share the same access policy.** Selecting a layer in Preview only changes the display. Prepare separate archives for different audiences.

## Publish through the management API

Use a workspace administrator token. Include any server base path in `BASE`. The workspace in this example already exists.

~~~bash
BASE=http://localhost:9000
services="$BASE/api/v1/workspaces/demo/services"
auth="Authorization: Bearer $TOKEN"
curl -fsS -H "$auth" -H 'Content-Type: application/json' "$services" \
  -d '{"name":"city-source","type":"pmtiles","connection_info":{"path":"./data/sources/city.pmtiles"},"enabled":true}'
source="$services/city-source"
curl -fsS -H "$auth" -X POST "$source/discover-tiles"
curl -fsS -H "$auth" -H 'Content-Type: application/json' "$source/tile-archive" \
  -d '{"public_id":"city-base","title":"City basemap","enabled":true,"public":false,"allowed_roles":["editor"]}'
curl -fsS -H "$auth" "$source/tile-archive"
~~~

Use `"type":"mbtiles"` and a local path such as `./data/sources/photo.mbtiles` for SQLite. Both POST and PUT of the publication require `public_id`, `public` and `allowed_roles`. PUT replaces the editable fields. With `public:false`, an empty array inherits endpoint access. To withdraw a publication use DELETE on `tile-archive`. This retains the store. Deleting the store or workspace also preserves the external file.

## Client requests

Under `/workspaces/demo/ogc-tiles/collections/city-base`, use the following paths.

| Path | Result |
| --- | --- |
| `/tilejson.json` | XYZ templates, geographic bounds, effective zoom range, attribution when present and original MVT source layers |
| `/tiles/WebMercatorQuad/4/5/8` | Vector tile at XYZ 4/8/5 |
| `/map/tiles/WebMercatorQuad/4/5/8` | Native raster at the same coordinate, for a raster publication |

Use the paths appropriate to the archive. A sparse hole within the advertised levels returns HTTP 204. Invalid coordinates return 400. An unavailable reader or failed payload check returns 503. Requests bypass the renderer and tile payload caches.

WMTS supports KVP and REST GetTile with the default style. Missing tiles inside the advertised limits produce empty MVT, transparent PNG or WebP, or black JPEG. Requests outside the limits return TileOutOfRange. Enable extent clipping only for reliable geographic bounds. Archives have no legend, dimensions or GetFeatureInfo.

Some clients select the highest zoom in the global matrix set even when a layer advertises a smaller range. With GDAL, set the upper level explicitly. For example, use `gdalinfo -oo TILEMATRIX=4 "WMTS:$BASE/workspaces/demo/wmts?SERVICE=WMTS&REQUEST=GetCapabilities&VERSION=1.0.0"` for a public workspace containing one raster archive ending at zoom 4.

## Server settings and remote objects

The following example retains the default local directories and explicitly adds two remote prefixes. Restrict each prefix to data that workspace administrators may register. A bucket or host must be specified exactly. Use plain paths without URI options, embedded credentials, query strings, percent escapes or fragments.

~~~toml
[Datasource]
AllowedPaths = ["./data/sources/**", "./data/imports/**", "https://maps.example.org/tiles/**", "s3://city-maps/tiles/**"]

[TileArchives]
MaxMetadataBytes = 2097152
MaxDirectoryBytes = 4194304
DirectoryCacheBytes = 33554432
MaxOpenFiles = 128
MaxConcurrentReads = 8
ReadTimeoutMS = 10000
S3Region = "us-east-1"
# S3Endpoint = "https://objects.example.org"
S3UsePathStyle = false
~~~

The numeric values show defaults. The directory limit also bounds the memory for entries in an individual decoded directory. The shared cache budget covers decoded entries across generations. Set it to zero to disable directory caching. Each open service, probe and replacement counts toward the reader limit. Reserve headroom for refresh and in-flight requests. Each MBTiles reader pins one SQLite connection. Opens and tile reads share the concurrency and timeout budget. The server and workspace tile byte, feature and vertex ceilings also apply.

- **HTTPS** uses public addresses only. Allowlist redirect targets too. The origin must honor identity-encoded GET ranges with HTTP 206, correct Content-Range, a stable total size and a strong ETag. Whole-object fallback is disabled.
- **S3** uses `s3://city-maps/tiles/city.pmtiles` and the AWS SDK credential chain. Set the region for your bucket. The default region and endpoint settings are empty. For compatible storage, configure the endpoint and path-style addressing on the server. Grant GetObject for the required prefix. The archive reader performs no list or write operations. Configure persistent cache storage separately.
- Remote reads use If-Match after the first range. Replacing the object can invalidate the existing reader. Use versioned paths to keep the old object readable until traffic has moved. Refresh to accept a new version. Remote SQLite files are unsupported.

## Replace, recover and upgrade

Keep SQLite files checkpointed and self-contained. Never edit a live archive in place. Prefer switching the store connection to a versioned file. For a stable local path, atomically rename a complete replacement over it, inspect the candidate and explicitly refresh.

~~~bash
curl -fsS -H "$auth" -X POST "$source/discover-tiles"
curl -fsS -H "$auth" -X POST "$source/tile-archive/refresh"
~~~

Compare the candidate's source layer names and zoom range to the published metadata before refreshing. A format change requires unpublishing first. A failed refresh preserves the accepted metadata and previous handle where still readable. Existing requests keep their original generation. On startup, missing or incompatible files leave the affected store unavailable. Restore a compatible source for automatic recovery or refresh manually. Recheck permissions, allowlists, codecs and remote range responses if inspection fails.

With OpenTelemetry enabled, monitor `neoserver.tile_archive.reads`, `neoserver.tile_archive.read.duration` and `neoserver.tile_archive.read.bytes`. Labels identify the container type, transport and outcome. Byte counts measure successfully returned decoded payloads.

Catalog schema 28 adds archive publications. Before upgrading, stop writers and take an offline backup of the encrypted catalog. Retain the matching key, previous executable and external source versions separately. For rollback, stop the server and restore the pre-upgrade catalog with its matching binary and key.
