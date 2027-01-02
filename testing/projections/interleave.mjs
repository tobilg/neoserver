// Secondary latency check. Two stable, warmed servers alternate batches.
// Only one receives traffic at a time. Use compare-projections.py for RSS.
import assert from "node:assert/strict";
import { createInterface } from "node:readline";
import { fork, spawn } from "node:child_process";
import { once, on } from "node:events";
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const [baseline, candidate, directory] = process.argv.slice(2);
if (!baseline || !candidate || !directory)
  throw Error("node testing/projections/interleave.mjs BASE CANDIDATE OUTPUT");
const port = Number(process.env.PROJECTION_PORT || 19837);
const workloads = (
  process.env.WORKLOADS || "features,wfs,wms,wcs,map,mvt,archive,metadata"
).split(",");
const clients = (process.env.CLIENTS || "1,8,32").split(",").map(Number);
const batch = Number(process.env.BATCH || 100);
const rounds = Number(process.env.ROUNDS || 10);
const pairs = Number(process.env.PAIRS || 5);
for (const n of [port, batch, rounds, pairs, ...clients])
  assert.ok(Number.isSafeInteger(n) && n > 0);
const regional = process.env.REGIONAL === "1";
const native = process.env.NATIVE_REGIONAL === "1";
assert.ok(!(regional && native), "select one regional comparison");
const reverseStart = process.env.REVERSE_START === "1";
const enforce = process.env.CHECK_BUDGET === "1";
const budget = regional ? 25 : native ? 10 : 5;
if (enforce) {
  assert.ok(
    pairs >= 5 && batch * rounds >= 1000,
    "need five pairs of at least 1,000 responses per side",
  );
}
const servers = [];
const driver = process.env.PROJECTION_CLIENT
  ? spawn(resolve(process.env.PROJECTION_CLIENT), [], {
      stdio: ["pipe", "pipe", "inherit"],
    })
  : null;
const replies = driver
  ? createInterface({ input: driver.stdout })[Symbol.asyncIterator]()
  : null;
if (regional || native) {
  assert.ok(driver && workloads.length === 1 && workloads[0] === "features");
  assert.equal(resolve(baseline), resolve(candidate));
}
async function start(binary, offset) {
  const child = fork(
    new URL("run.mjs", import.meta.url),
    [
      binary,
      directory,
      "1000",
      "1",
      "10",
      regional || (native && offset) ? "2" : "0",
    ],
    {
      env: {
        ...process.env,
        PROJECTION_PORT: String(port + offset),
        PROJECTION_WORKER: "1",
        SEED: "0",
        SOAK_SECONDS: "0",
        UNCACHED_FEATURES: regional || native ? "1" : "0",
      },
    },
  );
  const closed = once(child, "exit");
  servers.push({ child, closed });
  const messages = on(child, "message", { close: ["exit"] });
  const next = async () => {
    const { value, done } = await messages.next();
    if (done) throw Error("Server exited during comparison");
    return value[0];
  };
  const { cwd, base, paths } = await next();
  const checked = new Set();
  const manifest = JSON.parse(readFileSync(resolve(cwd, "manifest.json")));
  return {
    manifest,
    cwd,
    async measure(name, concurrency, count) {
      if (native) name = "native";
      if (regional) name = offset ? "regional" : "mercator";
      if (driver) {
        if (!checked.has(name)) {
          child.send({ name, concurrency: 1, count: 1 });
          await next(); // validate payload and feature counts before measuring
          checked.add(name);
        }
        const url = base + "/workspaces/load/" + paths[name];
        driver.stdin.write(
          JSON.stringify({
            url,
            concurrency,
            count,
            uncached: regional || native,
          }) + "\n",
        );
        const reply = await replies.next();
        if (reply.done) throw Error("HTTP client exited during comparison");
        const batch = JSON.parse(reply.value);
        assert.equal(batch.samples.length, count);
        return batch;
      }
      const response = next();
      child.send({ name, concurrency, count });
      return await response;
    },
  };
}

function median(values) {
  const sorted = [...values].sort((a, b) => a - b);
  return (
    (sorted[Math.floor((values.length - 1) / 2)] +
      sorted[Math.floor(values.length / 2)]) /
    2
  );
}

try {
  const targets = reverseStart
    ? [await start(candidate, 1), await start(baseline, 0)].reverse()
    : [await start(baseline, 0), await start(candidate, 1)];
  assert.deepEqual(targets[0].manifest.files, targets[1].manifest.files);
  const report = {
    regional,
    native,
    budget,
    workloads,
    clients,
    reverseStart,
    driver: driver ? "go" : "node",
    batch,
    rounds,
    pairs,
    servers: targets.map((t) => t.cwd),
    results: {},
  };
  for (const concurrency of clients) {
    for (const name of workloads) {
      // Discard warmup and validate that the endpoint exists on both sides.
      for (const t of targets)
        await t.measure(name, concurrency, Math.max(100, concurrency * 2));
      const rows = [];
      for (let pair = 0; pair < pairs; pair++) {
        const raw = [[], []];
        for (let round = 0; round < rounds; round++) {
          const first = (pair + round) % 2;
          for (const side of [first, 1 - first]) {
            raw[side].push(
              await targets[side].measure(name, concurrency, batch),
            );
          }
        }
        const metrics = raw.map((batches, side) => {
          writeFileSync(
            resolve(targets[side].cwd, `${name}-${concurrency}-${pair}.json`),
            JSON.stringify(batches),
          );
          const samples = batches.flatMap((b) => b.samples);
          const elapsed = batches.reduce((a, b) => a + b.elapsed, 0);
          const times = samples.map((s) => s.ms).sort((a, b) => a - b);
          const p = (q) => times[Math.ceil(times.length * q) - 1];
          return {
            p50: p(0.5),
            p95: p(0.95),
            p99: p(0.99),
            rps: (1000 * samples.length) / elapsed,
            hits: samples.filter((s) => s.cache === "HIT").length,
          };
        });
        rows.push(metrics);
      }
      const delta = (k) =>
        median(rows.map(([a, b]) => 100 * (b[k] / a[k] - 1)));
      const key = name + "-" + concurrency;
      const p95 = delta("p95"),
        rps = delta("rps");
      const pass = p95 <= budget && rps >= -budget;
      report.results[key] = { p95, rps, pass, rows };
      console.log(
        key,
        p95.toFixed(2),
        rps.toFixed(2),
        pass ? "pass" : "over budget",
      );
      if (enforce && !pass) process.exitCode = 1;
      writeFileSync(
        resolve(targets[1].cwd, "interleaved.json"),
        JSON.stringify(report, null, 2),
      );
    }
  }
} finally {
  driver?.stdin.end();
  for (const { child } of servers) if (child.connected) child.disconnect();
  for (const [code] of await Promise.all(servers.map((s) => s.closed))) {
    if (code !== 0) process.exitCode = 1;
  }
}
