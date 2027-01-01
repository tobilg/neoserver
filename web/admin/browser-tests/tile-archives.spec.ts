import { test, expect } from "./fixture";

test("publish a tile archive with an explicit audience and refresh or remove it", async ({
  page,
  fixture,
}) => {
  const metadata = {
    format: "application/vnd.mapbox-vector-tile",
    tile_matrix_set: "WebMercatorQuad",
    minzoom: 1,
    maxzoom: 12,
    bounds: [-4, 47, 10, 57],
    vector_layers: [
      { id: "roads", fields: { name: "String" } },
      { id: "places", fields: {} },
    ],
  };
  const service = {
    ...fixture.services[0],
    name: "city",
    type: "pmtiles",
    available: true,
  };
  let archive: Record<string, unknown> | undefined;
  await page.route("**/api/v1/workspaces/demo/services", (route) =>
    route.fulfill({
      json: { services: [{ ...service, tile_archive: archive }] },
    }),
  );
  await page.route("**/services/s1/discover-tiles", (route) =>
    route.fulfill({ json: metadata }),
  );
  await page.route("**/services/s1/tile-archive", async (route) => {
    if (route.request().method() === "DELETE") {
      archive = undefined;
      await route.fulfill({ status: 204 });
      return;
    }
    archive = {
      ...route.request().postDataJSON(),
      metadata,
      id: "a1",
      service_id: "s1",
      workspace_id: "w1",
      generation: 1,
    };
    await route.fulfill({ json: archive });
  });
  await page.route("**/services/s1/tile-archive/refresh", async (route) => {
    archive = { ...archive, generation: 2 };
    await route.fulfill({ json: archive });
  });
  await page.goto("/admin/workspaces/demo/stores");
  await page
    .getByRole("button", { name: "Publish tiles", exact: true })
    .click();
  await page.getByText("2 source layers").click();
  await expect(page.getByText("roads", { exact: true })).toBeVisible();
  const publish = page.getByRole("button", { name: "Publish archive" });
  await expect(publish).toBeDisabled();
  await page.getByRole("combobox", { name: /Audience/ }).selectOption("roles");
  await page.getByRole("checkbox", { name: "Administrator" }).check();
  await publish.click();
  await expect.poll(() => archive?.allowed_roles).toEqual(["admin"]);
  const manage = page.getByRole("button", {
    name: "Manage tiles",
    exact: true,
  });
  await manage.click();
  await page.getByRole("button", { name: "Refresh archive" }).click();
  await expect.poll(() => archive?.generation).toBe(2);
  await manage.click();
  await page.getByRole("button", { name: "Unpublish", exact: true }).click();
  await page
    .getByRole("button", { name: "Unpublish", exact: true })
    .last()
    .click();
  await expect.poll(() => archive).toBeUndefined();
});

for (const vector of [true, false]) {
  test(
    "preview " +
      (vector ? "multi-layer MVT" : "PNG") +
      " tiles without a feature collection",
    async ({ page, fixture }) => {
      const metadata = {
        format: vector ? "application/vnd.mapbox-vector-tile" : "image/png",
        tile_matrix_set: "WebMercatorQuad",
        minzoom: 0,
        maxzoom: 14,
        bounds: [-4, 47, 10, 57],
        vector_layers: vector
          ? [
              { id: "roads", fields: {} },
              { id: "places", fields: {} },
            ]
          : undefined,
      };
      const service = {
        ...fixture.services[0],
        name: "city",
        type: "mbtiles",
        enabled: true,
        available: true,
        tile_archive: {
          public_id: "base",
          title: "Basemap",
          enabled: true,
          metadata,
        },
      };
      await page.route("**/api/v1/workspaces/demo/services", (route) =>
        route.fulfill({ json: { services: [service] } }),
      );
      await page.route("**/ogc/collections", (route) =>
        route.fulfill({ json: { collections: [] } }),
      );
      let fetched = false;
      await page.route(
        "**/ogc-tiles/collections/base/tilejson.json",
        (route) => {
          fetched = true;
          return route.fulfill({
            json: {
              ...metadata,
              tiles: ["http://127.0.0.1:5178/test-tiles/{z}/{y}/{x}"],
            },
          });
        },
      );
      await page.route("**/test-tiles/**", (route) =>
        route.fulfill({ status: 204 }),
      );
      await page.goto(
        "/admin/workspaces/demo/preview?layers=base&sources=tiles",
      );
      if (vector) {
        const source = page.getByRole("combobox", {
          name: "Source layer for base",
        });
        await source.selectOption("places");
        await expect(source).toHaveValue("places");
      } else
        await expect(
          page.getByText("Raster tiles", { exact: true }),
        ).toBeVisible();
      await expect.poll(() => fetched).toBe(true);
    },
  );
}
