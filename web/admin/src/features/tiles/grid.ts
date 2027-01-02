import type {
  ProjectionPlan,
  TileMatrix,
  TileMatrixSetDefinition,
} from "@/api/generated/models";

export const fields = {
  id: "Grid ID",
  title: "Title",
  crs: "CRS code or URI",
  left: "Left X",
  top: "Top Y",
  right: "Right X",
  bottom: "Bottom Y",
  resolution: "Initial resolution (m/pixel)",
  levels: "Number of levels",
};

export function regularGrid(
  values: Record<string, string>,
): TileMatrixSetDefinition {
  const { id, title, crs } = values;
  const [left, top, right, bottom, resolution, levels] = [
    "left",
    "top",
    "right",
    "bottom",
    "resolution",
    "levels",
  ].map((key) => (values[key]?.trim() ? Number(values[key]) : NaN));
  if (!id?.trim() || !crs?.trim()) throw Error("Enter a grid ID and CRS.");
  if (
    ![left, top, right, bottom].every(Number.isFinite) ||
    right <= left ||
    top <= bottom
  )
    throw Error(
      "Enter an extent with right greater than left and top greater than bottom.",
    );
  if (
    !Number.isFinite(resolution) ||
    resolution <= 0 ||
    !Number.isInteger(levels) ||
    levels < 1 ||
    levels > 25
  )
    throw Error("Enter a positive resolution and 1 to 25 levels.");
  const tileMatrices = Array.from({ length: levels }, (_, index) => {
    const cellSize = resolution / 2 ** index;
    const matrixWidth = Math.ceil((right - left) / (256 * cellSize));
    const matrixHeight = Math.ceil((top - bottom) / (256 * cellSize));
    if (
      !Number.isSafeInteger(matrixWidth * matrixHeight) ||
      matrixWidth < 1 ||
      matrixHeight < 1
    )
      throw Error("Reduce the level count or increase the initial resolution.");
    return {
      id: String(index),
      pointOfOrigin: [left, top],
      cornerOfOrigin: "topLeft",
      cellSize,
      scaleDenominator: cellSize / 0.00028,
      matrixWidth,
      matrixHeight,
      tileWidth: 256,
      tileHeight: 256,
    };
  });
  return {
    id: id.trim(),
    title: title?.trim() || id.trim(),
    crs: crs.trim(),
    orderedAxes: ["E", "N"],
    boundingBox: { lowerCorner: [left, bottom], upperCorner: [right, top] },
    tileMatrices,
  };
}

export function footprint(
  matrix: TileMatrix,
  row: number,
  column: number,
  width = 1,
  height = 1,
) {
  const [x, y] = matrix.pointOfOrigin;
  const dx = matrix.cellSize * matrix.tileWidth,
    dy = matrix.cellSize * matrix.tileHeight;
  return [
    x + column * dx,
    y - (row + height) * dy,
    x + (column + width) * dx,
    y - row * dy,
  ];
}

// A read target alone does not grant grid access. The two built-in
// projections are supported implicitly and omitted from plan.grids.
export function preferredGrid(
  grids: TileMatrixSetDefinition[],
  plan?: ProjectionPlan,
) {
  const srid = plan?.target_srid;
  if (!srid || !plan.read?.includes(srid)) return;
  if (srid !== 3857 && srid !== 4326 && !plan.grids?.includes(srid)) return;
  const matches = grids.filter((grid) =>
    srid === 4326
      ? grid.id === "WorldCRS84Quad"
      : grid.crs === "EPSG:" + srid || grid.crs.endsWith("/EPSG/0/" + srid),
  );
  return matches.length === 1 ? matches[0] : undefined;
}
