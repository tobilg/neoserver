import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { NativeSelect } from "@/components/NativeSelect";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { QueryError } from "@/components/QueryError";
import type {
  TileMatrixSetDefinition,
  ProjectionPlan,
} from "@/api/generated/models";
import { footprint, preferredGrid } from "@/features/tiles/grid";

function VectorSummary({ url }: { url: string }) {
  const query = useQuery({
    queryKey: ["mvt-preview", url],
    retry: false,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const response = await fetch(url, { signal, credentials: "same-origin" });
      if (!response.ok)
        throw Error("Tile request failed (" + response.status + ")");
      const data = await response.arrayBuffer();
      if (data.byteLength > 10 * 1024 * 1024)
        throw Error("This tile is too large to inspect.");
      const [{ VectorTile }, { PbfReader }] = await Promise.all([
        import("@mapbox/vector-tile"),
        import("pbf"),
      ]);
      const tile = new VectorTile(new PbfReader(new Uint8Array(data)));
      return Object.values(tile.layers).map((layer) => {
        const counts = [0, 0, 0, 0];
        for (let i = 0; i < layer.length; i++) counts[layer.feature(i).type]++;
        return (
          layer.name +
          " · " +
          counts[1] +
          " points · " +
          counts[2] +
          " lines · " +
          counts[3] +
          " polygons"
        );
      });
    },
  });
  return (
    <>
      <QueryError
        error={query.error}
        retry={query.refetch}
        context="Cannot decode vector tile"
      />
      <p role="status">
        {query.isLoading
          ? "Reading vector tile…"
          : query.data?.join(" / ") || (!query.error && "Empty tile")}
      </p>
    </>
  );
}

function RasterTile({ url, alt }: { url: string; alt: string }) {
  const [failed, setFailed] = useState(false);
  return failed ? (
    <p role="alert">
      {alt} unavailable. Check map tile settings and layer permissions.
    </p>
  ) : (
    <img
      width={256}
      height={256}
      className="max-w-full border"
      src={url}
      alt={alt}
      onError={() => setFailed(true)}
    />
  );
}

export function TileInspector({
  grids,
  resources,
  root,
  wmts,
  selected,
}: {
  grids: TileMatrixSetDefinition[];
  resources: { public_id: string; kind: string; projection?: ProjectionPlan }[];
  root: string;
  wmts: boolean;
  selected?: string;
}) {
  const [open, setOpen] = useState(
    !grids.some((grid) => grid.id === "WebMercatorQuad"),
  );
  const [gridID, setGrid] = useState("");
  const [resourceID, setResource] = useState<string>();
  const [level, setLevel] = useState("");
  const [row, setRow] = useState("0");
  const [column, setColumn] = useState("0");
  const [vector, setVector] = useState(false);

  const layer =
    resources.find(
      (resource) => resource.public_id === (resourceID ?? selected),
    ) ?? resources[0];
  const grid =
    grids.find((grid) => grid.id === gridID) ??
    preferredGrid(grids, layer?.projection) ??
    grids[0];
  if (!grid || !layer) return null;
  const matrix =
    grid.tileMatrices.find((item) => item.id === level) ?? grid.tileMatrices[0];
  if (!matrix) return null;
  const mvt = vector && layer.kind === "feature";
  const r = Number(row),
    c = Number(column);
  const valid =
    row !== "" &&
    column !== "" &&
    Number.isInteger(r) &&
    Number.isInteger(c) &&
    r >= 0 &&
    c >= 0 &&
    r < matrix.matrixHeight &&
    c < matrix.matrixWidth;
  const nextCol =
    matrix.matrixWidth > 1 ? (c + 1 < matrix.matrixWidth ? c + 1 : c - 1) : c;
  const nextRow =
    nextCol === c && matrix.matrixHeight > 1
      ? r + 1 < matrix.matrixHeight
        ? r + 1
        : r - 1
      : r;
  const endpoint = location.origin + root;
  const url = (y: number, x: number) =>
    endpoint +
    "/ogc-tiles/collections/" +
    encodeURIComponent(layer.public_id) +
    (mvt ? "" : "/map") +
    "/tiles/" +
    encodeURIComponent(grid.id) +
    "/" +
    matrix.id +
    "/" +
    y +
    "/" +
    x +
    (mvt ? "" : "?f=png");
  const links = [["OGC API Tiles", url(r, c)]];
  if (wmts)
    links.push([
      "WMTS",
      endpoint +
        "/wmts?" +
        new URLSearchParams({
          SERVICE: "WMTS",
          REQUEST: "GetTile",
          VERSION: "1.0.0",
          LAYER: layer.public_id,
          STYLE: "default",
          FORMAT: mvt ? "application/vnd.mapbox-vector-tile" : "image/png",
          TILEMATRIXSET: grid.id,
          TILEMATRIX: matrix.id,
          TILEROW: row,
          TILECOL: column,
        }),
    ]);
  return (
    <details
      className="mb-4 space-y-3 rounded-lg border p-4 text-sm"
      open={open}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="cursor-pointer font-medium">
        Regional tile inspector
      </summary>
      <p>
        These are native grid tiles. The web map below uses Web Mercator
        separately.
      </p>
      <div className="flex flex-wrap gap-3">
        <label className="grid min-w-0 gap-1">
          Grid
          <NativeSelect
            value={grid.id}
            onChange={(event) => {
              setGrid(event.target.value);
              setLevel("");
              setRow("0");
              setColumn("0");
            }}
          >
            {grids.map((grid) => (
              <option key={grid.id}>{grid.id}</option>
            ))}
          </NativeSelect>
        </label>
        <label className="grid min-w-0 gap-1">
          Publication
          <NativeSelect
            value={layer.public_id}
            onChange={(event) => setResource(event.target.value)}
          >
            {resources.map((item) => (
              <option key={item.public_id}>{item.public_id}</option>
            ))}
          </NativeSelect>
        </label>
        <label className="grid gap-1">
          Level
          <NativeSelect
            value={matrix.id}
            onChange={(event) => {
              setGrid(grid.id);
              setLevel(event.target.value);
              setRow("0");
              setColumn("0");
            }}
          >
            {grid.tileMatrices.map((level) => (
              <option key={level.id}>{level.id}</option>
            ))}
          </NativeSelect>
        </label>
        <label>
          Row
          <Input
            className="w-24"
            type="number"
            min={0}
            max={matrix.matrixHeight - 1}
            value={row}
            onChange={(e) => {
              setGrid(grid.id);
              setRow(e.target.value);
            }}
          />
        </label>
        <label>
          Column
          <Input
            className="w-24"
            type="number"
            min={0}
            max={matrix.matrixWidth - 1}
            value={column}
            onChange={(e) => {
              setGrid(grid.id);
              setColumn(e.target.value);
            }}
          />
        </label>
        {layer.kind === "feature" && (
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={mvt}
              onChange={(e) => setVector(e.target.checked)}
            />
            Vector tile (MVT)
          </label>
        )}
      </div>
      {open &&
        (!valid ? (
          <p role="alert">
            Use rows 0 to {matrix.matrixHeight - 1} and columns 0 to{" "}
            {matrix.matrixWidth - 1}.
          </p>
        ) : (
          <>
            <p className="break-all">
              {grid.crs} · Tile footprint {footprint(matrix, r, c).join(", ")}
            </p>
            <div className="flex flex-wrap gap-3">
              {[
                [r, c],
                ...(nextRow !== r || nextCol !== c ? [[nextRow, nextCol]] : []),
              ].map(([y, x], index) => (
                <figure key={url(y, x)} className="min-w-0">
                  <figcaption>
                    {index ? "Neighbor" : "Selected"} · row {y}, column {x}
                  </figcaption>
                  {mvt ? (
                    <VectorSummary url={url(y, x)} />
                  ) : (
                    <RasterTile
                      alt={
                        "Map tile " +
                        grid.id +
                        " " +
                        matrix.id +
                        "/" +
                        y +
                        "/" +
                        x
                      }
                      url={url(y, x)}
                    />
                  )}
                </figure>
              ))}
            </div>
            {links.map(([title, href]) => (
              <div key={title} className="flex flex-wrap items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(href);
                      toast.success("Tile URL copied");
                    } catch {
                      toast.error("Copy the tile link manually");
                    }
                  }}
                >
                  Copy {title} URL
                </Button>
                <a
                  target="_blank"
                  rel="noreferrer"
                  className="min-w-0 flex-1 text-xs break-all underline"
                  href={href}
                >
                  {href}
                </a>
              </div>
            ))}
          </>
        ))}
    </details>
  );
}
