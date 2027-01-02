import { describe, it, expect } from "vitest";
import { regularGrid, footprint, preferredGrid } from "./grid";
import italy from "../../../../../testing/fixtures/projections/Italy7791.json";
import france from "../../../../../testing/fixtures/projections/France2154.json";
import controls from "../../../../../testing/fixtures/projections/controls.json";

describe("regional grid geometry", () => {
  for (const def of [italy, france])
    it("matches independent " + def.id + " tile addresses", () => {
      const sample = controls.tiles.find((item) => item.grid === def.id)!;
      const level = def.tileMatrices.find((item) => item.id === sample.matrix)!;
      expect(footprint(level, sample.row, sample.column)).toEqual(sample.bbox);
      const [left, top] = level.pointOfOrigin;
      const generated = regularGrid({
        id: def.id,
        crs: def.crs,
        left: String(left),
        top: String(top),
        right: String(left + 256000),
        bottom: String(top - 256000),
        levels: "3",
        resolution: "1000",
      });
      expect(generated.tileMatrices[2]).toEqual(level);
    });
  it("prefers only a unique enabled grid verified for the target", () => {
    const plan = { target_srid: 7791, read: [7791], grids: [7791] };
    expect(preferredGrid([france, italy], plan)).toBe(italy);
    expect(preferredGrid([france], plan)).toBeUndefined();
    expect(
      preferredGrid([italy, { ...italy, id: "sibling" }], plan),
    ).toBeUndefined();
    expect(preferredGrid([italy], { ...plan, grids: [] })).toBeUndefined();
    expect(preferredGrid([italy], { ...plan, read: [] })).toBeUndefined();
    expect(preferredGrid([italy])).toBeUndefined();
  });
  it("rejects unbounded level counts before allocating", () => {
    expect(() =>
      regularGrid({
        id: "test",
        crs: "EPSG:7791",
        left: "0",
        top: "1",
        right: "1",
        bottom: "0",
        levels: "999999999",
        resolution: "1000",
      }),
    ).toThrow(/levels/);
  });
});
