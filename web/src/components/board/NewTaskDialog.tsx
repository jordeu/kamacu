import { needsMonitoring, useMonitoringConfig } from "@/api/monitoring";
import { MonitoringSetup } from "@/components/settings/MonitoringSetup";
import { AgentCommandWarning } from "@/components/AgentCommandWarning";
import { useState } from "react";
import { useNavigate } from "react-router";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { useAgents, useProjects } from "@/api/queries";
import { useCreateTask } from "@/api/mutations";
import { ApiError } from "@/api/client";
import { useDynamicContext } from "@/api/taskContext";
import { ContextChoices } from "@/components/ContextChoices";

interface NewTaskDialogProps {
  projectId: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/**
 * Full create dialog (D-08): title + raw markdown description.
 * No preview here — preview lives in the task view (D-10).
 */
export function NewTaskDialog({ projectId, open, onOpenChange }: NewTaskDialogProps) {
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [sendTo, setSendTo] = useState<{ agent: number; model: string } | null>(null);
  const [agentId, setAgentId] = useState<number | null>(null);
  const [modelSelection, setModelSelection] = useState<{ agentId: number; model: string } | null>(null);
  const { data: agents } = useAgents();
  const { data: projects } = useProjects();
  const project = projects?.find((entry) => entry.id === projectId);
  const monitoring = useMonitoringConfig(false, open);
  const setupRequired = needsMonitoring(monitoring.data, project?.workspace_id);
  const projectAgentId = project?.agent_id ?? project?.workspace_agent_id;
  const projectAgent = agents?.find((agent) => agent.id === projectAgentId);
  const selectedAgentId = agentId ?? projectAgentId;
  const selectedAgent = agents?.find((agent) => agent.id === selectedAgentId);
  // A background refresh can change the project default or its curated list.
  const model =
    modelSelection &&
    selectedAgent?.model_argument &&
    modelSelection.agentId === selectedAgentId &&
    selectedAgent.models?.includes(modelSelection.model)
      ? modelSelection.model
      : "";
  const sendDescription = sendTo !== null && sendTo.agent === selectedAgentId && sendTo.model === model;
  const navigate = useNavigate();
  const createTask = useCreateTask(projectId);
  const catalog = useDynamicContext(projectId, open);
  const [choice, setChoice] = useState<{ revision?: string; ids: string[] }>();
  const dynamic = catalog.data?.mode === "dynamic" ? catalog.data : undefined;
  const ids = choice?.revision === dynamic?.revision ? choice?.ids ?? [] : [];
  const stale = (choice && choice.revision !== dynamic?.revision) ||
    (createTask.error instanceof ApiError && (createTask.error.status === 409 ||
      (createTask.error.status === 400 && createTask.error.message.includes("context"))));
  const ready = catalog.isSuccess && !catalog.isFetching && !stale && !createTask.isPending;
  function refreshContext() {
    setChoice(undefined);
    createTask.reset();
    void catalog.refetch();
  }

  function handleOpenChange(nextOpen: boolean) {
    if (!nextOpen) {
      setChoice(undefined);
      if (!createTask.isPending) createTask.reset();
      setSendTo(null);
      setAgentId(null);
      setModelSelection(null);
    }
    onOpenChange(nextOpen);
  }

  function handleSubmit(startAgent = false) {
    const trimmed = title.trim();
    if (startAgent && setupRequired) return;
    if (trimmed === "" || !selectedAgent || !ready) return;
    const sendFirstPrompt = sendDescription && description.trim() !== "";
    // Keep an opt-in prompt addressed to the agent the user chose even if
    // another tab updates the project default right before creation.
    const agentOverride =
      model || (startAgent && sendFirstPrompt) ? selectedAgent.id : (agentId ?? undefined);
    createTask.mutate(
      {
        title: trimmed, description, agent_id: agentOverride, model,
        ...(dynamic && { dynamic_context: ids, context_revision: dynamic.revision }),
      },
      {
        onSuccess: (task) => {
          setTitle("");
          setDescription("");
          setAgentId(null);
          setModelSelection(null);
          handleOpenChange(false);
          if (startAgent) {
            navigate(`/projects/${projectId}/tasks/${task.id}`, {
              state: { startAgent: true, sendDescription: sendFirstPrompt },
            });
          }
        },
      },
    );
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-[560px]">
        <DialogHeader>
          <DialogTitle>New task</DialogTitle>
          <DialogDescription className="break-words">
            {project?.from_scratch
              ? "Tasks share the project folder until the first Git commit. After that, new tasks get separate worktrees."
              : <>Save to To Do in {project?.name}, or open an agent in a separate worktree.</>}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <label htmlFor="task-title" className="-mb-2 text-sm font-medium">
            Title
          </label>
          <Input
            id="task-title"
            autoFocus
            value={title}
            placeholder="Task title"
            onChange={(e) => setTitle(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing) handleSubmit(true);
            }}
          />
          <label htmlFor="task-description" className="-mb-2 text-sm font-medium">
            Description <span className="text-xs text-muted-foreground"> · Markdown, optional</span>
          </label>
          <Textarea
            id="task-description"
            value={description}
            placeholder="Description (markdown)"
            className="min-h-32"
            onChange={(e) => {
              setDescription(e.target.value);
              if (!e.target.value.trim()) setSendTo(null);
            }}
          />
          {description.trim() && (
            <div className="-mt-1 flex items-start gap-2.5">
              <Checkbox
                id="send-description"
                className="mt-0.5"
                checked={sendDescription}
                onCheckedChange={(checked) =>
                  setSendTo(
                    checked === true && selectedAgent ? { agent: selectedAgent.id, model } : null,
                  )
                }
                disabled={!selectedAgent || createTask.isPending}
              />
              <div>
                <label htmlFor="send-description" className="cursor-pointer text-sm font-medium">
                  Send description on Create &amp; Start
                </label>
                <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                  {sendDescription
                    ? "Kamacu will wait for the first empty prompt. Create task only saves the task."
                    : "To send it yourself, choose Agent actions → Send description in the terminal."}
                </p>
              </div>
            </div>
          )}
          {catalog.isFetching && <p className="text-xs text-muted-foreground" role="status">Checking task context…</p>}
          {(catalog.isError || stale) && (
            <div className="space-y-2" role="alert">
              <p>{catalog.isError ? catalog.error.message : "The project context changed. Refresh and review the available choices."}</p>
              <Button size="sm" variant="outline" disabled={catalog.isFetching} onClick={refreshContext}>Refresh context</Button>
            </div>
          )}
          {dynamic && !catalog.isError && !stale && (
            <div className="min-w-0 space-y-2">
              {dynamic.items.length > 0 && (
                <details className="group rounded-lg border px-3 py-2.5">
                  <summary className="cursor-pointer font-medium">
                    Additional context <span className="text-xs font-normal text-muted-foreground"> · {ids.length} of {dynamic.items.length} selected</span>
                  </summary>
                  <div className="mt-3">
                    <ContextChoices items={dynamic.items} selected={ids} disabled={createTask.isPending}
                      onChange={ids => setChoice({ ids, revision: dynamic.revision })} />
                  </div>
                </details>
              )}
              <p className="text-xs text-muted-foreground">
                Always included · {dynamic.always_skills} {dynamic.always_skills === 1 ? "skill" : "skills"} · {dynamic.always_memories} {dynamic.always_memories === 1 ? "memory" : "memories"}
              </p>
              {!!dynamic.unavailable?.length && <p className="text-xs text-amber-400">{dynamic.unavailable.length} optional {dynamic.unavailable.length === 1 ? "source" : "sources"} unavailable. Check Task context in Settings.</p>}
            </div>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <label htmlFor="task-agent" className="text-xs font-medium">
                Agent
              </label>
              <select
                id="task-agent"
                className="h-11 min-w-0 rounded-md md:h-9 border bg-background px-2 text-sm"
                value={agentId ?? ""}
                onChange={(event) => {
                  setSendTo(null);
                  setAgentId(event.target.value === "" ? null : Number(event.target.value));
                  setModelSelection(null);
                }}
              >
                <option value="">Project default{projectAgent ? ` (${projectAgent.name})` : ""}</option>
                {agents?.map((agent) => (
                  <option key={agent.id} value={agent.id}>
                    {agent.name}
                  </option>
                ))}
              </select>
            </div>
            <div className="flex flex-col gap-1.5">
              <label htmlFor="task-model" className="text-xs font-medium">
                Model
              </label>
              <select
                id="task-model"
                className="h-11 min-w-0 rounded-md md:h-9 border bg-background px-2 text-sm disabled:opacity-50"
                value={model}
                disabled={!selectedAgent?.model_argument || !selectedAgent.models?.length}
                onChange={(event) => {
                  setSendTo(null);
                  setModelSelection(
                    selectedAgentId == null
                      ? null
                      : { agentId: selectedAgentId, model: event.target.value },
                  );
                }}
              >
                <option value="">Agent default</option>
                {selectedAgent?.models?.map((id) => (
                  <option key={id} value={id}>
                    {id}
                  </option>
                ))}
              </select>
            </div>
          </div>
          {!selectedAgent && agents && (
            <p role="alert" className="text-sm text-amber-300">
              Choose an agent to create this task.
            </p>
          )}
          {selectedAgent?.command_available === false ? (
            <AgentCommandWarning agent={selectedAgent} />
          ) : (
            selectedAgent &&
            (!selectedAgent.model_argument || !selectedAgent.models?.length) && (
              <p className="text-xs text-muted-foreground">
                Using the CLI default. To add choices, open Settings → Agents → Coding agents →
                Configure.
              </p>
            )
          )}
        </div>
        {open && <MonitoringSetup workspaceId={project?.workspace_id} />}
        {createTask.isError && !stale && (
          <p role="alert" className="text-sm text-destructive">
            Could not create the task. {createTask.error.message}
          </p>
        )}
        <DialogFooter>
          <Button variant="ghost" onClick={() => handleOpenChange(false)}>
            Cancel
          </Button>
          <Button
            variant="outline"
            onClick={() => handleSubmit()}
            disabled={title.trim() === "" || !selectedAgent || !ready}
          >
            Create task
          </Button>
          <Button
            onClick={() => handleSubmit(true)}
            disabled={setupRequired || title.trim() === "" || !selectedAgent || !ready}
          >
            Create &amp; Start{" "}
            <kbd aria-hidden="true" className="hidden text-xs sm:inline">
              ↵
            </kbd>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
