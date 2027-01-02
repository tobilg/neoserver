import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import {
  appendFileSync,
  mkdirSync,
  mkdtempSync,
  writeFileSync,
  readFileSync,
  readdirSync,
  openSync,
  closeSync,
} from "node:fs";
import { resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { once, on } from "node:events";
import { generate } from "./data.mjs";

const [binary, output, n = "1000", c = "1", size = "10", extra = "0"] =
  process.argv.slice(2);
if (
  !binary ||
  !output ||
  ![n, c, size].every((x) => Number.isSafeInteger(+x) && +x > 0) ||
  +size < 10 ||
  !["0", "1", "2", "3"].includes(extra)
)
  throw Error(
    "node testing/projections/run.mjs BINARY OUTPUT_DIR [requests concurrency resources additional_crs_count]",
  );
const soakSeconds = Number(process.env.SOAK_SECONDS || 0);
if (!Number.isSafeInteger(soakSeconds) || soakSeconds < 0)
  throw Error("SOAK_SECONDS must be a nonnegative integer");
const seed = soakSeconds > 0 || process.env.SEED === "1";
const bin = resolve(binary);
mkdirSync(output, { recursive: true });
const cwd = mkdtempSync(resolve(output, "run-")),
  data = resolve(cwd, "data");
console.log(cwd);
generate(data);
const native = process.env.NATIVE_REGIONAL === "1";
const pgPort = Number(process.env.PROJECTION_POSTGIS_PORT || 0);
if (
  process.env.PROJECTION_POSTGIS_PORT !== undefined &&
  (!Number.isSafeInteger(pgPort) ||
    pgPort < 1 ||
    pgPort > 65535 ||
    !process.env.PROJECTION_POSTGIS_PASSWORD ||
    process.env.REGIONAL !== "1")
)
  throw Error(
    "PostGIS benchmarking requires a disposable local port, password and REGIONAL=1",
  );
if (native) {
  // Both servers receive identical projected source coordinates. Keep the
  // original points fixture too so the projected controls are reproducible.
  execFileSync("ogr2ogr", [
    "-f",
    "GeoJSON",
    "-s_srs",
    "EPSG:4326",
    "-t_srs",
    "EPSG:7791",
    resolve(data, "native.geojson"),
    resolve(data, "points.geojson"),
  ]);
}
const hash = (path) =>
  createHash("sha256").update(readFileSync(path)).digest("hex");
const save = (name, obj) =>
  writeFileSync(resolve(cwd, name + ".json"), JSON.stringify(obj, null, 2));
save("manifest", {
  seed,
  native,
  pointsSource: pgPort ? "postgis" : "vectorfile",
  soakSeconds,
  selection: process.env.WORKLOADS,
  uncached: process.env.UNCACHED_FEATURES === "1",
  args: process.argv.slice(2),
  binary: hash(bin),
  files: Object.fromEntries(
    readdirSync(data).map((f) => [f, hash(resolve(data, f))]),
  ),
});

const port = Number(process.env.PROJECTION_PORT || 19837);
const base = "http://127.0.0.1:" + port;
writeFileSync(
  resolve(cwd, "server.toml"),
  `[Server]
HttpHost="127.0.0.1"
HttpPort=${port}
UrlBase="${base}"
[Datasource]
AllowedPaths=[${JSON.stringify(data + "/**")}]
[PersistentCache]
Enabled=${seed}
Backend="filesystem"
MaxBytes=268435456
${["Tiles", "WMTS", "WMS", "WFS", "WCS"].map((x) => "[" + x + "]\nEnabled=true").join("\n")}
`,
);
const opts = {
  cwd,
  env: {
    ...Object.fromEntries(
      Object.entries(process.env).filter(
        ([k]) =>
          !k.startsWith("NEOSRV_") && k !== "PROJECTION_POSTGIS_PASSWORD",
      ),
    ),
    NEOSRV_STORE_KEY: "abc123",
  },
};
const flags = ["--devel", "--config", "server.toml"];
const token = execFileSync(bin, ["init", ...flags], opts)
  .toString()
  .split(/\r?\n/)
  .find((x) => x.startsWith("eyJ"));
if (!token) throw Error("No local token");
const log = openSync(resolve(cwd, "server.log"), "w");
const start = performance.now();
const server = spawn(
  "python3",
  [
    fileURLToPath(new URL("./measure.py", import.meta.url)),
    bin,
    "serve",
    ...flags,
  ],
  {
    ...opts,
    stdio: ["ignore", log, log],
  },
);
closeSync(log);
const exited = once(server, "exit");
const ws = "/api/v1/workspaces/load";
async function api(path, body, method = body ? "POST" : "GET") {
  const r = await fetch(base + path, {
    method,
    headers: {
      Authorization: "Bearer " + token,
      "Content-Type": "application/json",
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(60000),
  });
  const text = await r.text();
  if (!r.ok) throw Error(path + " " + r.status + " " + text.slice(0, 512));
  return text ? JSON.parse(text) : null;
}
async function setup() {
  await api("/api/v1/workspaces", { name: "load" });
  for (const service of ["wms", "wfs", "wcs", "wmts", "ogcapi", "ogc-tiles"]) {
    const url = ws + "/settings/" + service;
    await api(url, { ...(await api(url)), enabled: true, public: true }, "PUT");
  }
  const sources = [
    ["points", "vectorfile", "points.geojson"],
    ["large", "vectorfile", "large.geojson"],
    ["grid", "rasterfile", "west.tif"],
    ["pair", "raster_mosaic"],
    ["archive", "pmtiles", "sample.pmtiles"],
    ["sqlite", "mbtiles", "sample.mbtiles"],
    ["view", "duckdb", "runtime-points.duckdb"],
  ];
  if (native) sources.push(["native", "vectorfile", "native.geojson"]);
  for (const [name, type, file] of sources) {
    const path = ws + "/services/" + name;
    if (name === "points" && pgPort) {
      await api(ws + "/services", {
        name,
        type: "postgis",
        enabled: true,
        connection_info: {
          host: "127.0.0.1",
          port: pgPort,
          database: "postgres",
          user: "postgres",
          password: process.env.PROJECTION_POSTGIS_PASSWORD,
          sslmode: "disable",
          schemas: ["public"],
        },
      });
      await api(path + "/layers", {
        public_id: name,
        source_layer: "public.projection_points",
        public: true,
        enabled: true,
      });
      continue;
    }
    const connection_info = file
      ? { path: resolve(data, file) }
      : {
          granules: ["west", "east"].map((f) => ({
            path: resolve(data, f + ".tif"),
          })),
        };
    if (name === "native") connection_info.srid = 7791;
    if (type === "duckdb")
      Object.assign(connection_info, { read_only: true, srid: 4326 });
    await api(ws + "/services", { name, type, connection_info, enabled: true });
    const pub = { public_id: name, public: true };
    if (type.endsWith("tiles")) {
      await api(path + "/tile-archive", {
        ...pub,
        enabled: true,
        allowed_roles: [],
      });
    } else if (type === "duckdb") {
      await api(path + "/layers", {
        ...pub,
        sql_view: {
          sql: "SELECT id, name, geom FROM points",
          geometry_column: "geom",
          geometry_type: "Point",
          srid: 4326,
          id_column: "id",
        },
      });
    } else if (type.startsWith("raster")) {
      const [source] = (await api(path + "/discover-coverages", {})).coverages;
      await api(path + "/coverages", {
        ...pub,
        source_coverage: source.source_coverage,
      });
    } else {
      const [source] = (await api(path + "/discover", {})).layers;
      const layer = { ...pub, source_layer: source.name };
      await api(path + "/layers", layer);
      if (name === "points")
        for (let i = sources.length; i < +size; i++)
          await api(path + "/layers", { ...layer, public_id: "copy" + i });
    }
  }
  if (+extra) {
    const path = ws + "/settings/projections";
    const { revision } = await api(path);
    await api(
      path,
      {
        revision,
        additional_read_crs:
          extra === "2"
            ? ["EPSG:7791", "EPSG:3857"]
            : ["EPSG:7791", "EPSG:25832", "EPSG:3035"].slice(0, +extra),
      },
      "PUT",
    );
  }
}
const paths = {
  features: "ogc/collections/points/items?limit=100",
  wfs: "wfs?SERVICE=WFS&VERSION=2.0.0&REQUEST=GetFeature&TYPENAMES=points&COUNT=100",
  wms: "wms?SERVICE=WMS&VERSION=1.3.0&REQUEST=GetMap&LAYERS=points&STYLES=&CRS=EPSG:4326&BBOX=44,8,46,10&WIDTH=256&HEIGHT=256&FORMAT=image/png",
  wcs: "wcs?SERVICE=WCS&VERSION=2.1.0&REQUEST=GetCoverage&COVERAGEID=grid&FORMAT=image/tiff",
  map: "ogc-tiles/collections/points/map/tiles/WebMercatorQuad/4/5/8",
  mvt: "ogc-tiles/collections/points/tiles/WebMercatorQuad/4/5/8",
  archive: "ogc-tiles/collections/archive/tiles/WebMercatorQuad/4/5/8",
  metadata: "ogc/collections",
  view: "ogc/collections/view/items",
  mosaic:
    "wcs?SERVICE=WCS&VERSION=2.1.0&REQUEST=GetCoverage&COVERAGEID=pair&FORMAT=image/tiff",
  large: "ogc/collections/large/items?bbox=8.99,44.99,9.01,45.01",
};
if (+extra) {
  if (extra === "2")
    paths.mercator = "ogc/collections/points/items?limit=100&crs=EPSG:3857";
  paths.regional =
    "ogc/collections/points/items?limit=100&crs=http://www.opengis.net/def/crs/EPSG/0/7791";
}
if (native)
  paths.native =
    "ogc/collections/native/items?limit=100&crs=http://www.opengis.net/def/crs/EPSG/0/7791";
const seedRequest = {
  operation: "reseed",
  resource: "points",
  tile_type: "map",
  tile_matrix_set: "WebMercatorQuad",
  format: "image/png",
  style: "default",
  min_zoom: 4,
  max_zoom: 10,
  bounds: { bbox: [8, 44, 10, 46], crs: "EPSG:4326" },
};
function sampler(name, path) {
  const url = base + "/workspaces/load/" + path;
  const headers =
    process.env.UNCACHED_FEATURES === "1" && path.startsWith("ogc/")
      ? { "Cache-Control": "no-store" }
      : undefined;
  return async function sample(validate = false) {
    const t = performance.now();
    const r = await fetch(url, { headers, signal: AbortSignal.timeout(30000) });
    const body = await r.arrayBuffer();
    const ms = performance.now() - t;
    if (
      validate &&
      (name === "large" ||
        name === "features" ||
        name === "native" ||
        name === "regional" ||
        name === "mercator") &&
      r.status === 200
    ) {
      const features = JSON.parse(Buffer.from(body)).features;
      if (name === "large") {
        const ids = features.map((f) => Number(f.id ?? f.properties.id)).sort();
        if (ids.join(",") !== "1,2,3") throw Error("wrong bbox IDs " + ids);
      } else if (features.length !== 100)
        throw Error("wrong feature count " + features.length);
      if (name === "native" || name === "regional") {
        const first = features.find(
          (f) => Number(f.properties?.id ?? f.id) === 1,
        );
        const [x, y] = first?.geometry?.coordinates ?? [];
        if (!(Math.hypot(x - 500000, y - 4982950.400106853) <= 0.05))
          throw Error("wrong EPSG:7791 control point");
      }
    }
    if (
      r.status !== 200 ||
      !body.byteLength ||
      /ExceptionReport|ServiceException/.test(
        Buffer.from(body, 0, Math.min(512, body.byteLength)).toString(),
      )
    )
      throw Error(
        name +
          " " +
          r.status +
          " " +
          Buffer.from(body).toString().slice(0, 500),
      );
    const cache = r.headers.get("x-cache");
    if (headers && cache === "HIT") throw Error("Unexpected cache hit");
    return { ms, bytes: body.byteLength, cache };
  };
}
async function workload(name, path) {
  const sample = sampler(name, path);
  const url = base + "/workspaces/load/" + path;
  const cold = await sample(true);
  await Promise.all(Array.from({ length: +c }, () => sample()));
  let index = 0;
  const samples = [];
  const jobs = ws + "/tile-cache/jobs";
  let job;
  if (seed) {
    job = await api(jobs, seedRequest);
  }
  const start = performance.now();
  await Promise.all(
    Array.from({ length: +c }, async () => {
      while (index++ < +n) {
        try {
          samples.push(await sample());
        } catch (e) {
          samples.push({
            error: e.message,
            timeout: e.name === "TimeoutError",
          });
        }
      }
    }),
  );
  const elapsed = performance.now() - start;
  if (seed) {
    while (
      ["queued", "running"].includes(job.status) &&
      performance.now() - start < 300000
    ) {
      await sleep(250);
      job = await api(jobs + "/" + job.id);
    }
    save(name + "-seed", job);
    if (job.status !== "succeeded" || job.failed_tiles)
      throw Error("Seeding failed " + JSON.stringify(job));
  }
  const times = samples
    .filter((x) => !x.error)
    .map((x) => x.ms)
    .sort((a, b) => a - b);
  const percentile = (p) => times[Math.ceil(p * times.length) - 1];
  const summary = {
    name,
    errors: +n - times.length,
    cacheHits: samples.filter((x) => x.cache === "HIT").length,
    timeouts: samples.filter((x) => x.timeout).length,
    rps: (1000 * times.length) / elapsed,
    p50: percentile(0.5),
    p95: percentile(0.95),
    p99: percentile(0.99),
  };
  save(name, { url, cold, summary, samples });
  console.log(summary);
  if (summary.errors) process.exitCode = 1;
  return summary;
}

async function soak() {
  const settings = ws + "/settings/projections",
    jobs = ws + "/tile-cache/jobs";
  const counters = {},
    errors = [];
  let failures = 0,
    cancelled = false,
    tiles = 0,
    revision,
    cache;
  const start = performance.now(),
    deadline = start + soakSeconds * 1000;
  const stop = () => {
    cancelled = true;
  };
  process.on("SIGTERM", stop);
  process.on("SIGINT", stop);
  const active = () => !cancelled && performance.now() < deadline;
  const snapshot = () => ({
    elapsed_seconds: (performance.now() - start) / 1000,
    cancelled,
    failures,
    tiles,
    revision,
    cache,
    counters,
    errors,
  });
  async function attempt(name, task) {
    const count = (counters[name] ??= {
      success: 0,
      failed: 0,
      timeouts: 0,
      bytes: 0,
      max_ms: 0,
    });
    const t = performance.now();
    try {
      const result = await task();
      count.success++;
      count.bytes += result?.bytes ?? 0;
    } catch (error) {
      failures++;
      count.failed++;
      if (error.name === "TimeoutError") count.timeouts++;
      if (errors.length < 10)
        errors.push({ name, message: error.message.slice(0, 512) });
    } finally {
      count.max_ms = Math.max(count.max_ms, performance.now() - t);
    }
  }
  // No request backlog: wait after each completion, including slow operations.
  async function loop(period, task) {
    let i = 0;
    while (active()) {
      await task(i++);
      const next = Math.min(deadline, performance.now() + period);
      while (!cancelled) {
        const remaining = next - performance.now();
        if (remaining <= 0) break;
        await sleep(Math.min(250, Math.ceil(remaining)));
      }
    }
  }
  const reads = Object.entries(paths).map(([name, path]) => [
    name,
    sampler(name, path),
  ]);
  async function mutate(i) {
    const current = await api(settings);
    const draft = {
      revision: current.revision,
      additional_read_crs: i % 2 ? ["EPSG:7791"] : ["EPSG:7791", "EPSG:25832"],
    };
    let review = await api(settings + "/validate", draft);
    if (review.id) {
      const status = settings + "/validations/" + review.id;
      try {
        while (review.id && active()) {
          await sleep(500);
          review = await api(status);
        }
      } finally {
        await api(status, undefined, "DELETE");
      }
    }
    if (!active()) return;
    if (review.issues) throw Error("Validation issues: " + review.issues);
    const saved = await api(settings, draft, "PUT");
    if (saved.revision <= current.revision || saved.issues)
      throw Error("Revision did not advance cleanly");
    revision = saved.revision;
  }
  async function runJob(operation) {
    let job = await api(jobs, { ...seedRequest, operation, max_zoom: 8 });
    const path = jobs + "/" + job.id;
    const timeout = performance.now() + 60000;
    while (["queued", "running"].includes(job.status)) {
      if (cancelled || performance.now() >= timeout) {
        await api(path, undefined, "DELETE");
        throw Error("Cancelled " + operation + " job");
      }
      await sleep(500);
      job = await api(path);
    }
    if (job.status !== "succeeded" || job.failed_tiles)
      throw Error(
        operation + " " + job.status + " " + (job.error_message ?? ""),
      );
    tiles += job.processed_tiles;
  }
  async function report() {
    await attempt("stats", async () => {
      const { hits, misses, writes, evictions, workspace } = await api(
        ws + "/tile-cache/stats",
      );
      cache = { hits, misses, writes, evictions, workspace };
    });
    const state = snapshot();
    appendFileSync(resolve(cwd, "soak.jsonl"), JSON.stringify(state) + "\n");
    console.log(
      "Soak",
      Math.round(state.elapsed_seconds),
      "s",
      failures,
      "failures",
      tiles,
      "tiles",
    );
  }
  try {
    await Promise.all([
      loop(250, (i) => {
        const [name, read] = reads[i % reads.length];
        return attempt(name, () => read(true));
      }),
      loop(15000, (i) => attempt("settings", () => mutate(i))),
      loop(30000, async () => {
        await attempt("seed", () => runJob("seed"));
        if (active()) await attempt("reseed", () => runJob("reseed"));
      }),
      loop(30000, report),
    ]);
    await report();
    if (failures || cancelled) process.exitCode = 1;
    return snapshot();
  } finally {
    process.off("SIGTERM", stop);
    process.off("SIGINT", stop);
  }
}

try {
  while (true) {
    if (server.exitCode !== null || performance.now() - start > 60000)
      throw Error("Startup failed, see server.log");
    try {
      const r = await fetch(base + "/ready");
      await r.text();
      if (r.ok) break;
    } catch {}
    await sleep(50);
  }
  const ready = performance.now();
  await setup();
  const summary = {
    startup_ms: ready - start,
    setup_ms: performance.now() - ready,
    workloads: [],
  };
  if (process.env.PROJECTION_WORKER === "1" && process.send) {
    const requests = on(process, "message", { close: ["disconnect"] });
    const samplers = new Map();
    process.send({ cwd, base, paths });
    for await (const [{ name, concurrency, count }] of requests) {
      if (!Object.hasOwn(paths, name)) throw Error("Unknown workload " + name);
      if (!samplers.has(name)) {
        const sample = sampler(name, paths[name]);
        await sample(true);
        samplers.set(name, sample);
      }
      const sample = samplers.get(name);
      const samples = [];
      let index = 0;
      const start = performance.now();
      await Promise.all(
        Array.from({ length: concurrency }, async () => {
          while (index++ < count) samples.push(await sample());
        }),
      );
      process.send({ elapsed: performance.now() - start, samples });
    }
  } else if (soakSeconds) summary.soak = await soak();
  else {
    for (const [name, path] of Object.entries(paths)) {
      if (
        !process.env.WORKLOADS ||
        process.env.WORKLOADS.split(",").includes(name)
      )
        summary.workloads.push(await workload(name, path));
    }
    if (!summary.workloads.length) throw Error("No matching workloads");
  }
  if (process.env.CHECK_SEARCH === "1") {
    for (const q of ["7791", "Lambert", "EPSG:99999999"]) {
      const search = () => api(ws + "/projections?q=" + encodeURIComponent(q));
      await search();
      const elapsed = [];
      for (let i = 0; i < +n; i++) {
        const start = performance.now();
        await search();
        elapsed.push(performance.now() - start);
      }
      elapsed.sort((a, b) => a - b);
      const p95 = elapsed[Math.ceil(elapsed.length * 0.95) - 1];
      console.log("Projection search", q, "p95", p95);
      save("search-" + q.replace(":", "-"), { q, p95, elapsed });
    }
  }
  if (process.env.CHECK_OPENLAYERS === "1") {
    const { checkRegionalWMTS } =
      await import("../../web/admin/scripts/check-regional-wmts.mjs");
    await checkRegionalWMTS(base, api, ws);
  }
  save("summary", summary);
} finally {
  server.kill("SIGTERM");
  await exited;
}
