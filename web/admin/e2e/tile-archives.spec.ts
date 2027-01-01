import { expect, test } from "@playwright/test";
import { apiURL, gotoConsole, readFixture, signInWithToken } from "./fixtures";

test("workspace admin publishes, previews and withdraws a restricted PMTiles store", async ({
  page,
  request,
}) => {
  test.setTimeout(90000);
  const { workspaceAdminKey, viewerKey, workspace } = await readFixture();
  const headers = { "X-API-Key": workspaceAdminKey };
  const settings = apiURL(`/api/v1/workspaces/${workspace}/settings/ogc-tiles`);
  const before = await (await request.get(settings, { headers })).json();
  const saved = await request.put(settings, {
    headers,
    data: { ...before, enabled: true, public: true },
  });
  expect(saved.ok(), await saved.text()).toBe(true);
  const name = `archive-${Date.now()}`;
  const root = `/workspaces/${workspace}`;
  const url = apiURL(
    `${root}/ogc-tiles/collections/${name}/tiles/WebMercatorQuad/4/5/8`,
  );
  await signInWithToken(page, workspaceAdminKey);
  await gotoConsole(page, root + "/stores");
  await page.getByRole("button", { name: "Add store" }).click();
  await page.getByLabel("Source type").click();
  await page.getByRole("option", { name: "PMTiles", exact: true }).click();
  await page.getByLabel("Store name").fill(name);
  await page
    .getByLabel(/PMTiles path/)
    .fill("/data/sources/archives/sample.pmtiles");
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByText(/Connected in/)).toBeVisible();
  await page.getByRole("button", { name: "Add store" }).last().click();
  const row = page.getByRole("row", { name: new RegExp(name) });
  await row.getByRole("button", { name: "Publish tiles" }).click();
  await expect(page.getByText("2 source layers")).toBeVisible();
  await page.getByRole("combobox", { name: /Audience/ }).selectOption("roles");
  await page.getByRole("checkbox", { name: /^admin/i }).check();
  await page.getByRole("button", { name: "Publish archive" }).click();
  const manage = row.getByRole("button", { name: "Manage tiles" });
  await expect(manage).toBeVisible();
  const tile = await request.get(url, { headers });
  expect(tile.status()).toBe(200);
  expect((await tile.body()).includes("roads")).toBe(true);
  expect(
    (await request.get(url, { headers: { "X-API-Key": viewerKey } })).status(),
  ).toBe(404);
  await manage.click();
  await page.getByRole("link", { name: "Preview tiles" }).click();
  await expect(
    page.getByRole("option", { name: "roads", exact: true }),
  ).toBeAttached();
  await gotoConsole(page, root + "/stores");
  await manage.click();
  await page.getByRole("button", { name: "Refresh archive" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();
  await manage.click();
  await page.getByRole("button", { name: "Unpublish", exact: true }).click();
  await page
    .getByRole("button", { name: "Unpublish", exact: true })
    .last()
    .click();
  await expect(
    row.getByRole("button", { name: "Publish tiles" }),
  ).toBeVisible();
  expect((await request.get(url, { headers })).status()).toBe(404);
  await request.put(settings, { headers, data: before });
});
