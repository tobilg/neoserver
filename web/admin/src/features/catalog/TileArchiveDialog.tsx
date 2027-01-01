import { useState } from "react";
import { Link } from "react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  createTileArchive,
  deleteTileArchive,
  discoverTiles,
  refreshTileArchive,
  updateTileArchive,
} from "@/api/generated/tile-archives/tile-archives";
import { useListWorkspaceRoles } from "@/api/generated/roles/roles";
import type { Service, TileArchiveInput } from "@/api/generated/models";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogFooter,
  DialogTrigger,
} from "@/components/AppDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/NativeSelect";
import { QueryError } from "@/components/QueryError";
import { confirmDiscard, confirmAction } from "@/lib/confirm";

type Props = {
  workspace: string;
  service: Service;
  refresh: () => void | Promise<unknown>;
  onDirty: (dirty: boolean) => void;
};

export function TileArchiveDialog(props: Props) {
  const [open, setOpen] = useState(false);
  const [dirty, setDirty] = useState(false);
  function mark(value: boolean) {
    setDirty(value);
    props.onDirty(value);
  }
  function close() {
    mark(false);
    setOpen(false);
  }
  return (
    <Dialog
      open={open}
      onOpenChange={async (next) => {
        if (next) setOpen(true);
        else if (!dirty || (await confirmDiscard("Discard archive changes?")))
          close();
      }}
    >
      <DialogTrigger asChild>
        <Button size="sm" variant="outline">
          {props.service.tile_archive ? "Manage tiles" : "Publish tiles"}
        </Button>
      </DialogTrigger>
      {open && (
        <ArchiveForm {...props} onDirty={mark} dirty={dirty} close={close} />
      )}
    </Dialog>
  );
}

function ArchiveForm({
  workspace,
  service,
  refresh,
  onDirty,
  dirty,
  close,
}: Props & { dirty: boolean; close: () => void }) {
  const pub = service.tile_archive;
  const [form, setForm] = useState<TileArchiveInput>({
    public_id: pub?.public_id ?? service.name.replace(/[^\w.-]/g, "_"),
    title: pub?.title ?? service.name,
    description: pub?.description ?? "",
    enabled: pub?.enabled ?? true,
    public: pub?.public ?? false,
    allowed_roles: pub?.allowed_roles ?? [],
  });
  const [audience, setAudience] = useState(
    !pub
      ? ""
      : pub.public
        ? "public"
        : pub.allowed_roles.length
          ? "roles"
          : "inherit",
  );
  const roles = useListWorkspaceRoles(workspace);
  const inspection = useQuery({
    queryKey: ["archive-inspect", workspace, service.id],
    queryFn: () => discoverTiles(workspace, service.id),
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
    enabled: service.enabled,
  });
  const metadata = inspection.data ?? pub?.metadata;
  const action = useMutation({
    mutationFn: async (op: "save" | "remove" | "refresh") => {
      if (op === "remove") await deleteTileArchive(workspace, service.id);
      else if (op === "refresh")
        await refreshTileArchive(workspace, service.id);
      else {
        const body = {
          ...form,
          public: audience === "public",
          allowed_roles: audience === "roles" ? form.allowed_roles : [],
        };
        await (pub ? updateTileArchive : createTileArchive)(
          workspace,
          service.id,
          body,
        );
      }
    },
    onSuccess: async (_, op) => {
      await refresh();
      toast.success(
        op === "remove"
          ? "Archive unpublished"
          : op === "refresh"
            ? "Archive refreshed"
            : pub
              ? "Publication updated"
              : "Archive published",
      );
      close();
    },
  });
  function update(patch: Partial<TileArchiveInput>) {
    setForm({ ...form, ...patch });
    onDirty(true);
  }
  const valid =
    audience !== "" &&
    (audience !== "roles" || form.allowed_roles.length > 0) &&
    !!form.public_id.trim() &&
    (pub || inspection.data);
  const root = "/workspaces/" + encodeURIComponent(workspace);
  return (
    <DialogContent className="sm:max-w-xl">
      <DialogHeader>
        <DialogTitle>
          {pub ? "Manage tiles" : "Publish tiles"} · {service.name}
        </DialogTitle>
        <DialogDescription>
          All source layers and attributes share one access policy.
        </DialogDescription>
      </DialogHeader>
      <div className="space-y-4 text-sm">
        {inspection.isLoading && <p role="status">Reading archive metadata…</p>}
        {inspection.error && (
          <QueryError
            error={inspection.error}
            retry={() => void inspection.refetch()}
          />
        )}
        {!service.enabled && (
          <p>Enable the store to inspect or refresh this archive.</p>
        )}
        {metadata && (
          <div className="space-y-1 rounded-md border bg-muted/40 p-3 break-words">
            <div className="flex flex-wrap justify-between gap-2">
              <strong>{metadata.format}</strong>
              <span>
                Zoom {metadata.minzoom}–{metadata.maxzoom}
              </span>
            </div>
            <div>
              {metadata.tile_matrix_set} ·{" "}
              {metadata.bounds.map((v) => Number(v.toFixed(5))).join(", ")}
            </div>
            {metadata.attribution && <div>{metadata.attribution}</div>}
            {metadata.vector_layers?.length ? (
              <details>
                <summary className="cursor-pointer">
                  {metadata.vector_layers.length} source layers
                </summary>
                {metadata.vector_layers.map((l) => (
                  <div key={l.id} className="mt-1">
                    <strong>{l.id}</strong> {Object.keys(l.fields).join(", ")}
                  </div>
                ))}
              </details>
            ) : null}
            {metadata.warnings?.map((w) => (
              <p key={w}>{w}</p>
            ))}
            {pub &&
              inspection.data &&
              JSON.stringify(inspection.data) !==
                JSON.stringify(pub.metadata) && (
                <p>
                  The file metadata changed. Refresh to load the replacement.
                </p>
              )}
          </div>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <label>
            Public ID
            <Input
              value={form.public_id}
              disabled={action.isPending}
              onChange={(e) => update({ public_id: e.target.value })}
            />
          </label>
          <label>
            Title
            <Input
              value={form.title}
              onChange={(e) => update({ title: e.target.value })}
            />
          </label>
        </div>
        <label className="block">
          Description
          <Input
            value={form.description}
            onChange={(e) => update({ description: e.target.value })}
          />
        </label>
        <label className="block">
          Audience
          <NativeSelect
            className="mt-1 w-full"
            value={audience}
            onChange={(e) => {
              setAudience(e.target.value);
              onDirty(true);
            }}
          >
            <option value="" disabled>
              Choose who can read every tile
            </option>
            <option value="roles">Selected workspace roles</option>
            <option value="inherit">Everyone with endpoint access</option>
            <option value="public">
              Public wherever the endpoint is public
            </option>
          </NativeSelect>
        </label>
        {audience === "roles" ? (
          <fieldset className="space-y-1">
            <legend>Allowed roles</legend>
            {roles.error && (
              <QueryError
                error={roles.error}
                retry={() => void roles.refetch()}
              />
            )}
            {roles.data?.roles?.map((role) => (
              <label key={role.id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={form.allowed_roles.includes(role.id)}
                  onChange={(e) =>
                    update({
                      allowed_roles: e.target.checked
                        ? [...form.allowed_roles, role.id]
                        : form.allowed_roles.filter((id) => id !== role.id),
                    })
                  }
                />
                {role.name || role.id}
              </label>
            ))}
          </fieldset>
        ) : (
          audience && (
            <p>Anonymous users can read this archive on public endpoints.</p>
          )
        )}
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={form.enabled}
            onChange={(e) => update({ enabled: e.target.checked })}
          />
          Enable publication
        </label>
        <p className="text-muted-foreground">
          Enable WebMercatorQuad and the archive format in OGC API Tiles
          settings. WMTS vector access is a separate option.
        </p>
        {pub && (
          <div className="flex flex-wrap items-center gap-3">
            {pub.enabled && service.enabled && (
              <Link
                className="underline"
                to={
                  root +
                  "/preview?" +
                  new URLSearchParams({
                    layers: pub.public_id,
                    sources: "tiles",
                  })
                }
              >
                Preview tiles
              </Link>
            )}
            <Button
              variant="outline"
              size="sm"
              disabled={dirty || action.isPending || !inspection.data}
              onClick={() => action.mutate("refresh")}
            >
              Refresh archive
            </Button>
            <Button
              variant="ghost"
              size="sm"
              className="text-destructive"
              disabled={action.isPending}
              onClick={async () => {
                if (
                  await confirmAction({
                    title: "Unpublish " + pub.public_id + "?",
                    description:
                      "Clients will lose access. The store and source file will remain.",
                    destructive: true,
                    confirmLabel: "Unpublish",
                  })
                )
                  action.mutate("remove");
              }}
            >
              Unpublish
            </Button>
          </div>
        )}
        {action.error && (
          <p role="alert" className="text-destructive">
            {action.error.message}
          </p>
        )}
      </div>
      <DialogFooter>
        <Button
          disabled={!valid || action.isPending}
          onClick={() => action.mutate("save")}
        >
          {pub ? "Save changes" : "Publish archive"}
        </Button>
      </DialogFooter>
    </DialogContent>
  );
}
