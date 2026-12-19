import { Link } from "react-router";
import { useState, type FormEvent } from "react";
import { Check } from "lucide-react";
import { ApiError } from "@/api/client";
import { useUpdateProjectSettings } from "@/api/mutations";
import { useProjectGithubOrigin } from "@/api/queries";
import { useSettings } from "@/api/settings";
import { useAgents } from "@/api/queries";
import type { Project } from "@/api/types";
import { CopyPath } from "@/components/CopyPath";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ProjectAvatar } from "@/components/ui/ProjectAvatar";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { PROJECT_PALETTE } from "@/lib/palette";
import { cn } from "@/lib/utils";

export interface ProjectSettingsDialogProps {
  project: Project;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Description soft cap (UI-SPEC, D-07); the server also caps. */
const DESCRIPTION_CAP = 280;
/** Show the live counter only once the user gets close to the cap. */
const COUNTER_THRESHOLD = 240;

const REPO_HELP_WITH_ORIGIN = `Detected from this repo's origin remote. Accepts owner/name or a GitHub URL.`;
const REPO_HELP_NO_ORIGIN = `Accepts owner/name or a GitHub URL.`;

/** Uppercase the first letter so server messages render in sentence case. */
function sentenceCase(message: string): string {
  return message.charAt(0).toUpperCase() + message.slice(1);
}

/**
 * Mirror the server's validateIconLetters rule (internal/api/icons.go, D-10) as
 * client-side UX: keep up to 2 "usable" runes, then uppercase — symbols, emoji,
 * and whitespace are stripped. The usable class matches Go's
 * `unicode.IsLetter(r) || unicode.IsDigit(r)`: `\p{L}` mirrors IsLetter and
 * `\p{Nd}` mirrors IsDigit (decimal digits only — NOT the broader `\p{N}`, which
 * would also admit Nl/No glyphs like Ⅻ/½/² that the server rejects). The server
 * stays the enforcer; this only shapes what the user can type so the avatar
 * preview matches what will be stored. (One residual edge: JS `toUpperCase()`
 * full-folds e.g. `ß`→`SS` where Go keeps `ß`; the post-save refetch reconciles
 * the displayed value.)
 */
function normalizeIconLetters(raw: string): string {
  const alnum = raw.match(/[\p{L}\p{Nd}]/gu) ?? [];
  return alnum.slice(0, 2).join("").toUpperCase();
}

export function ProjectSettingsDialog({
  project,
  open,
  onOpenChange,
}: ProjectSettingsDialogProps) {
  const { data: settings } = useSettings();
  const { data: agents } = useAgents();
  const workspaceAgent = agents?.find((agent) => agent.id === project.workspace_agent_id);
  const savedAgent = project.agent_id == null ? "workspace" : String(project.agent_id);
  const integrationOn = settings?.github_integration?.value === "on";

  const [description, setDescription] = useState(project.description);
  const [repo, setRepo] = useState(project.github_repo ?? "");
  const [letters, setLetters] = useState(project.icon_letters);
  const [color, setColor] = useState(project.icon_color);
  const [agentId, setAgentId] = useState(savedAgent);
  // Tracks whether the user has typed in the repo field, so a late-arriving
  // origin suggestion never clobbers an edit.
  const [repoEdited, setRepoEdited] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const updateSettings = useUpdateProjectSettings();

  // Origin prefill (D-08): fetched ONLY while the dialog is open AND the
  // integration is on — git is never shelled on the project list.
  const origin = useProjectGithubOrigin(project.id, open && integrationOn);
  const originSuggestion = origin.data?.suggestion ?? "";

  // Reset + prefill state on each open and prefill the late-arriving origin
  // suggestion — done by adjusting state during render keyed on the values
  // that changed (React's "adjust state on prop change" pattern), so no
  // setState-in-effect. `prevOpen`/`prevSuggestion` are the change trackers.
  const [prevOpen, setPrevOpen] = useState(open);
  const [prevSuggestion, setPrevSuggestion] = useState(originSuggestion);
  if (open !== prevOpen) {
    setPrevOpen(open);
    setPrevSuggestion(originSuggestion);
    if (open) {
      // Reset + prefill each time the dialog opens (RenameProjectDialog precedent).
      setDescription(project.description);
      setRepo(project.github_repo ?? "");
      setLetters(project.icon_letters);
      setColor(project.icon_color);
      setAgentId(savedAgent);
      setRepoEdited(false);
      setError(null);
    }
  } else if (originSuggestion !== prevSuggestion) {
    setPrevSuggestion(originSuggestion);
    // When the origin suggestion resolves and the project is unlinked and the
    // user hasn't edited the field, prefill the suggestion.
    if (
      open &&
      integrationOn &&
      !repoEdited &&
      !project.github_repo &&
      originSuggestion !== ""
    ) {
      setRepo(originSuggestion);
    }
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError(null);
    // Send github_repo ONLY when the user actually changed it (and the field is
    // visible). An unchanged repo OR integration off → omit it → the backend
    // leaves the link untouched, so a description-only edit never re-validates
    // and can't be hard-blocked by a transient gh hiccup.
    const repoChanged =
      integrationOn && repo.trim() !== (project.github_repo ?? "");
    // Send each icon field ONLY when it changed (same omitted-=-untouched shape
    // as github_repo; mutations.ts drops undefined keys). The server stays the
    // enforcer — an empty `letters` here surfaces a 400 inline below (D-12).
    const lettersChanged = letters !== project.icon_letters;
    const colorChanged = color !== project.icon_color;
    const agentChanged = agentId !== savedAgent;
    const agentOverride = agentId === "workspace" ? null : Number(agentId);
    try {
      await updateSettings.mutateAsync({
        id: project.id,
        description,
        github_repo: repoChanged ? repo.trim() : undefined,
        icon_letters: lettersChanged ? letters : undefined,
        icon_color: colorChanged ? color : undefined,
        agent_id: agentChanged ? agentOverride : undefined,
      });
      // A 2xx save always closes the dialog.
      onOpenChange(false);
    } catch (err) {
      if (err instanceof ApiError && err.status < 500) {
        // Mandatory-validation reject (400): a syntactically invalid OR
        // gh-unverifiable ref. Highlighted destructive alert under the repo
        // field, dialog STAYS OPEN, the description draft is preserved.
        setError(sentenceCase(err.message));
      } else {
        // Network / 5xx: form-level destructive copy, dialog stays open.
        setError(`Couldn't save. Try again.`);
      }
    }
  }

  const showCounter = description.length > COUNTER_THRESHOLD;
  const repoHelp = originSuggestion !== "" ? REPO_HELP_WITH_ORIGIN : REPO_HELP_NO_ORIGIN;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>Project settings</DialogTitle>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          {/* Live preview (D-09): reflects the in-progress draft, not the saved
              project, so it updates as the user edits letters/color. */}
          <div className="flex justify-center">
            <ProjectAvatar size="rail" letters={letters} color={color} />
          </div>

          <Button asChild variant="outline">
            <Link to={`/settings?section=context&scope=project&owner_id=${project.id}`} onClick={() => onOpenChange(false)}>
              Task context
            </Link>
          </Button>
          {project.from_scratch && (
            <div className="flex min-w-0 flex-col gap-1">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium">Project folder</span>
                <CopyPath path={project.repo_path} target="project folder" />
              </div>
              <code className="select-all break-all rounded-md bg-muted px-2 py-1.5 text-xs">
                {project.repo_path}
              </code>
              <p className="text-xs text-muted-foreground">
                After the first Git commit here, new tasks use separate worktrees.
              </p>
            </div>
          )}

          <div className="flex flex-col gap-2">
            <Label
              htmlFor={`project-letters-${project.id}`}
              className="text-xs font-medium"
            >
              Initials
            </Label>
            <Input
              id={`project-letters-${project.id}`}
              maxLength={2}
              value={letters}
              autoCapitalize="characters"
              onChange={(event) => setLetters(normalizeIconLetters(event.target.value))}
            />
            <p className="text-xs text-muted-foreground">
              Two letters shown on the project avatar.
            </p>
          </div>

          <div className="flex flex-col gap-2">
            <Label className="text-xs font-medium">Color</Label>
            <div className="flex flex-wrap gap-2">
              {PROJECT_PALETTE.map((hex) => {
                const selected = hex.toLowerCase() === color.toLowerCase();
                return (
                  <button
                    key={hex}
                    type="button"
                    aria-label={`Set color ${hex}`}
                    aria-pressed={selected}
                    onClick={() => setColor(hex)}
                    style={{ backgroundColor: hex }}
                    className={cn(
                      "flex size-7 items-center justify-center rounded-md focus-visible:ring-2 focus-visible:ring-sidebar-ring focus-visible:outline-none",
                      selected && "ring-2 ring-sidebar-ring",
                    )}
                  >
                    {selected ? (
                      <Check className="size-4 text-white" aria-hidden="true" />
                    ) : null}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-agent" className="text-xs font-medium">Agent</Label>
            <Select value={agentId} onValueChange={setAgentId}>
              <SelectTrigger id="project-agent" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="workspace">
                  Workspace default agent{workspaceAgent ? ` (${workspaceAgent.name})` : ""}
                </SelectItem>
                {(agents ?? []).map((a) => (
                  <SelectItem key={a.id} value={String(a.id)}>
                    {a.name}
                    {a.is_default ? " (default)" : ""}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <p className="text-xs text-muted-foreground">
              New tasks use this agent by default.
            </p>
          </div>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between">
              <Label
                htmlFor={`project-description-${project.id}`}
                className="text-xs font-medium"
              >
                Description
              </Label>
              {showCounter && (
                <span className="text-xs text-muted-foreground">
                  {`${description.length}/${DESCRIPTION_CAP}`}
                </span>
              )}
            </div>
            <Textarea
              id={`project-description-${project.id}`}
              rows={3}
              value={description}
              placeholder="Optional short description"
              onChange={(event) => {
                const next = event.target.value;
                // Hard-stop input at the cap.
                if (next.length <= DESCRIPTION_CAP) setDescription(next);
              }}
            />
            {!error && (
              <p className="text-xs text-muted-foreground">{`Shown here in project settings.`}</p>
            )}
          </div>

          {integrationOn && (
            <div className="flex flex-col gap-2">
              <Label
                htmlFor={`project-repo-${project.id}`}
                className="text-xs font-medium"
              >
                GitHub repository
              </Label>
              <Input
                id={`project-repo-${project.id}`}
                className="font-mono"
                placeholder="owner/name"
                value={repo}
                onChange={(event) => {
                  setRepoEdited(true);
                  setRepo(event.target.value);
                  setError(null);
                }}
              />
              {/* Exactly one of {error | help} shows. */}
              {error !== null ? (
                <p className="rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {error}
                </p>
              ) : (
                <p className="text-xs text-muted-foreground">{repoHelp}</p>
              )}
            </div>
          )}

          {/* Form-level error when the repo field is hidden (integration off). */}
          {!integrationOn && error !== null && (
            <p className="rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {error}
            </p>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={updateSettings.isPending || letters.trim() === ""}
            >
              Save changes
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
