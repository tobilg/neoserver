import { readFileSync } from "node:fs";
import AxeBuilder from "@axe-core/playwright";
import { test, expect } from "./fixture";

const grid = JSON.parse(
  readFileSync(
    new URL(
      "../../../testing/fixtures/projections/Italy7791.json",
      import.meta.url,
    ),
    "utf8",
  ),
);

test("define a padded metre grid using the keyboard and validate before save", async ({
  page,
  fixture,
}) => {
  void fixture;
  await page.setViewportSize({ width: 390, height: 844 });
  let saved = false;
  await page.route("**/api/v1/tile-matrix-sets/validate", (route) => {
    const definition = route.request().postDataJSON();
    expect(definition.tileMatrices[2]).toEqual(grid.tileMatrices[1]);
    return route.fulfill({
      json: {
        definition,
        revision: 0,
        workspaces: [],
        active_jobs: [],
        sample_bounds: [400000, 4844000, 656000, 5100000],
      },
    });
  });
  await page.route("**/api/v1/tile-matrix-sets/Italy7791?*", (route) => {
    expect(route.request().method()).toBe("PUT");
    expect(new URL(route.request().url()).searchParams.get("revision")).toBe(
      "0",
    );
    saved = true;
    return route.fulfill({ json: {} });
  });
  await page.goto("/admin/tile-matrix-sets");
  await page.getByText("Add custom set").press("Enter");
  const dialog = page.getByRole("dialog");
  for (const [label, value] of Object.entries({
    "Grid ID": "Italy7791",
    "CRS code or URI": "EPSG:7791",
    "Left X": "400000",
    "Top Y": "5100000",
    "Right X": "655999",
    "Bottom Y": "4844001",
    "Initial resolution (m/pixel)": "1000",
    "Number of levels": "3",
  }))
    await dialog.getByLabel(label, { exact: true }).fill(value);
  await expect(dialog.getByText("Save grid")).toBeDisabled();
  await dialog.getByText("Validate grid").press("Enter");
  await expect(dialog.getByText(/Validated Italy7791/)).toBeVisible();
  await expect(dialog).toBeInViewport();
  expect(
    (
      await new AxeBuilder({ page })
        .include('[role="dialog"]')
        .withTags(["wcag2a", "wcag2aa", "wcag21aa"])
        .analyze()
    ).violations,
  ).toEqual([]);
  await dialog.getByText("Save grid").press("Enter");
  await expect.poll(() => saved).toBe(true);
});

test("inspect sparse regional levels and neighbor URLs outside the web map", async ({
  page,
  fixture,
}) => {
  void fixture;
  await page.route("**/api/v1/workspaces/demo/tile-matrix-sets", (route) =>
    route.fulfill({ json: { tile_matrix_sets: [grid] } }),
  );
  await page.route(
    "**/workspaces/demo/ogc-tiles/collections/roads/map/tiles/Italy7791/**",
    (route) =>
      route.fulfill({
        contentType: "image/png",
        body: Buffer.from(
          "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
          "base64",
        ),
      }),
  );
  await page.goto("/admin/workspaces/demo/preview");
  await page
    .getByRole("combobox", { name: "Level", exact: true })
    .selectOption("2");
  await page.getByLabel("Row", { exact: true }).fill("1");
  await page.getByLabel("Column", { exact: true }).fill("1");
  await expect(
    page.getByText(/Tile footprint 464000, 4972000, 528000, 5036000/),
  ).toBeVisible();
  await expect(page.getByAltText("Map tile Italy7791 2/1/1")).toBeVisible();
  await expect(page.getByAltText("Map tile Italy7791 2/1/2")).toBeVisible();
  await expect(
    page.getByRole("link", { name: /Italy7791\/2\/1\/1/ }),
  ).toHaveAttribute("href", /map\/tiles\/Italy7791\/2\/1\/1\?f=png$/);
});

test("seed only published levels and pin the estimate revisions", async ({
  page,
  fixture,
}) => {
  await page.route("**/api/v1/workspaces/demo/tile-matrix-sets", (route) =>
    route.fulfill({ json: { tile_matrix_sets: [grid] } }),
  );
  await page.route(
    "**/api/v1/workspaces/demo/tile-cache/jobs/estimate",
    (route) =>
      route.fulfill({
        json: {
          total_tiles: 17,
          bounds: [400000, 4844000, 656000, 5100000],
          levels: [
            { zoom: 0, tiles: 1 },
            { zoom: 2, tiles: 16 },
          ],
          grid_digest: "digest",
          transform_revision: "revision",
        },
      }),
  );
  await page.goto("/admin/workspaces/demo/tile-cache");
  await page.getByText("New job").click();
  await page.getByLabel("Resource", { exact: true }).selectOption("roads");
  await page.getByLabel(/Tile matrix set/i).selectOption("Italy7791");
  await expect(page.getByLabel("Maximum zoom").locator("option")).toHaveText([
    "0",
    "2",
  ]);
  await page.getByText("Estimate tiles").click();
  await expect(page.getByText(/17 tiles/)).toBeVisible();
  expect(fixture.tileJobs).toHaveLength(0);
  await page.getByText("Start job").click();
  await expect
    .poll(() => fixture.tileJobs[0])
    .toMatchObject({
      grid_digest: "digest",
      transform_revision: "revision",
      min_zoom: 0,
      max_zoom: 2,
    });
});

test("referenced grid replacement requires explicit review and a checked revision", async ({
  page,
  fixture,
}) => {
  void fixture;
  let saved = "";
  await page.route("**/api/v1/tile-matrix-sets", (route) =>
    route.fulfill({
      json: { tile_matrix_sets: [{ id: grid.id, built_in: false }] },
    }),
  );
  await page.route("**/api/v1/tile-matrix-sets/Italy7791*", (route) => {
    if (route.request().method() === "PUT") saved = route.request().url();
    return route.fulfill({ json: { definition: grid, revision: 8 } });
  });
  await page.route("**/api/v1/tile-matrix-sets/validate", (route) =>
    route.fulfill({
      json: {
        definition: grid,
        workspaces: ["demo"],
        revision: 8,
        impact_token: "reviewed",
        active_jobs: [],
        sample_bounds: [400000, 4844000, 656000, 5100000],
      },
    }),
  );
  await page.goto("/admin/tile-matrix-sets");
  await page.getByRole("button", { name: "Edit Italy7791" }).click();
  await page.getByText("Validate grid").click();
  await expect(page.getByText(/Used by demo/)).toBeVisible();
  await expect(page.getByText("Save grid")).toBeDisabled();
  await page.getByLabel("Replace the grid in these workspaces").check();
  await page.getByText("Save grid").click();
  await expect
    .poll(() => saved)
    .toContain("revision=8&confirm_in_use=true&impact_token=reviewed");
});

test("workspace changes survive failed validation and save only reviewed settings", async ({
  page,
  fixture,
}) => {
  void fixture;
  const current = { revision: 12, total: 0, resources: [], issues: 0 };
  let failed = false;
  const saved: unknown[] = [];
  await page.route(
    "**/api/v1/workspaces/demo/settings/projections**",
    (route) => {
      const request = route.request();
      if (request.method() === "POST" && !failed) {
        failed = true;
        return route.fulfill({
          status: 422,
          json: { message: "Check the source CRS" },
        });
      }
      if (request.method() === "PUT") saved.push(request.postDataJSON());
      return route.fulfill({ json: current });
    },
  );
  await page.route("**/api/v1/workspaces/demo/projections?*", (route) =>
    route.fulfill({
      json: {
        items: [
          { code: "EPSG:7791", name: "RDN2008", area: "Italy", unit: "metre" },
        ],
      },
    }),
  );
  await page.goto("/admin/workspaces/demo/settings");
  await page.getByRole("button", { name: /Workspace projections/ }).click();
  await page.getByText("Add read projection").press("Enter");
  await page.getByRole("button", { name: /EPSG:7791/ }).press("Enter");
  await page.getByText("Review projections").click();
  await expect(page.getByText("Check the source CRS")).toBeVisible();
  await expect(page.getByLabel("Remove EPSG:7791")).toBeVisible();
  expect(saved).toHaveLength(0);
  await page.getByText("Review projections").click();
  await page.getByText("Save projections").click();
  await expect
    .poll(() => saved)
    .toEqual([{ revision: 12, additional_read_crs: ["EPSG:7791"] }]);
});

test("workspace admins choose a global grid and keep WCS allowlist entries", async ({
  page,
  fixture,
}) => {
  fixture.identity = {
    authenticated: true,
    principal: "editor",
    subject: "editor",
    auth_method: "jwt",
    super_admin: false,
    console_access: true,
    capabilities: {},
    workspaces: [
      { id: "w1", name: "demo", role: "admin", console_access: true },
    ],
  };
  fixture.settings.wcs = {
    enabled: true,
    public: false,
    extensions: ["crs"],
    allowed_output_crs: ["EPSG:4326"],
    allowed_subsetting_crs: ["EPSG:3857"],
  };
  fixture.settings["ogc-tiles"] = {
    enabled: true,
    settings: {
      tile_matrix_sets: ["WebMercatorQuad"],
      map_tiles: { enabled: true, formats: ["image/png"] },
      vector_tiles: { enabled: false },
      cache_enabled: true,
    },
  };
  await page.route(
    "**/api/v1/workspaces/demo/tile-matrix-sets?available=true",
    (route) => route.fulfill({ json: { tile_matrix_sets: [grid] } }),
  );
  await page.route("**/api/v1/workspaces/demo/projections?*", (route) =>
    route.fulfill({
      json: {
        items: [
          { code: "EPSG:7791", name: "RDN2008", area: "Italy", unit: "metre" },
        ],
      },
    }),
  );
  await page.goto("/admin/workspaces/demo/settings");
  await page.getByText("Configure OGC API – Tiles", { exact: true }).click();
  const section = page.getByRole("region", { name: "OGC API – Tiles" });
  await expect(section.getByText("Add grid")).toHaveCount(0);
  await section.getByRole("checkbox", { name: /Italy7791/ }).check();
  await section.getByText("Save settings", { exact: true }).click();
  await expect
    .poll(() => fixture.settings["ogc-tiles"].settings)
    .toMatchObject({ tile_matrix_sets: ["WebMercatorQuad", "Italy7791"] });
  await page
    .getByText("Configure Web Coverage Service (WCS)", { exact: true })
    .click();
  const wcs = page.getByRole("region", { name: "Web Coverage Service (WCS)" });
  await wcs.getByText("Add output projection").click();
  await wcs.getByRole("button", { name: /EPSG:7791/ }).click();
  await wcs.getByText("Save settings", { exact: true }).click();
  await expect
    .poll(() => fixture.settings.wcs)
    .toMatchObject({
      allowed_output_crs: ["EPSG:4326", "EPSG:7791"],
      allowed_subsetting_crs: ["EPSG:3857"],
    });
});

test("source projection uses native metadata even if the default is geographic", async ({
  page,
  fixture,
}) => {
  await page.route("**/api/v1/workspaces/demo/projections?*", (route) =>
    route.fulfill({ json: { items: [] } }),
  );
  await page.route("**/api/v1/workspaces/demo/settings/projections*", (route) =>
    route.fulfill({
      json: { revision: 1, total: 0, resources: [], issues: 0 },
    }),
  );
  Object.assign(fixture.layer, {
    crs_default: 4326,
    projection: { native_srid: 25832 },
  });
  await page.goto("/admin/workspaces/demo/layers");
  await page.getByRole("button", { name: "Actions for roads" }).click();
  await page.getByRole("menuitem", { name: "Edit publication" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit roads" });
  await expect(
    dialog.getByText("Source CRS EPSG:25832", { exact: true }),
  ).toBeVisible();
  await dialog.getByLabel("Target projection (optional)").click();
  await dialog
    .getByRole("button", { name: "Use source CRS · EPSG:25832" })
    .click();
  await dialog.getByRole("button", { name: "Save publication" }).click();
  await expect(dialog).toBeHidden();
  expect(fixture.layer).toMatchObject({
    target_crs: "EPSG:25832",
    crs_default: 4326,
  });
});
