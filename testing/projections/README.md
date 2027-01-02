# Projection controls and local workloads

Run from the repository root with Node 24, Python 3, GDAL CLI, and a matching
DuckDB spatial extension available locally. Use an unused loopback port
(default 19837, override with `PROJECTION_PORT`). Each invocation creates a
fresh directory, development catalog, and server. It ignores inherited
`NEOSRV_*` variables. Keep the output private and disposable.

```sh
node testing/projections/run.mjs test-results/projections/base test-results/projections/baseline 1000 1
node testing/projections/run.mjs test-results/projections/candidate test-results/projections/after 1000 1
SEED=1 WORKLOADS=map node testing/projections/run.mjs test-results/projections/base test-results/projections/seed 1000 8
```

Arguments after the output directory specify requests per workload, concurrency,
published resources (10 or more, e.g. 1000), and additional read CRSs (0 on
base, 0/1/2/3 on candidate). Publication uses the management API, so setup of
large catalogs can take a long time. Use 1 request and 1 client for smoke.
For timings alternate binaries for at least five pairs at each of 1, 8 and
32 clients, running one server at a time on an idle host. Keep all other
settings constant. Compare paired medians, check variance, errors, hashes and
response sizes. Use `WORKLOADS=features,wfs,wms,wcs,map,mvt,archive,metadata`
to select the main paths. The default also measures a DuckDB SQL view, a
two-granule mosaic, a 100,000-point spatial filter and, with additional
projections enabled, a regional request. `SEED=1` starts a bounded reseed job
before each foreground batch and records terminal counters separately.

Each run saves input hashes and arguments, server logs, summary, per-workload
first response and steady samples, and server CPU and peak RSS (including setup)
in usage.json. Latencies are milliseconds through body receipt. First requests
can reuse state from earlier workloads. Select one workload per fresh run for
isolation. One warmup request per client precedes timed traffic. Status, empty
bodies and OGC exceptions are checked throughout. Initial feature counts and
spatial filter IDs are also checked. HTTP timings alone cannot establish
cache hit rates, allocations, query plans, or transform counts. Collect those
with independent server instrumentation. The optional PostGIS equivalent and
index plan use postgis.sql from the generated data directory.

## Fixture conventions

Regenerate the checked-in JSON with `python3 testing/projections/controls.py`.
Offline PROJ 9.9.0 command-line results are independent of neoserver code but
share PROJ mathematics with some backends. Coordinate order is always XY.
Each case uses `input` coordinates in `source_srid`. The EPSG:2263 control
starts in NAD83 (EPSG:4269) so its US survey foot values are independent of
optional datum grids. `TestProjectionDatumAgreement` checks the WGS 84 to
EPSG:2263 path separately against the operations available on the host.
Use swap_xy for authority serialization. Forward numerical tolerances are in
target units, inverse tolerances in degrees. Neither implies datum accuracy.
Compare EPSG:27700 controls by operation. Ballpark is a negative control.
The fixed Helmert operation is distinct from OSTN15. Test resource availability
separately before attributing engine differences to a grid.

Both regional grids are synthetic. Level IDs are sparse. Check bounds and
pixel centers with a half-pixel displacement limit and decoded vector tiles
within one quantization unit. The fixed-seed point sets share the three
expected IDs inside the inclusive bbox. Raster indices are zero-based from
the upper left. RGB encodes column, row and their sum except the nodata
origin. The bilinear reference lies halfway between columns 4 and 5 and rows
8 and 9 before integer rounding. Archive and DuckDB inputs are copied from
the repository's tilearchives and vector fixtures.

## Low-rate candidate soak

```sh
SOAK_SECONDS=1800 PROJECTION_PORT=19843 node testing/projections/run.mjs test-results/projections/candidate test-results/projections/soak 1000 1 10 2
```

This separate mode replaces paired timing. It ignores the request count,
concurrency and workload filter, enables the local persistent cache, and cycles
all foreground requests at most four times per second in total. The final
argument enables the additional EPSG:7791 foreground request. A second loop
validates and applies alternating read settings about every 15 seconds. A third
seeds then reseeds a bounded area about every 30 seconds. Intervals start
after completion to avoid queuing slow work. Setup and draining in-flight work
can extend wall time beyond the requested duration.

Inspect cumulative snapshots in soak.jsonl, the final soak field in summary.json
and process usage in usage.json. Only counters and the first ten errors stay
in memory. SIGINT or SIGTERM during the soak stops new work and requests
cancellation of running jobs. Failures or cancellation produce a nonzero exit.

## Client check and paired runs

With the console dependencies installed, check the Italy grid on a disposable
server. This invokes OpenLayers in Node with a DOM provided by jsdom, registers
the advertised projection in metres and locates a known projected point. Both
WMTS bindings must resolve sparse level 2 and return the same PNG as OGC API
Tiles. This exercises the client's own matrix selection and URL construction.

```sh
CHECK_OPENLAYERS=1 WORKLOADS=metadata node testing/projections/run.mjs test-results/projections/candidate test-results/projections/openlayers 1 1
```

For a paired comparison, build both binaries with identical flags and use a
new results directory. Leave the host idle for the duration.

```sh
python3 scripts/compare-projections.py test-results/projections/base test-results/projections/candidate test-results/projections/paired
```

The runner alternates order and rejects differences in fixture hashes. For
each concurrency, `changes.json` contains signed percent changes for each
pair and their median. Positive latency or RSS and negative throughput are
regressions. Keep the individual summaries and raw timings for review.

For an uncached regional comparison on the same 100 features, use
`UNCACHED_FEATURES=1 WORKLOADS=mercator,regional` and supply positional
arguments `1000 1 10 2` after the results directory. This sends
`Cache-Control: no-store` on Features requests and rejects an unexpected
cache hit. Add `CHECK_SEARCH=1` to record separate authenticated HTTP search
timings for a code, a name and a missing code. Search measures through response
parsing and uses the same sample count. Workload summaries count explicit
`X-Cache: HIT` responses only. An absent header cannot establish a miss.

Pass `--regional --clients 1` to the comparison script for five uncached
pairs using the candidate alone. Both sides enable the same projection
policy. The base workload requests EPSG:3857 and the candidate workload
requests EPSG:7791. Use a new results directory for each comparison.
Use `--workloads wfs,map` without `--regional` for narrower legacy reruns.

For a secondary check when there is high run-to-run variance, keep two
warmed local servers and alternate batches. The other server remains idle
during each timed batch. Each server and its Node client stay together
for this run, with an independent catalog. This diagnostic is for warmed
latency and throughput only. Use separate processes one at a time for peak
memory and startup comparisons.

```sh
node testing/projections/interleave.mjs test-results/projections/base test-results/projections/revised test-results/projections/alternating
```

By default each workload at 1, 8 and 32 clients runs five pairs of ten
batches of 100 timed requests per side, reversing the order every batch.
To isolate a smaller case, set e.g. `WORKLOADS=wfs,map CLIENTS=8`. A failed
request aborts the run. The second server's folder contains the relative
p95 and requests-per-second changes in `interleaved.json`. Both sides retain
raw batch samples.

### Shared load generator and controls

For sub-millisecond responses, use the same persistent Go HTTP client for
both servers. The client drains decoded bodies, uses a 30-second timeout,
rejects failures and sends samples back after each timed batch. Setup checks
feature counts with the existing Node sampler. The response time includes
reading the body. The batch timer excludes IPC and result file writes.

```sh
out=test-results/projections
go build -o "$out/client" ./testing/projections/client
export PROJECTION_CLIENT="$PWD/$out/client"
runner=testing/projections/interleave.mjs
base="$out/base"
candidate="$out/candidate"
WORKLOADS=features,metadata,archive PAIRS=7 BATCH=500 node "$runner" "$base" "$base" "$out/control"
PAIRS=7 BATCH=350 node "$runner" "$base" "$candidate" "$out/warmed"
REVERSE_START=1 CLIENTS=32 WORKLOADS=features PAIRS=7 BATCH=1200 node "$runner" "$base" "$candidate" "$out/repeat"
REGIONAL=1 CLIENTS=1 WORKLOADS=features node "$runner" "$candidate" "$candidate" "$out/regional"
NATIVE_REGIONAL=1 CLIENTS=1 WORKLOADS=features node "$runner" "$candidate" "$candidate" "$out/native"
```

Use a new output directory per invocation. Both sides of the control run
serve the same binary. A control outside the budget indicates measurement
noise. Keep the original thresholds and report the variation. The two
regional modes require the same candidate binary and disable response caching.

- `REGIONAL=1` compares EPSG:3857 and EPSG:7791 output for the same
  geographic points with identical read policies.
- `NATIVE_REGIONAL=1` uses `ogr2ogr` to project the source once during
  fixture setup. Both requests ask for EPSG:7791 on that native source.
  Only the second workspace has the additional read policy. This isolates
  policy overhead. It does not measure on-demand transformation.

To separate the application from the client and the SQL engine, run
`make test GO_PACKAGES='./internal/server ./internal/datasource ./internal/datasource/vectorfile' GO_TEST_FLAGS='-run=^NoTest -bench=WarmPublication\|ProjectionSQL\|ProjectionPage -benchmem -count=5'`.
The server benchmark uses the real router and a response recorder. The
adapter benchmark includes reading the file and returning GeoJSON features.
The SQL benchmark transforms 100 in-memory points and aggregates the
coordinates. Go allocation counters exclude native allocations.

Set `CHECK_BUDGET=1` to require five or more pairs and at least 1,000
responses per side per pair. The runner finishes the selected matrix and
returns a nonzero exit code for any median p95 or throughput miss. The
limits are 5% for warmed comparisons, 10% for native policy overhead and
25% for uncached reprojection. A passing subset covers only the workloads
and concurrency levels selected for that invocation.

For a PostGIS comparison, use a disposable loopback database with a
`public.projection_points` table in the `postgres` database. Use the schema
in `postgis.sql` and load only the first 100 rows of `points.csv` for the
small matched comparison. Export `PROJECTION_POSTGIS_PORT` and
`PROJECTION_POSTGIS_PASSWORD` for the temporary `postgres` user and run
the `REGIONAL=1` command with a separate output directory. Both workers
query the same database. Keep the fixture catalogs private. Unset both
variables after the run.
