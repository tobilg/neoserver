// Run via testing/projections/run.mjs with CHECK_OPENLAYERS=1.
// Keep the client in projected metres so the test does not need a second
// transformation engine or an online projection definition service.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { JSDOM } from "jsdom";
import WMTSCapabilities from "ol/format/WMTSCapabilities.js";
import Projection from "ol/proj/Projection.js";
import { addProjection } from "ol/proj.js";
import WMTS, { optionsFromCapabilities } from "ol/source/WMTS.js";

export async function checkRegionalWMTS(base, api, workspace) {
  const grid = JSON.parse(
    readFileSync(
      new URL(
        "../../../testing/fixtures/projections/Italy7791.json",
        import.meta.url,
      ),
      "utf8",
    ),
  );
  await api("/api/v1/tile-matrix-sets/" + grid.id, grid, "PUT");
  const route = workspace + "/settings/ogc-tiles";
  const config = await api(route);
  config.settings.tile_matrix_sets = [grid.id];
  config.settings.map_tiles = { enabled: true, formats: ["image/png"] };
  await api(route, config, "PUT");
  const url = base + "/workspaces/load/";
  const response = await fetch(
    url + "wmts?SERVICE=WMTS&VERSION=1.0.0&REQUEST=GetCapabilities",
  );
  assert.equal(response.status, 200);
  const dom = new JSDOM();
  try {
    globalThis.DOMParser = dom.window.DOMParser;
    globalThis.Node = dom.window.Node;
    addProjection(
      new Projection({ code: grid.crs, units: "m", axisOrientation: "enu" }),
    );
    const caps = new WMTSCapabilities().read(await response.text());
    for (const requestEncoding of ["REST", "KVP"]) {
      const options = optionsFromCapabilities(caps, {
        layer: "points",
        matrixSet: grid.id,
        requestEncoding,
        format: "image/png",
      });
      assert.ok(options);
      assert.equal(options.projection.getCode(), grid.crs);
      const source = new WMTS(options);
      const tiles = source.getTileGrid();
      assert.deepEqual(tiles.getMatrixIds(), ["0", "2"]);
      const coord = tiles.getTileCoordForCoordAndResolution(
        [500000, 4982950.4],
        250,
      );
      assert.deepEqual(coord, [1, 1, 1]);
      const target = source.getTileUrlFunction()(coord, 1, options.projection);
      assert.equal(new URL(target).origin, base);
      const tile = await fetch(target);
      assert.equal(tile.status, 200);
      assert.equal(tile.headers.get("content-type"), "image/png");
      const direct = await fetch(
        url + "ogc-tiles/collections/points/map/tiles/Italy7791/2/1/1",
      );
      assert.equal(direct.status, 200);
      assert.deepEqual(
        Buffer.from(await tile.arrayBuffer()),
        Buffer.from(await direct.arrayBuffer()),
      );
      console.log(
        "OpenLayers WMTS",
        requestEncoding,
        "matches direct map tile",
      );
      source.dispose();
    }
  } finally {
    dom.window.close();
    delete globalThis.DOMParser;
    delete globalThis.Node;
  }
}
