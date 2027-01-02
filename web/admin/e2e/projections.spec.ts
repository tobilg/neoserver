import { expect, test } from "@playwright/test";
import { apiURL, gotoConsole, readFixture, signInWithToken } from "./fixtures";

// A scoped API key is minted once for the disposable publisher.
test.use({ trace: "off", video: "off", screenshot: "off" });

test("workspace admins review a projection and restore layer inheritance", async ({
  page,
  request,
}) => {
  test.setTimeout(60000);
  const { bootstrapToken } = await readFixture();
  const name = "projections-" + Date.now();
  const headers = { Authorization: "Bearer " + bootstrapToken };
  const api = apiURL("/api/v1/workspaces");
  const root = api + "/" + name;
  const layers = root + "/services/source/layers";
  const create = async (url: string, data: object) => {
    const result = await request.post(url, { headers, data });
    expect(result.status()).toBe(201);
    return result.json();
  };
  await create(api, { name });
  await create(root + "/services", {
    name: "source",
    type: "postgis",
    enabled: true,
    connection_info: {
      host: process.env.CONSOLE_POSTGIS_HOST ?? "db",
      port: 5432,
      database: "postgis",
      user: "postgres",
      password: "postgres",
      sslmode: "disable",
      schemas: ["public"],
    },
  });
  const layer = await create(layers, {
    source_layer: "public.places",
    public_id: "places",
    enabled: true,
    target_crs: "EPSG:4326",
  });
  const { key } = await create(root + "/apikeys", {
    name: "publisher",
    owner_name: "publisher",
    role_id: "admin",
  });
  await signInWithToken(page, key);
  const workspace = "/workspaces/" + name;
  await gotoConsole(page, workspace + "/settings");
  const settings = page.getByRole("region", { name: "Workspace projections" });
  const expand = () =>
    settings.getByRole("button", { name: /Workspace projections/ }).click();
  await expand();
  const preferred = settings.getByLabel("Preferred read projection");
  await preferred.click();
  await settings.getByLabel("Search projections").fill("EPSG:3857");
  await settings.getByText("EPSG:3857", { exact: true }).click();
  await settings.getByText("Review projections").click();
  await expect(settings.getByText("Save projections")).toBeEnabled();
  await settings.getByText("Resources and exceptions").click();
  await expect(settings.getByText(/Target EPSG:4326/)).toBeVisible();
  await settings.getByText("Save projections").click();
  await expect(settings.getByText("Review projections")).toBeDisabled();
  await page.reload();
  await expand();
  await expect(preferred).toHaveText("EPSG:3857");
  await gotoConsole(page, workspace + "/layers");
  await page.getByRole("button", { name: "Edit places", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit places" });
  const target = dialog.getByLabel("Target projection (optional)");
  await expect(target).toHaveText("EPSG:4326");
  await target.click();
  await dialog.getByText("Inherit", { exact: true }).click();
  await dialog.getByText("Save publication").click();
  await expect(dialog).toBeHidden();
  const saved = await (
    await request.get(layers + "/" + layer.id, { headers })
  ).json();
  expect(saved.target_crs).toBeFalsy();
  expect(saved.projection).toMatchObject({
    origin: "workspace",
    target_srid: 3857,
  });
});
