import { useId } from "react";
import { Bell, BellOff } from "lucide-react";
import type { useSetNotificationsMuted } from "@/api/notifications";
import type { Project, Workspace } from "@/api/types";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";

type Props = {
  update: ReturnType<typeof useSetNotificationsMuted>;
  onSaved: () => void;
} & (
  | { scope: "projects"; target: Project; mutedBy?: string }
  | { scope: "workspaces"; target: Workspace; mutedBy?: never }
);

export function NotificationMuteItem({ scope, target, mutedBy, update, onSaved }: Props) {
  const hintId = useId();
  const project = scope === "projects";
  const muted = target.notifications_muted;
  const action = muted ? "Unmute" : "Mute";
  const label = `${action} ${project ? "project" : "workspace"} notifications`;
  let hint = muted
    ? "Resume new GitHub notifications."
    : "Archive pending and new GitHub notifications without creating Inbox messages.";
  if (scope === "projects" && !target.github_repo) {
    hint = "This setting applies when you link a GitHub repository.";
  } else if (mutedBy) {
    hint = muted
      ? `Notifications will stay muted by ${mutedBy}.`
      : `Already muted by ${mutedBy}. Keep this project muted independently.`;
  } else if (!project && muted) {
    hint = "Resume new GitHub notifications except for muted projects.";
  }
  return (
    <>
      <DropdownMenuItem
        aria-label={label}
        aria-describedby={hintId}
        textValue={label}
        disabled={update.isPending}
        className="items-start"
        onSelect={(event) => {
          event.preventDefault();
          if (update.isPending) return;
          update.mutate(
            { scope, id: target.id, muted: !muted },
            { onSuccess: onSaved },
          );
        }}
      >
        {muted ? <Bell className="mt-0.5" /> : <BellOff className="mt-0.5" />}
        <span className="min-w-0">
          {label}
          <span id={hintId} className="mt-0.5 block text-xs text-pretty wrap-anywhere text-muted-foreground">
            {hint}
          </span>
        </span>
      </DropdownMenuItem>
      {update.isError && (
        <p role="alert" className="px-2 py-1 text-xs text-destructive">
          Could not save notification settings. Please try again.
        </p>
      )}
    </>
  );
}
