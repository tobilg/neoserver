import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Eye, Pencil, Plus } from "lucide-react";
import { toast } from "sonner";
import {
  getTileMatrixSet,
  putTileMatrixSet,
} from "@/api/generated/tile-matrix-sets/tile-matrix-sets";
import { validateTileMatrixSet } from "@/api/generated/projections/projections";
import type {
  GridReview,
  TileMatrixSetDefinition,
} from "@/api/generated/models";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Label } from "@/components/ui/label";
import { QueryError } from "@/components/QueryError";
import {
  Dialog,
  DialogContent,
  DialogTrigger,
  DialogHeader,
  DialogFooter,
  DialogTitle,
  DialogDescription,
} from "@/components/AppDialog";
import { confirmDiscard } from "@/lib/confirm";
import { regularGrid, fields, footprint } from "./grid";

export function GridDialog({
  id,
  readOnly = false,
  onDirty,
  refresh,
}: {
  id?: string;
  readOnly?: boolean;
  onDirty: (dirty: boolean) => void;
  refresh: () => unknown;
}) {
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [json, setJSON] = useState(false);
  const [text, setText] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [loadedRevision, setLoadedRevision] = useState<number>();
  const [review, setReview] = useState<GridReview>();
  const [confirm, setConfirm] = useState(false);
  const action = useMutation({
    meta: { suppressErrorToast: true },
    mutationFn: async (step: "load" | "validate" | "save") => {
      if (step === "load") {
        const item = await getTileMatrixSet(id!);
        setLoadedRevision(item.revision);
        setText(JSON.stringify(item.definition, null, 2));
      } else if (step === "validate") {
        const def: TileMatrixSetDefinition = json
          ? JSON.parse(text)
          : regularGrid(values);
        if (id && def?.id !== id)
          throw Error("Keep the original grid ID when editing.");
        const result = await validateTileMatrixSet(def);
        if (id && result.revision !== loadedRevision)
          throw Error(
            "This grid changed. Copy your draft, reopen the grid and review the current definition.",
          );
        if (!id && result.revision !== 0)
          throw Error("This grid already exists. Edit it from the grid list.");
        setReview(result);
      } else if (review) {
        await putTileMatrixSet(review.definition.id, review.definition, {
          revision: review.revision,
          confirm_in_use: confirm,
          impact_token: review.impact_token,
        });
        setOpen(false);
        onDirty(false);
        toast.success("Tile matrix set saved");
        await Promise.all([
          refresh(),
          client.invalidateQueries({
            predicate: ({ queryKey: [key] }) =>
              typeof key === "string" && key.startsWith("/workspaces/"),
          }),
        ]);
      }
    },
  });
  async function toggle(next: boolean) {
    if (
      !next &&
      (action.isPending ||
        (dirty && !(await confirmDiscard("Discard unsaved grid changes?"))))
    )
      return;
    setDirty(false);
    onDirty(false);
    setReview(undefined);
    setConfirm(false);
    setJSON(!!id);
    setText("");
    setValues({ levels: "1" });
    action.reset();
    setOpen(next);
    if (next && id) action.mutate("load");
  }
  function change() {
    setDirty(true);
    onDirty(true);
    setReview(undefined);
    setConfirm(false);
    action.reset();
  }
  const inUse = !!review?.workspaces.length || !!review?.active_jobs.length;
  const box = review?.definition.boundingBox;
  return (
    <Dialog open={open} onOpenChange={toggle}>
      <DialogTrigger asChild>
        {id ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={(readOnly ? "Inspect " : "Edit ") + id}
          >
            {readOnly ? <Eye /> : <Pencil />}
          </Button>
        ) : (
          <Button>
            <Plus />
            Add custom set
          </Button>
        )}
      </DialogTrigger>
      <DialogContent className="max-h-[88vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {id ? (readOnly ? "Inspect " : "Edit ") + id : "Define grid"}
          </DialogTitle>
          <DialogDescription>
            {readOnly
              ? "Built-in grids are read-only."
              : "Use a projected CRS with east and north axes in metres. Tiles are 256 × 256 pixels."}
          </DialogDescription>
        </DialogHeader>
        <fieldset disabled={action.isPending} className="min-w-0 space-y-3">
          {!id && (
            <Button
              size="sm"
              variant="outline"
              type="button"
              onClick={() => {
                setJSON(!json);
                setReview(undefined);
                setConfirm(false);
                action.reset();
              }}
            >
              {json ? "Define grid" : "Import JSON"}
            </Button>
          )}
          {json ? (
            <Textarea
              aria-label="Grid definition"
              readOnly={readOnly}
              className="min-h-72 font-mono text-xs"
              value={text}
              onChange={(event) => {
                setText(event.target.value);
                change();
              }}
            />
          ) : (
            <>
              <div className="grid gap-3 sm:grid-cols-2">
                {Object.entries(fields).map(([name, label]) => {
                  const numeric = !["id", "title", "crs"].includes(name);
                  return (
                    <div
                      key={name}
                      className={name === "crs" ? "sm:col-span-2" : ""}
                    >
                      <Label htmlFor={"grid-" + name}>{label}</Label>
                      <Input
                        id={"grid-" + name}
                        value={values[name] ?? ""}
                        type={numeric ? "number" : "text"}
                        step={numeric ? "any" : undefined}
                        onChange={(e) => {
                          setValues({ ...values, [name]: e.target.value });
                          change();
                        }}
                      />
                    </div>
                  );
                })}
              </div>
              <p className="text-sm text-muted-foreground">
                The origin is the top left. Resolution halves at each level,
                starting at level 0. Partial tiles round up at the right and
                bottom.
              </p>
            </>
          )}
          {review && (
            <div className="space-y-2 rounded-md border p-3 text-sm break-words">
              <p role="status">
                Validated {review.definition.id} · {review.definition.crs}
              </p>
              {box && (
                <p>
                  Extent {[...box.lowerCorner, ...box.upperCorner].join(", ")}
                </p>
              )}
              <p>First tile {review.sample_bounds.join(", ")}</p>
              <details>
                <summary className="cursor-pointer">
                  Levels and padded extents
                </summary>
                {review.definition.tileMatrices.map((level) => (
                  <p key={level.id}>
                    Level {level.id} · {level.matrixWidth} ×{" "}
                    {level.matrixHeight} · scale 1:
                    {level.scaleDenominator.toFixed(2)} ·{" "}
                    {footprint(
                      level,
                      0,
                      0,
                      level.matrixWidth,
                      level.matrixHeight,
                    ).join(", ")}
                  </p>
                ))}
              </details>
              {inUse && (
                <>
                  <p>
                    Used by {review.workspaces.join(", ")}. Clients will need
                    the updated grid and cached tiles may need reseeding.
                  </p>
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={confirm}
                      onChange={(e) => setConfirm(e.target.checked)}
                    />
                    Replace the grid in these workspaces
                  </label>
                </>
              )}
              {!!review.active_jobs.length && (
                <p role="alert">
                  Finish or cancel active jobs and validate again. Jobs{" "}
                  {review.active_jobs.join(", ")}
                </p>
              )}
            </div>
          )}
        </fieldset>
        <QueryError
          error={action.error}
          context="Grid operation failed"
          retry={
            action.variables === "load"
              ? () => action.mutate("load")
              : undefined
          }
        />
        <DialogFooter>
          <Button
            variant="outline"
            disabled={action.isPending}
            onClick={() => void toggle(false)}
          >
            Close
          </Button>
          {!readOnly && (
            <>
              <Button
                variant="outline"
                disabled={action.isPending}
                onClick={() => {
                  setReview(undefined);
                  setConfirm(false);
                  action.mutate("validate");
                }}
              >
                Validate grid
              </Button>
              <Button
                disabled={
                  !review ||
                  action.isPending ||
                  !!review.active_jobs.length ||
                  (inUse && !confirm)
                }
                onClick={() => action.mutate("save")}
              >
                Save grid
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
