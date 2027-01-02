import type { QueryClient } from "@tanstack/react-query";
import { getListTileMatrixSetsQueryKey } from "@/api/generated/tile-matrix-sets/tile-matrix-sets";

export function invalidateProjections(client: QueryClient, workspace: string) {
  const prefix = "/workspaces/" + workspace + "/";
  return Promise.all([
    client.invalidateQueries({ queryKey: getListTileMatrixSetsQueryKey() }),
    client.invalidateQueries({ queryKey: ["connection-probe", workspace] }),
    client.invalidateQueries({
      predicate: ({ queryKey: [path] }) =>
        typeof path === "string" &&
        (path.startsWith(prefix) ||
          path.endsWith(
            "/workspaces/" + encodeURIComponent(workspace) + "/ogc/collections",
          )),
    }),
  ]);
}
