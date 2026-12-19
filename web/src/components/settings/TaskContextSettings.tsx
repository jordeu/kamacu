import { useState } from "react";
import { useSearchParams } from "react-router";
import { useProjects, useWorkspaces } from "@/api/queries";
import { scopeParams, useContextPolicy, type Owner, type PolicyEdit, type Scope } from "@/api/taskContext";
import { Button } from "@/components/ui/button";
import { ContextPolicyEditor } from "./ContextPolicyEditor";

const scopes: Scope[] = ["global", "workspace", "project"];

function sameOwner(a: Owner, b: Owner) {
  return a.scope === b.scope && a.owner_id === b.owner_id;
}

export function TaskContextSettings({ active }: { active: boolean }) {
  const [params, setParams] = useSearchParams();
  const projects = useProjects();
  const workspaces = useWorkspaces();
  const scope = scopes.find((value) => value === params.get("scope")) ?? "global";
  const owners = scope === "workspace" ? workspaces.data : projects.data;
  const ownerId =
    scope === "global"
      ? undefined
      : params.has("owner_id")
        ? Number(params.get("owner_id"))
        : owners?.[0]?.id;
  const owner: Owner = { scope, owner_id: ownerId };
  const key = scopeParams(owner).toString();
  const hasOwner = scope === "global" || !!ownerId;
  const policy = useContextPolicy(owner, active && hasOwner);
  // Retain a separate draft per scope while following an inherited rule.
  const [drafts, setDrafts] = useState<Record<string, PolicyEdit | undefined>>({});
  function choose(next: Owner) {
    const search = scopeParams(next);
    search.set("section", "context");
    setParams(search);
  }
  function label(value: Owner) {
    if (value.scope === "global") return "Global";
    const list = value.scope === "project" ? projects.data : workspaces.data;
    return list?.find((o) => o.id === value.owner_id)?.name ?? `${value.scope} ${value.owner_id}`;
  }
  const otherDrafts = Object.values(drafts).filter((d) => d && !sameOwner(d, owner));
  return (
    <section className="space-y-5 text-sm">
      <div>
        <h2 className="text-xl font-semibold tracking-tight">Always included</h2>
        <p className="mt-1 text-muted-foreground">
          Check the items every new task needs. Creators choose from the remaining items in projects with
          dynamic selection enabled.
        </p>
      </div>
      <div className="flex flex-wrap items-end gap-x-4 gap-y-2">
        <fieldset className="min-w-0">
          <legend className="mb-1.5 text-xs font-medium text-muted-foreground">Edit rules for</legend>
          <div className="inline-flex max-w-full gap-0.5 rounded-lg border p-1">
            {scopes.map((value) => (
              <Button
                key={value}
                variant={value === scope ? "secondary" : "ghost"}
                size="sm"
                className="px-2 capitalize aria-pressed:text-primary"
                aria-pressed={value === scope}
                onClick={() => {
                  if (scope !== value) choose({ scope: value });
                }}
              >
                {value}
              </Button>
            ))}
          </div>
        </fieldset>
        {scope !== "global" && (
          <label className="flex min-w-0 max-w-full flex-col gap-1.5">
            <span className="text-xs font-medium text-muted-foreground capitalize">{scope}</span>
            <select
              className="h-10 min-w-40 max-w-full rounded-lg border bg-background px-2 @md:max-w-72"
              value={ownerId ?? ""}
              disabled={!owners?.length}
              onChange={(event) => choose({ scope, owner_id: Number(event.target.value) })}
            >
              {!owners?.some((o) => o.id === ownerId) && (
                <option value={ownerId ?? ""}>Choose a {scope}</option>
              )}
              {owners?.map((o) => (
                <option value={o.id} key={o.id}>
                  {o.name}
                  {scope === "project" && "workspace_id" in o
                    ? ` · ${label({ scope: "workspace", owner_id: o.workspace_id })}`
                    : ""}
                </option>
              ))}
            </select>
          </label>
        )}
        <p className="hidden pb-2 text-xs text-muted-foreground @lg:block">
          {scope === "global"
            ? "All workspaces and projects"
            : scope === "workspace"
              ? "Projects in this workspace"
              : "Only this project"}
        </p>
      </div>
      {!!otherDrafts.length && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          Unsaved changes in
          {otherDrafts.map(
            (d) =>
              d && (
                <Button key={scopeParams(d).toString()} variant="outline" size="sm" onClick={() => choose(d)}>
                  {label(d)}
                </Button>
              ),
          )}
        </div>
      )}
      {projects.isError || workspaces.isError ? (
        <p role="alert">Couldn’t load projects and workspaces.</p>
      ) : null}
      {!hasOwner && owners?.length === 0 && <p>No {scope}s are available.</p>}
      {hasOwner && policy.isPending && <p role="status">Loading context rules…</p>}
      {policy.isError && (
        <p role="alert">
          {policy.error.message}{" "}
          <Button size="sm" variant="outline" onClick={() => void policy.refetch()}>
            Retry
          </Button>
        </p>
      )}
      {policy.data && (
        <ContextPolicyEditor
          key={key}
          policy={policy.data}
          draft={drafts[key]}
          choose={choose}
          label={label}
          reload={() => void policy.refetch()}
          setDraft={(edit) => setDrafts((prev) => ({ ...prev, [key]: edit }))}
        />
      )}
    </section>
  );
}
