import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import {
  useContextPolicy,
  useSetRecurringContext,
  type ContextPolicy,
  type TaskContext,
} from "@/api/taskContext";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ContextChoices } from "@/components/ContextChoices";

type Props = { projectId: number; taskId: number; context: TaskContext };

export function RecurringContext(props: Props) {
  const { projectId, context } = props;
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const policy = useContextPolicy({ scope: "project", owner_id: projectId }, open);
  const current = context.next_dynamic_context;
  return (
    <section className="space-y-3 rounded-lg border p-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="font-medium">Future runs</h3>
          <p className="text-xs text-muted-foreground">
            {current
              ? `Current Always rules plus ${current.length} saved ${current.length === 1 ? "addition" : "additions"}`
              : context.uses_defaults
                ? "Follow legacy defaults"
                : "Keep the exact saved selection"}
          </p>
        </div>
        <Button size="sm" variant="outline" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Close" : "Review future context"}
        </Button>
      </div>
      {open &&
        (policy.isError ? (
          <p role="alert">
            {policy.error.message}{" "}
            <Button size="sm" variant="ghost" onClick={() => void policy.refetch()}>
              Retry
            </Button>
          </p>
        ) : policy.isPending ? (
          <p role="status">Loading current rules…</p>
        ) : (policy.data.mode === "legacy" && !current) || !!policy.data.missing?.length ? (
          <p>
            {policy.data.missing?.length ? "Resolve missing requirements" : "Enable dynamic selection"} in{" "}
            <Link className="underline" to={`/settings?section=context&scope=project&owner_id=${projectId}`}>
              Task context settings
            </Link>{" "}
            first.
          </p>
        ) : (
          <FutureChoices
            key={policy.data.revision + context.template_revision}
            {...props}
            policy={policy.data}
            reload={() => {
              void policy.refetch();
              void client.invalidateQueries({ queryKey: ["task-context", props.taskId], exact: true });
            }}
            close={() => setOpen(false)}
          />
        ))}
    </section>
  );
}

function FutureChoices({
  taskId,
  context,
  policy,
  reload,
  close,
}: Props & {
  policy: ContextPolicy;
  reload: () => void;
  close: () => void;
}) {
  const save = useSetRecurringContext(taskId);
  const effective = policy.entries.filter((e) => e.default);
  const options = effective.filter((e) => e.inclusion === "dynamic");
  const always = effective.filter((e) => e.inclusion === "always").map((e) => e.id);
  const template = context.next_dynamic_context;
  const before = template
    ? [...new Set([...always, ...template])]
    : context.uses_defaults
      ? effective.map((e) => e.id)
      : context.entries.map((e) => e.source_id);
  const [selected, setSelected] = useState(() =>
    options.filter((e) => before.includes(e.id)).map((e) => e.id),
  );
  const promoted = template?.filter((id) => always.includes(id)) ?? [];
  const [retained, setRetained] = useState(promoted);
  const forgotten = promoted.filter((id) => !retained.includes(id));
  const after = [...always, ...selected];
  const added = after.filter((id) => !before.includes(id));
  const removed = before.filter((id) => !after.includes(id));
  const label = (id: string) => {
    const source = policy.entries.find((e) => e.id === id) ?? context.entries.find((e) => e.source_id === id);
    return source ? `${source.display_name} (${source.scope})` : id;
  };
  function submit() {
    if (!context.template_revision) return;
    save.mutate(
      {
        dynamic_context: [...selected, ...retained],
        context_revision: policy.revision,
        expected_template_revision: context.template_revision,
      },
      { onSuccess: close },
    );
  }
  return (
    <div className="space-y-3">
      <p className="text-muted-foreground">
        {template ? "Adjust optional items for later runs." : "Convert future runs to dynamic selection."} The
        current task stays unchanged.
      </p>
      {options.length > 0 && (
        <ContextChoices
          items={options}
          selected={selected}
          onChange={setSelected}
          disabled={save.isPending}
        />
      )}
      {!!promoted.length && (
        <fieldset className="space-y-2">
          <legend className="font-medium">If these items become optional again</legend>
          <p className="text-xs text-muted-foreground">
            These items are now required. Uncheck an item to stop requesting it if that rule changes.
          </p>
          {promoted.map((id) => (
            <label key={id} className="flex items-center gap-2">
              <Checkbox
                checked={retained.includes(id)}
                disabled={save.isPending}
                onCheckedChange={(keep) =>
                  setRetained(keep === true ? [...retained, id] : retained.filter((item) => item !== id))
                }
              />
              Keep {label(id)}
            </label>
          ))}
        </fieldset>
      )}
      <div className="space-y-1 rounded bg-muted/40 p-3 text-xs">
        <p>
          Next run · {always.length} Always · {selected.length} selected
        </p>
        {!!added.length && <p>Adding · {added.map(label).join(", ")}</p>}
        {!!removed.length && <p>Removing · {removed.map(label).join(", ")}</p>}
        {!!forgotten.length && <p>Only while required · {forgotten.map(label).join(", ")}</p>}
        {!added.length && !removed.length && <p>Same items with the current rules.</p>}
      </div>
      {save.isError && (
        <p role="alert">
          {save.error.message}{" "}
          <Button size="sm" variant="ghost" onClick={reload}>
            Refresh rules and choices
          </Button>
        </p>
      )}
      <Button
        size="sm"
        disabled={save.isPending || (!!template && !added.length && !removed.length && !forgotten.length)}
        onClick={submit}
      >
        {template ? "Save future context" : "Convert future runs"}
      </Button>
    </div>
  );
}
