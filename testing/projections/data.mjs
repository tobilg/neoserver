import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync, copyFileSync } from "node:fs";
import { resolve } from "node:path";

export function generate(dir) {
  mkdirSync(dir, { recursive: true });
  const point = (id, x, y) => ({
    type: "Feature",
    id,
    properties: { id },
    geometry: { type: "Point", coordinates: [x, y] },
  });
  const features = [
    point(1, 9, 45),
    point(2, 8.99, 44.99),
    point(3, 9.01, 45.01),
  ];
  let seed = 7791;
  const offset = () =>
    (((seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0) % 10001) - 5000) /
    10000;
  for (const n of [100, 100000]) {
    while (features.length < n) {
      const x = offset(),
        y = offset();
      if (Math.abs(x) > 0.01 || Math.abs(y) > 0.01)
        features.push(point(features.length + 1, 9 + x, 45 + y));
    }
    writeFileSync(
      resolve(dir, n === 100 ? "points.geojson" : "large.geojson"),
      JSON.stringify({ type: "FeatureCollection", features }),
    );
  }
  writeFileSync(
    resolve(dir, "points.csv"),
    features
      .map(({ id, geometry }) => [id, ...geometry.coordinates].join(","))
      .join("\n") + "\n",
  );
  for (const [name, left] of [
    ["west", 8],
    ["east", 9],
  ]) {
    const rgb = Buffer.alloc(128 * 128 * 3);
    for (let i = 0; i < 128 * 128; i++) {
      const x = i % 128,
        y = i >> 7;
      rgb.set(i ? [x, y, x + y] : [255, 255, 255], 3 * i);
    }
    const ppm = resolve(dir, name + ".ppm");
    writeFileSync(ppm, Buffer.concat([Buffer.from("P6\n128 128\n255\n"), rgb]));
    execFileSync("gdal_translate", [
      "-q",
      "-a_srs",
      "EPSG:4326",
      "-a_nodata",
      "255",
      "-a_ullr",
      String(left),
      "46",
      String(left + 1),
      "45",
      ppm,
      resolve(dir, name + ".tif"),
    ]);
  }
  for (const file of [
    "tilearchives/sample.pmtiles",
    "tilearchives/sample.mbtiles",
    "vector/runtime-points.duckdb",
  ])
    copyFileSync(
      new URL("../fixtures/" + file, import.meta.url),
      resolve(dir, file.split("/")[1]),
    );
}
