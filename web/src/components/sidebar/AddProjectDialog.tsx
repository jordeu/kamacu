import { useState, type FormEvent } from "react";
import { Loader2 } from "lucide-react";
import { useNavigate } from "react-router";
import { ApiError } from "@/api/client";
import { useCreateProject } from "@/api/mutations";
import { useAgents, useWorkspaces } from "@/api/queries";
import { AgentCommandWarning } from "@/components/AgentCommandWarning";
import { useSettings } from "@/api/settings";
import { useActiveWorkspace } from "@/lib/useActiveWorkspace";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { SegmentedChoice } from "@/components/ui/SegmentedChoice";

export interface AddProjectDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

type Mode = "repo" | "folder" | "scratch";

/** Uppercase the first letter so server messages render in sentence case. */
function sentenceCase(message: string): string {
  return message.charAt(0).toUpperCase() + message.slice(1);
}

export function AddProjectDialog({ open, onOpenChange }: AddProjectDialogProps) {
  const { data: settings } = useSettings();
  const integrationOn = settings?.github_integration?.value === "on";

  const { data: agents } = useAgents();
  const defaultAgent = agents?.find((agent) => agent.is_default);
  const [agent, setAgent] = useState("");
  const [mode, setMode] = useState<Mode>("folder");
  const [focusField, setFocusField] = useState(true);
  const [ownerName, setOwnerName] = useState("");
  const [repoPath, setRepoPath] = useState("");
  const [name, setName] = useState("");
  // Keep a manually edited name when switching sources.
  const [nameEdited, setNameEdited] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const createProject = useCreateProject();
  const navigate = useNavigate();
  // Create the project into the currently active workspace (WSPROJ-02, D-10).
  // Null (unresolved) → omit workspace_id so the backend falls back to the
  // Personal default (plan 02).
  const { activeWorkspaceId } = useActiveWorkspace();
  const { data: workspaces } = useWorkspaces();
  const workspaceAgentId = workspaces?.find((item) => item.id === activeWorkspaceId)?.default_agent_id;
  const selectedAgent = agent
    ? agents?.find((item) => item.id === (agent === "workspace" ? workspaceAgentId : Number(agent)))
    : defaultAgent;

  const activeMode = mode === "repo" && !integrationOn ? "folder" : mode;
  const source = activeMode === "repo" ? ownerName : activeMode === "folder" ? repoPath : "";
  const suggestedName = source.trim().replace(/\/+$/, "").split("/").pop() ?? "";
  const displayName = nameEdited ? name : suggestedName;
  const submitDisabled =
    createProject.isPending || (activeMode === "scratch" ? displayName : source).trim() === "";

  const [prevOpen, setPrevOpen] = useState(open);
  if (open !== prevOpen) {
    setPrevOpen(open);
    if (open) {
      setMode("folder");
      setFocusField(true);
      setAgent("");
      setOwnerName("");
      setRepoPath("");
      setName("");
      setNameEdited(false);
      setError(null);
    }
  }

  function handleOpenChange(next: boolean) {
    if (!next) setError(null);
    onOpenChange(next);
  }

  function handleModeChange(next: Mode) {
    // Let arrow keys move through all the radios. A pointer selection can
    // jump straight to typing in the newly displayed field.
    setFocusField(!document.activeElement?.matches("input[type=radio]:focus-visible"));
    setMode(next);
    setError(null);
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitDisabled) return;
    setError(null);
    try {
      const project = await createProject.mutateAsync({
        repo: activeMode === "repo" ? ownerName.trim() : undefined,
        repo_path: activeMode === "folder" ? repoPath.trim() : undefined,
        name: nameEdited ? name.trim() || undefined : undefined,
        workspace_id: activeWorkspaceId ?? undefined,
        // Omitted pins the default for new projects. Null follows the workspace.
        agent_id: agent === "workspace" ? null : agent ? Number(agent) : undefined,
      });
      onOpenChange(false);
      setMode("folder");
      setOwnerName("");
      setRepoPath("");
      setName("");
      setNameEdited(false);
      navigate(`/projects/${project.id}`);
    } catch (err) {
      if (err instanceof ApiError) {
        // Mirror the server message verbatim, sentence-cased. A 409 ("already
        // added") gets a trailing period to read as a full sentence. Phase-14
        // atomicity guarantees no orphan row / no partial dir, so the copy
        // never implies a half-created project to clean up — it's just the
        // server's reason, and the user can correct and retry.
        let message = sentenceCase(err.message);
        if (err.status === 409 && !message.endsWith(".")) message += ".";
        setError(message);
      } else {
        setError("Couldn't add the project. Try again.");
      }
      // Field values + active mode are intentionally kept so the input can be
      // corrected and resubmitted.
    }
  }

  // Blocking clone-in-progress affordance (repo mode only): a muted spinner +
  // "Cloning <owner/name>…" while the synchronous create runs (D-06).
  const cloning = activeMode === "repo" && createProject.isPending;

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="sm:max-w-[480px]" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>Add project</DialogTitle>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <SegmentedChoice<Mode>
            label="Project source"
            value={activeMode}
            onChange={handleModeChange}
            disabled={createProject.isPending}
            options={[
              { value: "folder", label: "Local folder" },
              { value: "scratch", label: "From scratch" },
              ...(integrationOn ? [{ value: "repo" as const, label: "GitHub repo" }] : []),
            ]}
          />

          {activeMode === "repo" && (
            <div className="flex flex-col gap-1.5">
              <label htmlFor="add-project-repo" className="text-xs font-medium">
                Repository
              </label>
              <Input
                id="add-project-repo"
                className="font-mono"
                placeholder="owner/name"
                value={ownerName}
                onChange={(event) => setOwnerName(event.target.value)}
                disabled={createProject.isPending}
                autoFocus={focusField}
              />
              <p className="text-xs text-muted-foreground">
                Sign in with <code>gh auth login</code>, then enter a repository to clone as{" "}
                <code>owner/name</code>.
              </p>
            </div>
          )}

          {activeMode === "folder" && (
            <div className="flex flex-col gap-1.5">
              <label htmlFor="add-project-path" className="text-xs font-medium">
                Repository path
              </label>
              <Input
                id="add-project-path"
                aria-describedby="path-hint"
                className="font-mono"
                placeholder="/home/you/code/my-repo"
                value={repoPath}
                onChange={(event) => setRepoPath(event.target.value)}
                disabled={createProject.isPending}
                autoFocus={focusField}
              />
              <p id="path-hint" className="text-xs leading-relaxed text-muted-foreground">
                Run <code>git rev-parse --show-toplevel</code> in your checkout and paste the full path
                here. Kamacu uses the existing folder.
              </p>
            </div>
          )}

          <div className="flex flex-col gap-1.5">
            <label htmlFor="add-project-name" className="text-xs font-medium">
              Name
            </label>
            <Input
              key={activeMode}
              id="add-project-name"
              placeholder={activeMode === "scratch" ? "Project name" : activeMode === "repo" ? "Defaults to repo name" : "Defaults to folder name"}
              required={activeMode === "scratch"}
              autoFocus={focusField && activeMode === "scratch"}
              aria-describedby={activeMode === "scratch" ? "scratch-hint" : undefined}
              value={displayName}
              onChange={(event) => {
                setNameEdited(true);
                setName(event.target.value);
              }}
              disabled={createProject.isPending}
            />
            {activeMode === "scratch" && (
              <p id="scratch-hint" className="text-xs leading-relaxed text-muted-foreground">
                Kamacu creates an empty folder in <code>~/.kamacu/projects/</code>.
                Tasks share its files until you initialize Git and make your first commit.
              </p>
            )}
          </div>

          {error !== null && (
            <p
              role="alert"
              className="rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-xs text-destructive"
            >
              {error}
            </p>
          )}

          {!!agents?.length && (
            <div className="flex min-w-0 flex-col gap-1.5">
              <label htmlFor="add-project-agent" className="text-xs font-medium">
                Coding agent
              </label>
              <select
                id="add-project-agent"
                value={agent}
                disabled={createProject.isPending}
                onChange={(event) => setAgent(event.target.value)}
                className="h-11 w-full min-w-0 rounded-md border border-input bg-background px-2 md:h-9"
              >
                <option value="">
                  Default{defaultAgent ? ` (${defaultAgent.name})` : ""}
                </option>
                <option value="workspace">Follow workspace default</option>
                {agents.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.name}
                  </option>
                ))}
              </select>
              {selectedAgent?.command_available === false ? (
                <AgentCommandWarning agent={selectedAgent} />
              ) : (
                <p className="text-xs text-muted-foreground">
                  Choose a CLI installed on the Kamacu server. You can override it for each task.
                </p>
              )}
            </div>
          )}

          {cloning && (
            <p className="flex items-center gap-2 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
              <span>
                {`Cloning `}
                <span className="font-mono">{ownerName.trim()}</span>
                {`…`}
              </span>
            </p>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => handleOpenChange(false)}
              disabled={createProject.isPending}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={submitDisabled}>
              Add project
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
