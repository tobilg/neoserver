# Tile archive fixtures

The two synthetic GeoJSON features fall in XYZ 4/8/5 (MBTiles row 10). From this directory use the following commands in an empty output directory containing copies of both GeoJSON files.

~~~sh
tippecanoe -q -Z 4 -z 4 -o sample.mbtiles places.geojson roads.geojson
pmtiles convert sample.mbtiles sample.pmtiles
~~~

The original build used tippecanoe 2.79.0. Test the decoded features and coordinates because generator versions can change the container bytes.

The raster fixture contains a single 256 × 256 PNG at the same coordinate, converted from an MBTiles table with bounds 0,40.98,22.5,55.77 and center 13,50,4. The reader tests in `internal/datasource/tilearchive/profile_test.go` also construct PNG, JPEG and WebP archives at runtime, including uncompressed PMTiles leaf directories with runs. No external datasets or credentials are required.
