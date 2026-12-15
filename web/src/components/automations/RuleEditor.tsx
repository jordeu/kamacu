import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Ellipsis } from "lucide-react";
import { ApiError, post } from "@/api/client";
import { useProjects } from "@/api/queries";
import {
  ruleBoard,
  type AutomationKind,
  type RuleExample,
} from "@/api/automations";
import {
  useInboxAgentConfig,
  useSaveInboxAgentConfig,
  type InboxRule,
} from "@/api/inboxAgent";
import {
  useNotificationRules,
  useRulePreview,
  useSaveNotificationRules,
  type RulePreview,
} from "@/api/notificationRules";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Textarea } from "@/components/ui/textarea";

export function RuleShortcut({
  kind,
  example,
}: {
  kind: AutomationKind;
  example: RuleExample;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            aria-label="More rule actions"
          >
            <Ellipsis />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem onSelect={() => setOpen(true)}>
            Create {kind} rule…
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {open && (
        <AutomationRuleDialog
          kind={kind}
          example={example}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}

type EditorProps = {
  kind: AutomationKind;
  example?: RuleExample;
  rule?: InboxRule;
  board?: number;
  onClose: () => void;
};
export function AutomationRuleDialog(props: EditorProps) {
  const projects = useProjects();
  const triage = useNotificationRules();
  const inbox = useInboxAgentConfig();
  const config = inbox.data;
  const isTriage = props.kind === "triage";
  const revision = isTriage ? triage.data?.[0]?.revision : config?.revision;
  const matches = props.example?.repository
    ? projects.data?.filter(
        (p) =>
          p.github_repo?.toLowerCase() ===
          props.example?.repository?.toLowerCase(),
      )
    : [];
  const board = props.rule
    ? props.rule.project_id || 0
    : props.example?.projectId ||
      (matches?.length === 1 ? matches[0].id : props.board);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose();
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>
            {props.rule ? "Edit" : "Create"} {props.kind} rule
          </DialogTitle>
          <DialogDescription>
            Applies to future {isTriage ? "notifications" : "messages"}.
          </DialogDescription>
        </DialogHeader>
        {(!projects.data && projects.isError) ||
        (isTriage
          ? !triage.data && triage.isError
          : !config && inbox.isError) ? (
          <p role="alert">
            Could not load rules or boards.{" "}
            <button
              onClick={() => {
                void projects.refetch();
                void (isTriage ? triage.refetch() : inbox.refetch());
              }}
            >
              Retry
            </button>
          </p>
        ) : projects.data && revision !== undefined ? (
          <Editor
            {...props}
            board={board}
            projects={projects.data}
            revision={revision}
          />
        ) : (
          <p role="status">Loading rule settings…</p>
        )}
      </DialogContent>
    </Dialog>
  );
}

function Editor({
  kind,
  example,
  rule,
  board,
  onClose,
  projects,
  revision,
}: EditorProps & {
  projects: { id: number; name: string; automation_board_key?: string }[];
  revision: number;
}) {
  const triage = useNotificationRules();
  const inbox = useInboxAgentConfig();
  const saveTriage = useSaveNotificationRules();
  const saveInbox = useSaveInboxAgentConfig();
  const [base, setBase] = useState(revision);
  const [editId, setEditId] = useState(rule?.id);
  const [scope, setScope] = useState(board?.toString() ?? "");
  const [boardKey, setBoardKey] = useState(
    rule?.board_key ??
      projects.find((p) => p.id === board)?.automation_board_key,
  );
  const scopeAvailable =
    scope === "0" ||
    projects.some(
      (p) =>
        p.id === Number(scope) &&
        (!boardKey || boardKey === p.automation_board_key),
    );
  const [instruction, setInstruction] = useState(
    rule?.text ?? example?.draft ?? "",
  );
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);
  const [previewId, setPreviewId] = useState("");
  const result = useRulePreview(previewId);
  const isTriage = kind === "triage";
  const set = triage.data?.find((s) => s.status === "active");
  const config = inbox.data;
  const existing = (isTriage ? set?.rules : config?.rules) ?? [];
  const currentRule = existing.find((r) => r.id === editId);
  const edited = {
    id: editId ?? "",
    project_id: Number(scope),
    board_key: boardKey,
    text: instruction.trim(),
    enabled,
  };
  const draft = editId
    ? existing.map((r) => (r.id === editId ? edited : r))
    : [...existing, edited];
  const triageDraft = draft.map((r) => ({ ...r, revision: base }));
  const preview = useMutation({
    mutationFn: async () => {
      if (isTriage) {
        const job = await post<RulePreview>(
          "/api/notifications/rules/previews",
          {
            rule_set_id: set?.id,
            rules: triageDraft,
            project_id: Number(scope),
            event_ids: example?.eventId ? [example.eventId] : [],
          },
        );
        setPreviewId(job.id);
        return "";
      }
      const p = await post<{
        message: string;
        decision: { reason: string; answer: string; outcome: string };
      }>("/api/inbox-agent/preview", {
        rules: draft,
        project_id: Number(scope),
        question_id: example?.questionId ?? "",
      });
      return `${p.message} — ${p.decision.outcome === "reply" ? "Would reply: " + p.decision.answer : "Would leave in Inbox"}. ${p.decision.reason}`;
    },
  });
  const busy = saveTriage.isPending || saveInbox.isPending || preview.isPending;
  const saveError = saveInbox.error || saveTriage.error;
  const conflict = saveError instanceof ApiError && saveError.status === 409;
  const stale = base !== revision || conflict || (!!editId && !currentRule);
  const valid =
    scopeAvailable &&
    new TextEncoder().encode(instruction).length <= 8000 &&
    instruction.trim() &&
    !instruction.includes("[condition]") &&
    !instruction.includes("[response or action]");
  function clearPreview() {
    setPreviewId("");
    preview.reset();
  }
  function refreshAfterConflict(error: Error) {
    if (error instanceof ApiError && error.status === 409)
      void (isTriage ? triage.refetch() : inbox.refetch());
  }
  function save() {
    if (isTriage && set)
      saveTriage.mutate(
        { base_revision: base, rules: triageDraft },
        { onSuccess: onClose, onError: refreshAfterConflict },
      );
    if (!isTriage && config)
      saveInbox.mutate(
        { ...config, revision: base, rules: draft },
        { onSuccess: onClose, onError: refreshAfterConflict },
      );
  }
  return (
    <div className="space-y-4">
      {example && (
        <div className="rounded border bg-muted/40 p-3">
          <span className="text-xs text-muted-foreground">Source example</span>
          <p className="break-words text-sm">{example.title}</p>
        </div>
      )}
      <label className="grid gap-1 text-sm">
        Applies to
        <select
          className="rounded border bg-background p-2"
          value={scope && !scopeAvailable ? "unavailable" : scope}
          disabled={busy}
          onChange={(e) => {
            setScope(e.target.value);
            setBoardKey(
              projects.find((p) => p.id === Number(e.target.value))
                ?.automation_board_key,
            );
            clearPreview();
          }}
        >
          <option value="" disabled>
            Choose a board or all boards
          </option>
          {scope && !scopeAvailable && (
            <option value="unavailable" disabled>
              Unavailable board
            </option>
          )}
          <option value="0">All boards</option>
          {projects.map((p) => (
            <option value={p.id} key={p.id}>
              {p.name}
            </option>
          ))}
        </select>
      </label>
      {example?.options && example.options.length > 0 && (
        <details className="text-sm">
          <summary className="cursor-pointer">
            Use a response from this message
          </summary>
          <div className="mt-2 flex flex-wrap gap-2">
            {example.options.map((option, i) => (
              <Button
                key={i}
                size="sm"
                variant="outline"
                className="h-auto whitespace-normal"
                disabled={busy}
                onClick={() => {
                  setInstruction(
                    `When the message asks “${example.title}”, select the existing action “${option}”.`,
                  );
                  clearPreview();
                }}
              >
                {option}
              </Button>
            ))}
          </div>
        </details>
      )}
      <label className="grid gap-1 text-sm">
        Instruction
        <Textarea
          rows={4}
          maxLength={8000}
          value={instruction}
          disabled={busy}
          placeholder={
            isTriage
              ? "Which updates should Kamacu group or bring to your Inbox?"
              : "When should Kamacu reply, and what response or action is allowed?"
          }
          onChange={(e) => {
            setInstruction(e.target.value);
            clearPreview();
          }}
        />
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={enabled}
          disabled={busy}
          onChange={(e) => {
            setEnabled(e.target.checked);
            clearPreview();
          }}
        />
        Enable rule
      </label>
      <div className="flex flex-wrap gap-2">
        <Button
          variant="outline"
          disabled={!valid || busy || stale}
          onClick={() => {
            clearPreview();
            preview.mutate();
          }}
        >
          Preview {example ? "example" : "recent activity"}
        </Button>
        <Button disabled={!valid || busy || stale} onClick={save}>
          Save rule
        </Button>
        <Button variant="ghost" onClick={onClose}>
          Cancel
        </Button>
      </div>
      {new TextEncoder().encode(instruction).length > 8000 && (
        <p role="alert">Shorten the rule to 8,000 UTF-8 bytes before saving.</p>
      )}
      {stale && (
        <div className="space-y-2 text-sm" role="alert">
          <p>
            Settings changed while you were editing. Your draft is still here.
          </p>
          {editId &&
            (currentRule ? (
              <p className="whitespace-pre-wrap">
                Saved rule ·{" "}
                {currentRule.project_id
                  ? (ruleBoard(currentRule, projects)?.name ??
                    "Unavailable board")
                  : "All boards"}{" "}
                · {currentRule.enabled ? "Enabled" : "Disabled"}
                <br />
                {currentRule.text}
              </p>
            ) : (
              <p>The rule you were editing was deleted.</p>
            ))}
          <Button
            variant="outline"
            type="button"
            disabled={busy || (isTriage ? triage.isFetching : inbox.isFetching)}
            onClick={() => {
              if (conflict && base === revision) {
                void (isTriage ? triage.refetch() : inbox.refetch());
                return;
              }
              if (!currentRule) setEditId(undefined);
              setBase(revision);
              saveInbox.reset();
              saveTriage.reset();
              clearPreview();
            }}
          >
            {conflict && base === revision
              ? "Reload settings"
              : editId && !currentRule
                ? "Keep draft as a new rule"
                : "Keep draft with latest settings"}
          </Button>
        </div>
      )}
      {(saveInbox.error ||
        saveTriage.error ||
        preview.error ||
        result.error) && (
        <p role="alert">
          {
            (
              saveInbox.error ||
              saveTriage.error ||
              preview.error ||
              result.error
            )?.message
          }
        </p>
      )}
      {preview.isPending && <p role="status">Checking example…</p>}
      {preview.data && (
        <p className="text-sm" role="status">
          {preview.data}
        </p>
      )}
      {previewId && (
        <div aria-live="polite" className="space-y-2 text-sm">
          <p>Preview {result.data?.status ?? "queued"}</p>
          {result.data?.error && <p role="alert">{result.data.error}</p>}
          {result.data?.result.decisions?.map((d, i) => (
            <p key={i}>
              {d.outcome === "ignore" ? "Would skip" : "Would send to Inbox"} ·{" "}
              {d.reason}{" "}
              {d.rule_ids?.length > 0 && `(${d.rule_ids.join(", ")})`}
            </p>
          ))}
          {result.data?.result.messages?.map((m, i) => (
            <p key={i}>{m.question}</p>
          ))}
        </div>
      )}
    </div>
  );
}
