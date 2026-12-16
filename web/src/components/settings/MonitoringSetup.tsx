import { useState } from "react";
import { ScanLine } from "lucide-react";
import { needsMonitoring, useMonitoringConfig } from "@/api/monitoring";
import { Button } from "@/components/ui/button";
import { GuideLink } from "@/components/shared/GuideLink";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { MonitoringSection } from "./MonitoringSection";

export function MonitoringSetup({
  workspaceId,
  compact = false,
}: {
  workspaceId?: number;
  compact?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const { data } = useMonitoringConfig();
  const required = needsMonitoring(data, workspaceId);
  if (!required && !open) return null;

  return (
    <div
      className={
        compact
          ? "contents"
          : "my-3 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-primary/25 bg-primary/5 p-4 text-left"
      }
    >
      {!compact && (
        <div className="min-w-0 flex-1 basis-60">
          <h2 className="text-sm font-semibold">Before starting an agent</h2>
          <p className="mt-1 text-sm leading-relaxed text-muted-foreground">
            Choose a model to read terminal text and flag questions in your Inbox. You can create tasks
            without it.
          </p>
        </div>
      )}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogTrigger asChild>
          <Button variant="outline" size={compact ? "sm" : "default"}>
            <ScanLine />
            Set up monitoring
          </Button>
        </DialogTrigger>
        <DialogContent className="sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>Set up terminal monitoring</DialogTitle>
            <DialogDescription>
              Add a profile or use an existing one. Selecting a global model applies to Scratchpad and
              all workspaces without an override. Your provider may charge for usage.
            </DialogDescription>
          </DialogHeader>
          <MonitoringSection view="profiles" />
          {data?.profiles.length ? <MonitoringSection view="selection" /> : null}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <GuideLink guide="monitoring" />
            <Button onClick={() => setOpen(false)}>{required ? "Set up later" : "Done"}</Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
