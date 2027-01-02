import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  cancelProjectionValidation,
  getProjectionValidation,
  updateProjectionSettings,
  useGetProjectionSettings,
  validateProjections,
} from "@/api/generated/projections/projections";
import type {
  ProjectionSettings,
  ProjectionReview,
  ProjectionResource,
  ProjectionOverride,
} from "@/api/generated/models";
import {
  ProjectionPicker,
  PlanSummary,
} from "@/features/projections/ProjectionPicker";
import { QueryError } from "@/components/QueryError";
import { Button } from "@/components/ui/button";
import { confirmDiscard } from "@/lib/confirm";
import { invalidateProjections } from "@/features/projections/invalidate";

export function Choices({
  workspace,
  codes = [],
  onChange,
  label,
}: {
  workspace: string;
  codes?: string[];
  onChange: (codes: string[]) => void;
  label: string;
}) {
  return (
    <div className="flex flex-wrap items-start gap-2">
      {codes.map((code) => (
        <Button
          type="button"
          variant="secondary"
          key={code}
          className="h-auto max-w-full whitespace-normal break-all"
          aria-label={"Remove " + code}
          onClick={() => onChange(codes.filter((c) => c !== code))}
        >
          {code} ×
        </Button>
      ))}
      <ProjectionPicker
        workspace={workspace}
        add
        label={label}
        onChange={(code) => onChange([...new Set([...codes, code])])}
      />
    </div>
  );
}

function Resource({
  workspace,
  resource,
  settings,
  change,
}: {
  workspace: string;
  resource: ProjectionResource;
  settings: ProjectionSettings;
  change: (patch: Partial<ProjectionSettings>) => void;
}) {
  const { kind, id, plan, previous } = resource;
  const others = settings.resource_overrides ?? [];
  const current = others.find((o) => o.kind === kind && o.id === id);
  function patch(fields: Partial<ProjectionOverride>) {
    if (kind !== "layer" && kind !== "coverage" && kind !== "group") return;
    const next = { kind, id, ...current, ...fields };
    const rest = others.filter((o) => o !== current);
    if (next.additional_read_crs || next.additional_write_crs?.length)
      rest.push(next as ProjectionOverride);
    change({ resource_overrides: rest });
  }
  const reads = current?.additional_read_crs;
  return (
    <li className="space-y-1 py-2 text-sm">
      <strong className="break-all">{resource.public_id}</strong> · {kind}
      {previous?.target_crs && previous.target_crs !== plan?.target_crs && (
        <p>Previous target {previous.target_crs}</p>
      )}
      <PlanSummary plan={plan} />
      {plan?.read?.length ? (
        <p className="text-xs">
          Verified reads {plan.read.map((n) => "EPSG:" + n).join(", ")}
        </p>
      ) : null}
      <details>
        <summary className="cursor-pointer text-xs">
          {current ? "Custom permissions" : "Inherit workspace projections"}
        </summary>
        <div className="mt-2 space-y-2">
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={!!reads}
              onChange={(e) =>
                patch({
                  additional_read_crs: e.target.checked ? [] : undefined,
                })
              }
            />
            Restrict additional read projections
          </label>
          {reads && (
            <>
              <p className="text-xs">
                Only checked additions are available. An empty selection
                disables all additions.
              </p>
              {Array.from(
                new Set([
                  ...(settings.additional_read_crs ?? []),
                  settings.preferred_read_crs,
                  plan?.target_crs,
                  ...reads,
                ]),
              ).map(
                (code) =>
                  code && (
                    <label key={code} className="flex items-center gap-2">
                      <input
                        type="checkbox"
                        checked={reads.includes(code)}
                        onChange={(e) =>
                          patch({
                            additional_read_crs: e.target.checked
                              ? [...reads, code]
                              : reads.filter((c) => c !== code),
                          })
                        }
                      />
                      {code}
                    </label>
                  ),
              )}
            </>
          )}
          {kind === "layer" && (
            <>
              <p className="text-xs">
                Only writable PostGIS tables can accept extra WFS transaction
                projections. Existing access rules still apply.
              </p>
              <Choices
                workspace={workspace}
                label="Add write projection"
                codes={current?.additional_write_crs}
                onChange={(codes) => patch({ additional_write_crs: codes })}
              />
            </>
          )}
        </div>
      </details>
    </li>
  );
}

const limit = 200;
export function ProjectionSettingsPanel({
  workspace,
  onDirty,
}: {
  workspace: string;
  onDirty: (id: string, dirty: boolean) => void;
}) {
  const [open, setOpen] = useState(false);
  const [offset, setOffset] = useState(0);
  const [review, setReview] = useState<ProjectionReview>();
  const validation = useRef<string | undefined>(undefined);
  const query = useGetProjectionSettings(
    workspace,
    { limit, offset },
    { query: { enabled: open && !review, retry: false } },
  );
  const [draft, setDraft] = useState<ProjectionSettings>();
  const [progress, setProgress] = useState("");
  const [busy, setBusy] = useState<"validate" | "save">();
  const [error, setError] = useState<unknown>();
  const current = useRef<AbortController | null>(null);
  const client = useQueryClient();
  const alert = useRef<HTMLDivElement>(null);
  useEffect(
    () => () => {
      current.current?.abort();
      if (validation.current)
        void cancelProjectionValidation(workspace, validation.current).catch(
          () => {},
        );
    },
    [workspace],
  );
  function clearReview() {
    if (validation.current)
      void cancelProjectionValidation(workspace, validation.current).catch(
        () => {},
      );
    validation.current = undefined;
    setReview(undefined);
  }
  async function page(next: number) {
    if (!review) {
      setOffset(next);
      return;
    }
    const task = validation.current;
    if (!task || busy) return;
    const controller = new AbortController();
    current.current = controller;
    setBusy("validate");
    setError(undefined);
    setProgress("Loading resources…");
    try {
      const result = await getProjectionValidation(
        workspace,
        task,
        { offset: next, limit },
        { signal: controller.signal },
      );
      if ("id" in result || controller.signal.aborted) return;
      setOffset(next);
      setReview(result);
    } catch (e) {
      if (!controller.signal.aborted) {
        clearReview();
        setError(e);
      }
    } finally {
      current.current = null;
      setBusy(undefined);
    }
  }
  useEffect(() => {
    if (error) alert.current?.focus();
  }, [error]);
  const settings = draft ?? query.data;
  const result = review ?? query.data;
  const blocked =
    !!review?.blocking_issues ||
    review?.resources?.some((resource) =>
      resource.plan?.issues?.some(
        (issue) => issue.operation === "target" || issue.operation === "write",
      ),
    );
  function change(patch: Partial<ProjectionSettings>) {
    if (!settings) return;
    const {
      revision,
      preferred_read_crs,
      additional_read_crs,
      resource_overrides,
    } = settings;
    setDraft({
      revision,
      preferred_read_crs,
      additional_read_crs,
      resource_overrides,
      ...patch,
    });
    clearReview();
    setError(undefined);
    onDirty("projections", true);
  }
  async function discard() {
    if (
      draft &&
      !(await confirmDiscard(
        "Discard projection changes and reload current settings?",
      ))
    )
      return;
    setDraft(undefined);
    clearReview();
    setError(undefined);
    onDirty("projections", false);
    await query.refetch();
  }
  async function submit(action: "validate" | "save") {
    if (!draft || busy) return;
    const controller = new AbortController();
    current.current = controller;
    const { signal } = controller;
    setError(undefined);
    setProgress("");
    setBusy(action);
    let task: string | undefined;
    try {
      if (action === "validate") {
        let response = await validateProjections(
          workspace,
          draft,
          { limit, offset },
          { signal },
        );
        while ("id" in response) {
          task = response.id;
          if (response.total)
            setProgress((response.completed ?? 0) + " of " + response.total);
          await new Promise((resolve) => setTimeout(resolve, 500));
          signal.throwIfAborted();
          response = await getProjectionValidation(
            workspace,
            task,
            { limit, offset },
            { signal },
          );
        }
        if (!signal.aborted) {
          if (response.total > limit) {
            validation.current = task;
            task = undefined;
          }
          setReview(response);
        }
      } else {
        await updateProjectionSettings(
          workspace,
          draft,
          { limit, offset },
          { signal },
        );
        setDraft(undefined);
        clearReview();
        onDirty("projections", false);
        await invalidateProjections(client, workspace);
        toast.success("Projection settings saved");
      }
    } catch (e) {
      if (!signal.aborted) setError(e);
    } finally {
      if (task)
        void cancelProjectionValidation(workspace, task).catch(() => {});
      current.current = null;
      setBusy(undefined);
    }
  }
  const stale =
    error &&
    typeof error === "object" &&
    "status" in error &&
    error.status === 409;
  return (
    <section aria-label="Workspace projections" className="space-y-3 p-4">
      <button
        className="w-full text-left font-medium"
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        Workspace projections {draft ? "· Unsaved changes" : ""}{" "}
        {open ? "−" : "+"}
      </button>
      <p className="text-sm text-muted-foreground">
        Offer additional coordinate systems for reading data. Stored
        coordinates, tile grids and write permissions stay unchanged unless
        configured separately.
      </p>
      {open && (
        <>
          <QueryError error={query.error} retry={query.refetch} />
          {query.isLoading && <p role="status">Loading projections…</p>}
          {settings && result && (
            <>
              <fieldset disabled={!!busy} className="min-w-0 space-y-4">
                <ProjectionPicker
                  workspace={workspace}
                  label="Preferred read projection"
                  value={settings.preferred_read_crs}
                  shortcuts={settings.additional_read_crs}
                  onChange={(code) =>
                    change({ preferred_read_crs: code || undefined })
                  }
                />
                <p className="text-xs text-muted-foreground">
                  WFS uses the verified preference for layers without an
                  override. OGC API Features keeps CRS84 as its default.
                </p>
                <Choices
                  workspace={workspace}
                  label="Add read projection"
                  codes={settings.additional_read_crs}
                  onChange={(codes) => change({ additional_read_crs: codes })}
                />
                <p role="status" className="text-sm">
                  {review ? "Review" : "Current settings"} · {result.total}{" "}
                  resources · {result.issues} issues
                </p>
                {review && !!review.issues && (
                  <p className="text-sm text-warning">
                    {blocked
                      ? "Resolve the target or write errors before saving. Check all resource pages."
                      : "Check the exceptions below. Only verified projections will be available."}
                  </p>
                )}
                <details open={!!review?.issues}>
                  <summary className="cursor-pointer text-sm font-medium">
                    Resources and exceptions
                  </summary>
                  <ul className="max-h-80 divide-y overflow-y-auto">
                    {result.resources?.map((resource) => (
                      <Resource
                        key={resource.kind + resource.id}
                        workspace={workspace}
                        resource={resource}
                        settings={settings}
                        change={change}
                      />
                    ))}
                  </ul>
                  {result.total > limit && (
                    <div className="flex gap-2">
                      {[-limit, limit].map((delta) => (
                        <Button
                          variant="outline"
                          key={delta}
                          disabled={
                            offset + delta < 0 || offset + delta >= result.total
                          }
                          onClick={() => void page(offset + delta)}
                        >
                          {delta < 0 ? "Previous resources" : "Next resources"}
                        </Button>
                      ))}
                    </div>
                  )}
                </details>
              </fieldset>
              <div ref={alert} tabIndex={-1}>
                <QueryError
                  error={error}
                  context="Projection change could not be completed"
                />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {busy && (
                  <p role="status">
                    {busy === "save"
                      ? "Saving projections…"
                      : "Checking projections… " + progress}
                  </p>
                )}
                {busy === "validate" ? (
                  <Button
                    variant="outline"
                    onClick={() => current.current?.abort()}
                  >
                    Cancel validation
                  </Button>
                ) : (
                  <Button
                    disabled={!draft || !!busy || blocked}
                    onClick={() => void submit(review ? "save" : "validate")}
                  >
                    {review
                      ? review.issues
                        ? "Save with exceptions"
                        : "Save projections"
                      : "Review projections"}
                  </Button>
                )}
                {draft && (
                  <Button
                    variant="ghost"
                    disabled={!!busy}
                    onClick={() => void discard()}
                  >
                    {stale ? "Reload current settings" : "Discard changes"}
                  </Button>
                )}
              </div>
            </>
          )}
        </>
      )}
    </section>
  );
}
