import { describe, expect, it } from "vitest";
import {
  connectionExamples,
  featureURL,
  shellQuote,
} from "./connection-examples";

describe("client examples", () => {
  it("encodes resource paths without losing a configured base path", () => {
    expect(
      featureURL(
        "https://maps.test/geo/workspaces/Test%20Space",
        "roads/2026 & rail",
      ),
    ).toBe(
      "https://maps.test/geo/workspaces/Test%20Space/ogc/collections/roads%2F2026%20%26%20rail/items?limit=10",
    );
  });
  it.each([
    [7791, "EPSG:7791", "EPSG/0/7791"],
    [4326, "EPSG:4326", "EPSG/0/4326"],
    [4326, "OGC:CRS84", "OGC/1.3/CRS84"],
  ] as const)(
    "uses verified %s (%s) for downloads only",
    (target_srid, target_crs, suffix) => {
      const root = "https://maps.test/workspaces/demo";
      const url = featureURL(root, "roads", {
        target_srid,
        target_crs,
        read: [target_srid],
      });
      expect(new URL(url).searchParams.get("crs")).toBe(
        "http://www.opengis.net/def/crs/" + suffix,
      );
      const examples = connectionExamples(url, root, "roads");
      for (const snippet of [
        examples.curl,
        examples.javascript,
        examples.python,
      ])
        expect(snippet).toContain(url);
      expect(examples.maplibre).toContain(featureURL(root, "roads"));
      expect(examples.maplibre).not.toContain("crs=");
      expect(examples.qgis).not.toContain("crs=");
    },
  );
  it("preserves the service default when the target is unverified", () => {
    expect(
      featureURL("/geo", "roads", { target_srid: 7791, read: [3857] }),
    ).toBe(featureURL("/geo", "roads"));
  });
  it("escapes shell quotes, newlines and command substitution as literal data", () => {
    expect(shellQuote("a'b$(id)\nc")).toBe("'a'\\''b$(id)\nc'");
  });
  it("generates credential-free source for real layer URLs", () => {
    const root = "http://localhost:9000/geo/workspaces/demo";
    const url = featureURL(root, "places");
    const examples = connectionExamples(url, root, "places");
    expect(examples.curl).toContain("$NEOSRV_API_KEY");
    expect(examples.javascript).toContain("process.env.NEOSRV_API_KEY");
    expect(examples.python).toContain('os.environ["NEOSRV_API_KEY"]');
    expect(examples.qgis).toContain(`${root}/ogc/`);
    expect(examples.maplibre).toContain('fetch("/api/map-data"');
    for (const example of Object.values(examples))
      expect(example).not.toContain("nsk_");
    for (const example of [examples.curl, examples.javascript, examples.python])
      expect(example).toContain(url);
  });
});
