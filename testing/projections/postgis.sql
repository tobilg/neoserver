-- Run psql -X -v ON_ERROR_STOP=1 -f /path/to/postgis.sql from the generated data directory.
-- Requires PostGIS in a disposable database.
BEGIN;
CREATE TABLE projection_points (id integer PRIMARY KEY, geom geometry(Point,4326) NOT NULL);
CREATE TEMP TABLE raw_points(id integer, lon float8, lat float8) ON COMMIT DROP;
\copy raw_points FROM 'points.csv' CSV
INSERT INTO projection_points SELECT id, ST_SetSRID(ST_Point(lon,lat),4326) FROM raw_points;
CREATE INDEX projection_points_gist ON projection_points USING gist(geom);
ANALYZE projection_points;
EXPLAIN (ANALYZE, BUFFERS) SELECT id FROM projection_points
WHERE geom && ST_MakeEnvelope(8.99,44.99,9.01,45.01,4326);
COMMIT;
