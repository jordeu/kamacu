import { useState } from "react";
import { CreatorComparison } from "./CreatorComparison";
import { Check, LockKeyhole, RefreshCw } from "lucide-react";
import {
  useEditPolicy,
  useSourceCoverage,
  type ContextPolicy,
  type ContextRule,
  type Owner,
  type PolicyChange,
  type PolicyEdit,
  type PolicyPreview,
} from "@/api/taskContext";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ContextPolicyReview } from "./ContextPolicyReview";

function sameOwner(a: Owner, b: Owner) {
  return a.scope === b.scope && a.owner_id === b.owner_id;
}

function sourceName(id: string) {
  return id.endsWith("/memory") ? `${id.split("/")[0]} memory` : id.split("/").at(-1);
}

interface EditorProps {
  policy: ContextPolicy;
  draft?: PolicyEdit;
  choose: (value: Owner) => void;
  label: (value: Owner) => string;
  reload: () => void;
  setDraft: (value?: PolicyEdit) => void;
}

export function ContextPolicyEditor({ policy, draft, setDraft, choose, label, reload }: EditorProps) {
  const [filter, setFilter] = useState("");
  const [focused, setFocused] = useState<string>();
  const [preview, setPreview] = useState<PolicyPreview>();
  const mutation = useEditPolicy();
  const [saved, setSaved] = useState(false);
  const stale = draft && draft.expected_revision !== policy.revision;
  const edit = draft ?? {
    scope: policy.scope,
    owner_id: policy.owner_id,
    expected_revision: policy.revision,
    changes: [],
  };
  const enabled = edit.enabled ?? policy.mode === "dynamic";
  const effective = policy.entries.filter((e) => e.default);
  const others = policy.entries.filter((e) => !e.default);
  const query = filter.trim().toLowerCase();
  const matches = effective.filter((e) =>
    [e.name, e.display_name, e.kind, e.scope, e.description].some((field) =>
      field.toLowerCase().includes(query),
    ),
  );
  const selected = effective.find((e) => e.id === focused) ?? matches[0];
  const changes = new Map(edit.changes.map((c) => [c.source_id, c.action]));
  const count = changes.size + Number(edit.enabled !== undefined);
  const isAlways = (e: ContextRule) =>
    e.locked || (changes.has(e.id) ? changes.get(e.id) === "require" : e.inclusion === "always");
  const always = effective.filter(isAlways);
  const dynamic = effective.filter((e) => !isAlways(e));
  const customCreator = effective.find((e) => e.name === "new-task" && e.customized);
  const skills = always.filter((e) => e.kind === "skill").length;
  const memories = always.length - skills;
  function update(next?: PolicyEdit) {
    setSaved(false);
    mutation.reset();
    setDraft(next && (next.changes.length || next.enabled !== undefined) ? next : undefined);
  }
  function change(id: string, action?: PolicyChange["action"]) {
    const rest = edit.changes.filter((c) => c.source_id !== id);
    if (action) rest.push({ source_id: id, action });
    update({ ...edit, changes: rest });
  }
  function toggle(e: ContextRule, value: boolean) {
    setFocused(e.id);
    change(e.id, value === e.local_required ? undefined : value ? "require" : "clear_requirement");
  }
  function review() {
    mutation.mutate(edit, { onSuccess: setPreview });
  }
  function save() {
    if (!preview?.preview_id) return;
    mutation.mutate(
      { ...edit, preview_id: preview.preview_id },
      {
        onSuccess: () => {
          setPreview(undefined);
          setDraft();
          setSaved(true);
        },
      },
    );
  }
  return (
    <div className="space-y-4">
      {policy.scope === "project" && (
        <div className="flex items-center justify-between gap-4 rounded-xl border bg-card p-4">
          <div>
            <label htmlFor="dynamic-selection" className="font-medium">
              Dynamic selection for {policy.name}
            </label>
            <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
              {enabled
                ? "New tasks receive Always items plus the creator’s choices. Update task creators before enabling this mode."
                : "Legacy mode includes every available default. You can prepare rules before turning on dynamic selection."}
            </p>
          </div>
          <Switch
            id="dynamic-selection"
            checked={enabled}
            disabled={stale || mutation.isPending}
            onCheckedChange={(value) =>
              update({ ...edit, enabled: value === (policy.mode === "dynamic") ? undefined : value })
            }
          />
        </div>
      )}
      {customCreator && <CreatorComparison sourceId={customCreator.id} />}
      {stale && (
        <p role="alert" className="text-amber-400">
          These rules changed since you began editing. Discard the draft and review the current rules.
        </p>
      )}
      {policy.missing?.map((m) => (
        <div
          key={m.scope + m.source_id}
          className="flex flex-wrap items-center gap-2 rounded-lg border border-amber-600/50 p-3"
        >
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            Missing requirement in {label(m)} · {sourceName(m.source_id)}
          </span>
          {sameOwner(m, policy) ? (
            <Button
              size="sm"
              variant="outline"
              disabled={stale || mutation.isPending}
              onClick={() => change(m.source_id, changes.has(m.source_id) ? undefined : "clear_requirement")}
            >
              {changes.has(m.source_id) ? "Undo removal" : "Remove requirement"}
            </Button>
          ) : (
            <Button size="sm" variant="outline" onClick={() => choose(m)}>
              Edit {label(m)}
            </Button>
          )}
        </div>
      ))}
      <div className="grid items-start gap-4 @3xl:grid-cols-[minmax(0,1.8fr)_minmax(0,1fr)]">
        <div className="min-w-0 overflow-hidden rounded-xl border bg-card">
          <div className="space-y-3 p-4">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0 [overflow-wrap:anywhere]">
                <h3 className="font-semibold">{policy.name} rules</h3>
                <p className="mt-1 text-xs text-muted-foreground">
                  Locked items are required by a wider scope.
                </p>
              </div>
              <Button
                title="Refresh rules"
                aria-label="Refresh rules"
                size="icon-sm"
                variant="ghost"
                disabled={mutation.isPending}
                onClick={reload}
              >
                <RefreshCw />
              </Button>
            </div>
            <Input
              type="search"
              aria-label="Filter rules"
              placeholder="Find a skill or memory…"
              className="h-9"
              value={filter}
              onChange={(event) => {
                setFilter(event.target.value);
                setFocused(undefined);
              }}
            />
          </div>
          <div className="flex justify-between gap-2 border-y bg-muted/30 px-4 py-2 text-xs text-muted-foreground">
            <span>Skill or memory</span>
            <span>Always include</span>
          </div>
          <ul className="divide-y @xl:max-h-[55vh] @xl:overflow-y-auto @xl:overscroll-contain">
            {!matches.length && (
              <li className="p-4 text-muted-foreground">
                {effective.length ? "No matching rules." : "No available skills or memories."}
              </li>
            )}
            {matches.map((e) => {
              const isSelected = selected?.id === e.id;
              const parents = e.required_by?.filter((parent) => !sameOwner(parent, policy));
              return (
                <li
                  key={e.id}
                  className={`flex items-center gap-3 p-3 pr-4 ${isSelected ? "border-l-2 border-l-primary bg-primary/5" : "pl-3.5"}`}
                >
                  <button
                    className="min-w-0 flex-1 text-left [overflow-wrap:anywhere]"
                    aria-pressed={isSelected}
                    onClick={() => setFocused(e.id)}
                  >
                    <span className={`font-medium ${isSelected ? "text-primary" : ""}`}>
                      {e.display_name}
                    </span>
                    {changes.has(e.id) && (
                      <span className="ml-1.5 text-primary" aria-label="Changed">
                        •
                      </span>
                    )}
                    <span className="mt-1 line-clamp-2 text-xs leading-5 text-muted-foreground">
                      {label({ scope: e.scope, owner_id: e.owner || undefined })}
                      {e.description && ` · ${e.description}`}
                    </span>
                  </button>
                  <div className="flex max-w-[43%] flex-col items-end gap-1 text-right text-xs text-muted-foreground">
                    {e.locked
                      ? parents?.map((parent) => (
                          <button
                            key={parent.scope}
                            onClick={() => choose(parent)}
                            className="text-primary hover:underline [overflow-wrap:anywhere]"
                          >
                            <LockKeyhole className="mr-1 inline size-3" />
                            Edit {label(parent)}
                          </button>
                        ))
                      : isAlways(e)
                        ? "Always"
                        : "Dynamic"}
                    {e.locked && e.local_required && (
                      <button
                        className="underline"
                        disabled={stale || mutation.isPending}
                        onClick={() => change(e.id, changes.has(e.id) ? undefined : "clear_requirement")}
                      >
                        {changes.has(e.id) ? "Undo removal" : "Remove local rule"}
                      </button>
                    )}
                  </div>
                  <Checkbox
                    aria-label={`Always include ${e.display_name}`}
                    checked={isAlways(e)}
                    disabled={e.locked || stale || mutation.isPending}
                    onCheckedChange={(value) => toggle(e, value === true)}
                  />
                </li>
              );
            })}
          </ul>
          {!!others.length && (
            <details className="border-t p-4 text-xs">
              <summary className="cursor-pointer font-medium">
                Overridden or unavailable sources ({others.length})
              </summary>
              {others.map((e) => (
                <p key={e.id} className="mt-2 text-muted-foreground [overflow-wrap:anywhere]">
                  {e.display_name} · {e.scope} ·{" "}
                  {e.available
                    ? `Overridden by ${effective.find((v) => v.id === e.overridden_by)?.scope}`
                    : "Unavailable"}
                </p>
              ))}
            </details>
          )}
        </div>
        <aside className="min-w-0 space-y-4 [overflow-wrap:anywhere]">
          <div className="space-y-3 rounded-xl border bg-card p-4">
            <h3 className="font-semibold">New task preview</h3>
            {selected && (
              <>
                <div className="flex flex-wrap items-center justify-between gap-1">
                  <span className="font-medium">{selected.display_name}</span>
                  <span className="rounded-md bg-muted px-2 py-1 text-xs">
                    {isAlways(selected) ? "Always" : "Dynamic"}
                  </span>
                </div>
                <p className="text-xs leading-relaxed text-muted-foreground">
                  {isAlways(selected)
                    ? "Included automatically in this scope."
                    : "Offered as a choice unless a narrower scope requires it."}
                  {selected.scope !== policy.scope && " Its source stays in the original folder."}
                </p>
                {!!focused && selected.scope !== "project" && (
                  <Coverage
                    source={selected}
                    projectId={policy.scope === "project" ? policy.owner_id : undefined}
                    choose={choose}
                  />
                )}
                {selected.problem && <p className="text-xs text-amber-400">{selected.problem}</p>}
                {others.some((e) => e.overridden_by === selected.id) && (
                  <p className="text-xs text-amber-400">
                    This version overrides a broader source. Any Always requirement still applies.
                  </p>
                )}
              </>
            )}
            <p className="border-t pt-3 text-xs leading-relaxed text-muted-foreground">
              {policy.scope === "project"
                ? enabled
                  ? "These rules apply to new tasks in this project."
                  : "These rules take effect when dynamic selection is enabled."
                : "Only projects with dynamic selection enabled use these rules. Review changes for the impact on individual projects."}
            </p>
          </div>
          <div className="divide-y rounded-xl border bg-card px-4">
            <div className="py-4">
              <h3 className="font-semibold">
                {policy.scope === "project" ? `New task in ${policy.name}` : "Rules at this scope"}
              </h3>
              <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                {skills} {skills === 1 ? "skill" : "skills"} · {memories}{" "}
                {memories === 1 ? "memory" : "memories"} included automatically
              </p>
            </div>
            <Group title="Always included" entries={always} />
            <Group title="Offered at creation" entries={dynamic} />
          </div>
        </aside>
      </div>
      <div
        className={`flex flex-wrap items-center justify-between gap-3 border-t bg-background py-3 ${draft ? "sticky -bottom-4 z-[1] md:-bottom-7" : ""}`}
      >
        <div className="min-w-0 flex-1 basis-20">
          {mutation.isError && !preview ? (
            <p role="alert" className="text-destructive">
              {mutation.error.message}
            </p>
          ) : (
            <p role="status" className="font-medium">
              {saved ? (
                <>
                  <Check className="mr-1 inline size-4" />
                  Changes saved
                </>
              ) : count ? (
                `${count} unsaved ${count === 1 ? "change" : "changes"}`
              ) : (
                "No unsaved changes"
              )}
            </p>
          )}
          <p className="hidden text-xs text-muted-foreground @xl:block">
            Existing tasks keep their saved context.
          </p>
        </div>
        <div className="flex gap-2">
          <Button
            size="sm"
            variant="outline"
            disabled={!draft || mutation.isPending}
            onClick={() => {
              update();
              reload();
            }}
          >
            Discard
          </Button>
          <Button size="sm" disabled={!draft || stale || mutation.isPending} onClick={review}>
            Review changes
          </Button>
        </div>
      </div>
      {preview && (
        <ContextPolicyReview
          preview={preview}
          sourceName={sourceName}
          edit={edit}
          save={save}
          cancel={() => {
            setPreview(undefined);
            mutation.reset();
          }}
          pending={mutation.isPending}
          error={mutation.error?.message}
        />
      )}
    </div>
  );
}

function Coverage({
  source,
  projectId,
  choose,
}: {
  source: ContextRule;
  projectId?: number;
  choose: (value: Owner) => void;
}) {
  const review = useSourceCoverage(source);
  if (review.isPending) return <p className="text-xs text-muted-foreground">Checking project rules…</p>;
  if (review.isError)
    return (
      <p className="text-xs">
        Couldn’t load project coverage.{" "}
        <button className="underline" onClick={() => void review.refetch()}>
          Retry
        </button>
      </p>
    );
  const projects = review.data.coverage?.filter((p) => p.project_id !== projectId) ?? [];
  if (!projects.length) return null;
  return (
    <details className="text-xs" open={projects.length <= 4}>
      <summary className="cursor-pointer font-medium">
        Saved rules in {projectId ? "other " : ""}projects ({projects.length})
      </summary>
      <ul className="mt-2 max-h-52 divide-y overflow-y-auto">
        {projects.map((project) => (
          <li className="flex items-center justify-between gap-2 py-2" key={project.project_id}>
            <button
              className="text-left hover:underline"
              onClick={() => choose({ scope: "project", owner_id: project.project_id })}
            >
              {project.name}
            </button>
            <span className="text-right text-muted-foreground">
              {project.overridden_by
                ? "Overridden"
                : !project.available
                  ? "Unavailable"
                  : `${project.mode === "legacy" ? "Legacy · " : ""}${project.inclusion === "always" ? "Always" : "Dynamic"}`}
            </span>
          </li>
        ))}
      </ul>
    </details>
  );
}

function Group({ title, entries }: { title: string; entries: ContextRule[] }) {
  return (
    <details className="py-3 text-xs">
      <summary className="cursor-pointer font-medium">
        {title} ({entries.length})
      </summary>
      <ul className="mt-2 space-y-1 text-muted-foreground">
        {entries.map((e) => (
          <li key={e.id}>
            {e.display_name} · {e.scope}
          </li>
        ))}
      </ul>
    </details>
  );
}
