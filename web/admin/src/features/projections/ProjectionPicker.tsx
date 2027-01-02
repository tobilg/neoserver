import { useEffect, useId, useRef, useState } from "react";
import {
  useGetProjectionSettings,
  useSearchProjections,
} from "@/api/generated/projections/projections";
import type { ProjectionPlan } from "@/api/generated/models";
import { QueryError } from "@/components/QueryError";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";

function Search({
  workspace,
  choose,
}: {
  workspace: string;
  choose: (code: string) => void;
}) {
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const [offset, setOffset] = useState(0);
  useEffect(() => {
    const timer = setTimeout(() => setQ(text.trim()), 250);
    return () => clearTimeout(timer);
  }, [text]);
  const ready = q === text.trim();
  const result = useSearchProjections(
    workspace,
    { q, offset, limit: 20 },
    { query: { enabled: ready, retry: false } },
  );
  const items = result.data?.items ?? [];
  return (
    <div className="space-y-2">
      <Input
        autoFocus
        aria-label="Search projections"
        placeholder="EPSG code, name or OGC URI"
        value={text}
        onChange={(event) => {
          setText(event.target.value);
          setOffset(0);
        }}
      />
      <QueryError
        error={result.error}
        retry={result.refetch}
        context="Projection search failed"
      />
      <p role="status" className="text-xs text-muted-foreground">
        {!ready || result.isFetching
          ? "Searching…"
          : result.error
            ? ""
            : items.length
              ? "Select a projection. Availability is checked before saving."
              : "No results. Try an EPSG code."}
      </p>
      {ready && (
        <div className="max-h-52 divide-y overflow-y-auto">
          {items.map((item) => (
            <button
              type="button"
              className="block w-full rounded-sm p-2 text-left text-sm hover:bg-muted focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
              key={item.code}
              onClick={() => choose(item.code)}
            >
              <span className="font-medium">{item.code}</span> · {item.name}
              <span className="block text-xs text-muted-foreground">
                {item.unit} · {item.area || "Area unavailable"}
              </span>
            </button>
          ))}
        </div>
      )}
      {(offset > 0 || items.length === 20) && (
        <div className="flex gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={!offset}
            onClick={() => setOffset(offset - 20)}
          >
            Previous results
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={items.length < 20}
            onClick={() => setOffset(offset + 20)}
          >
            Next results
          </Button>
        </div>
      )}
    </div>
  );
}

export function ProjectionPicker({
  workspace,
  value,
  onChange,
  source,
  disabled,
  label = "Target projection (optional)",
  coverage = false,
  add = false,
  shortcuts = [],
}: {
  workspace: string;
  value?: string | null;
  onChange: (code: string) => void;
  source?: number;
  disabled?: boolean;
  label?: string;
  coverage?: boolean;
  add?: boolean;
  shortcuts?: string[];
}) {
  const id = useId();
  const [open, setOpen] = useState(false);
  const defaults = useGetProjectionSettings(
    workspace,
    { limit: 1 },
    {
      query: {
        enabled: open && source !== undefined,
        retry: false,
        staleTime: 60000,
      },
    },
  );
  const suggestions =
    source === undefined
      ? shortcuts
      : ([
          ...new Set([
            defaults.data?.preferred_read_crs,
            ...(defaults.data?.additional_read_crs ?? []),
          ]),
        ].filter((code) => code && code !== "EPSG:" + source) as string[]);
  const trigger = useRef<HTMLButtonElement>(null);
  function close() {
    setOpen(false);
    trigger.current?.focus();
  }
  function choose(code: string) {
    onChange(code);
    close();
  }
  return (
    <div className="min-w-0 space-y-1.5">
      {!add && <Label htmlFor={id}>{label}</Label>}
      <Button
        ref={trigger}
        id={id}
        type="button"
        variant="outline"
        disabled={disabled}
        aria-expanded={open}
        className="h-auto max-w-full whitespace-normal"
        onClick={() => setOpen(!open)}
      >
        {add
          ? label
          : value || (source !== undefined ? "Inherit" : "Service defaults")}
      </Button>
      {open && (
        <fieldset
          disabled={disabled}
          className="min-w-0 space-y-2 rounded-md border p-2"
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              close();
            }
          }}
        >
          <div className="flex flex-wrap gap-1">
            {!add && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => choose("")}
              >
                {source !== undefined ? "Inherit" : "Service defaults"}
              </Button>
            )}
            {!!source && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => choose("EPSG:" + source)}
              >
                Use source CRS · EPSG:{source}
              </Button>
            )}
            {suggestions.map((code) => (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                key={code}
                onClick={() => choose(code)}
              >
                {code}
              </Button>
            ))}
          </div>
          <Search workspace={workspace} choose={choose} />
        </fieldset>
      )}
      {source !== undefined && (open || value) && (
        <p className="text-xs text-muted-foreground">
          {coverage
            ? "WCS keeps its native default. Other outputs require the CRS extension and an allowed output CRS."
            : "WFS uses a verified target by default. Features clients can request it. Stored coordinates stay unchanged."}
        </p>
      )}
    </div>
  );
}

export function PlanSummary({ plan }: { plan?: ProjectionPlan }) {
  if (!plan) return null;
  return (
    <div className="text-xs">
      {plan.target_srid ? (
        <span>
          Target {plan.target_crs || "EPSG:" + plan.target_srid} ·{" "}
          {plan.origin === "workspace" ? "Workspace" : "Override"}
        </span>
      ) : null}
      {plan.issues?.length ? (
        <details className="text-warning">
          <summary className="cursor-pointer">
            {plan.issues.length} projection issues
          </summary>
          {plan.issues.map((issue, index) => (
            <p key={index}>
              {issue.crs} · {issue.operation} · {issue.message}
            </p>
          ))}
        </details>
      ) : null}
    </div>
  );
}
