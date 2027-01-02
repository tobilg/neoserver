import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { renderScreen } from "@/test/render";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SettingsPage } from "./SettingsPage";

const { apiFetchMock } = vi.hoisted(() => ({
  apiFetchMock: vi.fn(),
}));

vi.mock("@/api/client", () => ({
  apiFetch: apiFetchMock,
  jsonBody: (value: unknown) => JSON.stringify(value),
}));

vi.mock("@/auth/auth-context", () => ({
  useAuth: () => ({
    config: {
      services: {
        ogcapi: true,
        wms: true,
        wfs: true,
        wcs: false,
        wmts: true,
        tiles: true,
      },
    },
  }),
}));

function renderPage() {
  return renderScreen(<SettingsPage />, {
    path: "/workspaces/:ws/settings",
    entry: "/workspaces/Test/settings",
  });
}

describe("SettingsPage", () => {
  afterEach(cleanup);

  beforeEach(() => {
    apiFetchMock.mockReset();
    apiFetchMock.mockImplementation(
      async (endpoint: string, options?: RequestInit) => {
        if (options?.method === "PUT") {
          return JSON.parse(String(options.body)) as Record<string, unknown>;
        }
        if (endpoint.endsWith("/layer-groups"))
          return {
            layer_groups: [
              {
                id: "map-id",
                public_id: "map",
                title: "Curated map",
                enabled: true,
              },
              {
                id: "disabled-id",
                public_id: "old",
                title: "Old map",
                enabled: false,
              },
            ],
          };
        if (endpoint.endsWith("/ogc-tiles"))
          return {
            enabled: true,
            public: true,
            settings: {
              dataset_map_layer_group_id: "",
              tile_matrix_sets: ["WebMercatorQuad"],
              vector_tiles: { enabled: false },
              map_tiles: { enabled: true, formats: ["image/png"] },
              cache_enabled: true,
            },
          };
        return {
          enabled: false,
          title: endpoint.endsWith("/wms") ? "Test maps" : "",
        };
      },
    );
  });

  it("enables a service with a switch while preserving its other settings", async () => {
    renderPage();

    const wms = await screen.findByRole("switch", {
      name: "Enable Web Map Service (WMS)",
    });
    expect(wms).not.toBeChecked();
    fireEvent.click(wms);

    await waitFor(() =>
      expect(apiFetchMock).toHaveBeenCalledWith(
        "/workspaces/Test/settings/wms",
        expect.objectContaining({
          method: "PUT",
          body: JSON.stringify({
            enabled: true,
            title: "Test maps",
          }),
        }),
      ),
    );
    expect(wms).toBeChecked();
  });

  it("explains and locks services disabled at server level", async () => {
    renderPage();

    const wcs = await screen.findByRole("switch", {
      name: "Enable Web Coverage Service (WCS)",
    });
    expect(wcs).toBeDisabled();
    expect(screen.getByText("NEOSRV_WCS_ENABLED=true")).toBeInTheDocument();
  });
  it("selects and explicitly clears the workspace map without losing tile settings", async () => {
    renderPage();
    const region = await screen.findByRole("region", {
      name: "OGC API – Tiles",
    });
    fireEvent.click(
      await within(region).findByText("Configure OGC API – Tiles"),
    );
    const select = await within(region).findByRole("combobox", {
      name: "Workspace map",
    });
    await within(select).findByRole("option", { name: "Curated map" });
    expect(
      within(select).getByRole("option", { name: "Old map (disabled)" }),
    ).toBeInTheDocument();
    fireEvent.change(select, { target: { value: "map-id" } });
    fireEvent.click(within(region).getByRole("button", { name: /Save/ }));
    await waitFor(() =>
      expect(apiFetchMock).toHaveBeenCalledWith(
        "/workspaces/Test/settings/ogc-tiles",
        expect.objectContaining({
          method: "PUT",
          body: expect.stringContaining(
            '"dataset_map_layer_group_id":"map-id"',
          ),
        }),
      ),
    );
    await waitFor(() =>
      expect(
        within(region).queryByText(/unsaved changes/),
      ).not.toBeInTheDocument(),
    );
    fireEvent.change(select, { target: { value: "" } });
    fireEvent.click(within(region).getByRole("button", { name: /Save/ }));
    await waitFor(() =>
      expect(apiFetchMock).toHaveBeenCalledWith(
        "/workspaces/Test/settings/ogc-tiles",
        expect.objectContaining({
          method: "PUT",
          body: expect.stringContaining('"dataset_map_layer_group_id":""'),
        }),
      ),
    );
    const calls = apiFetchMock.mock.calls.filter(
      ([url, options]) =>
        url.endsWith("/ogc-tiles") && options?.method === "PUT",
    );
    for (const [, options] of calls) {
      const saved = JSON.parse(options.body);
      expect(saved.settings.map_tiles.formats).toEqual(["image/png"]);
      expect(saved.settings.cache_enabled).toBe(true);
    }
  });

  it("keeps the selected map draft when saving fails", async () => {
    const implementation = apiFetchMock.getMockImplementation()!;
    apiFetchMock.mockImplementation(async (url, options) => {
      if (url.endsWith("/ogc-tiles") && options?.method === "PUT")
        throw new Error("Selected group is being deleted");
      return implementation(url, options);
    });
    renderPage();
    const region = await screen.findByRole("region", {
      name: "OGC API – Tiles",
    });
    fireEvent.click(
      await within(region).findByText("Configure OGC API – Tiles"),
    );
    const select = await within(region).findByRole("combobox", {
      name: "Workspace map",
    });
    await within(select).findByRole("option", { name: "Curated map" });
    fireEvent.change(select, { target: { value: "map-id" } });
    fireEvent.click(within(region).getByRole("button", { name: /Save/ }));
    expect(
      await within(region).findByText(/Selected group is being deleted/),
    ).toBeInTheDocument();
    expect(select).toHaveValue("map-id");
  });

  it.each(["save", "cancel", "stale", "page"])(
    "reviews a projection change and can %s",
    async (action) => {
      const current = {
        revision: 12,
        total: action === "page" ? 201 : 102,
        resources: [],
        issues: 0,
        resource_overrides: [
          { kind: "layer", id: "a", additional_read_crs: [] },
        ],
      };
      const writes: unknown[] = [];
      let cancelled = false;
      apiFetchMock.mockImplementation(
        async (path: string, opts?: RequestInit) => {
          if (path.includes("/projections?") && !path.includes("/settings/"))
            return {
              items: path.includes("7791")
                ? [
                    {
                      code: "EPSG:7791",
                      name: "RDN2008",
                      unit: "metre",
                      area: "Italy",
                    },
                  ]
                : [],
            };
          if (path.includes("/validate?"))
            return { id: "test", status: "running" };
          if (path.includes("/validations/test")) {
            if (opts?.method === "DELETE") {
              cancelled = true;
              return;
            }
            if (action === "page")
              return {
                ...current,
                blocking_issues: 1,
                issues: 1,
                resources: path.includes("offset=200")
                  ? [
                      {
                        id: "tail",
                        kind: "layer",
                        public_id: "last layer",
                        plan: {
                          issues: [
                            {
                              code: "unavailable",
                              operation: "write",
                              message: "Cannot verify write.",
                            },
                          ],
                        },
                      },
                    ]
                  : [],
              };
            return current;
          }
          if (opts?.method === "PUT") {
            writes.push(JSON.parse(String(opts.body)));
            if (action === "stale")
              throw Object.assign(new Error("Catalog changed"), {
                status: 409,
              });
          }
          if (path.includes("/settings/projections")) return current;
          return { enabled: false };
        },
      );
      renderPage();
      expect(
        apiFetchMock.mock.calls.some(([path]) =>
          path.includes("/settings/projections"),
        ),
      ).toBe(false);
      fireEvent.click(screen.getByText(/Workspace projections/));
      fireEvent.click(await screen.findByText("Add read projection"));
      fireEvent.change(screen.getByLabelText("Search projections"), {
        target: { value: "7791" },
      });
      fireEvent.click(await screen.findByText("EPSG:7791"));
      fireEvent.click(screen.getByText("Review projections"));
      if (action === "page") {
        expect(
          await screen.findByText(
            "Save with exceptions",
            {},
            { timeout: 2500 },
          ),
        ).toBeDisabled();
        fireEvent.click(screen.getByText("Next resources"));
        expect(await screen.findByText("last layer")).toBeVisible();
        expect(screen.getByText("Save with exceptions")).toBeDisabled();
        expect(cancelled).toBe(false);
        expect(
          apiFetchMock.mock.calls.filter(([path]) =>
            path.includes("/validate?"),
          ),
        ).toHaveLength(1);
        expect(writes).toHaveLength(0);
      } else if (action === "cancel") {
        fireEvent.click(await screen.findByText("Cancel validation"));
        await waitFor(() => expect(cancelled).toBe(true));
        expect(writes).toHaveLength(0);
      } else {
        fireEvent.click(
          await screen.findByText("Save projections", {}, { timeout: 2500 }),
        );
        await waitFor(() =>
          expect(writes).toEqual([
            {
              revision: 12,
              resource_overrides: current.resource_overrides,
              additional_read_crs: ["EPSG:7791"],
            },
          ]),
        );
        if (action === "stale") {
          expect(
            await screen.findByText("Reload current settings"),
          ).toBeVisible();
          expect(screen.getByLabelText("Remove EPSG:7791")).toBeVisible();
        }
      }
    },
  );
});
