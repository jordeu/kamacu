import { useEffect, useRef, useState, type ReactNode } from "react";
import { useFrontendTabs } from "@/frontends/targets";
import { X } from "lucide-react";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

/**
 * The task view's tab strip is the architectural seam for the whole product
 * (D-06): Phase 1 ships only `{ id: "description", label: "Description" }`,
 * later phases append Agent, Bash, and Diff tabs to the same `TabDef[]` array.
 *
 * Phase 3: controlled (Pitfall 7 — the page owns `value` so closing the
 * active tab can reassign it in the same update), closable triggers (D-29),
 * a trailing slot for the `+` spawn button (D-27), and kept-mounted terminal
 * content so switching tabs never detaches a live WebSocket.
 */
export interface TabDef {
  id: string;
  label: string;
  content: ReactNode;
  /** Renders the × affordance; closing stops the session (D-29). */
  onClose?: () => void;
  closeLabel?: string;
  /** Artifact titles cannot be reset to an empty string. */
  allowEmptyRename?: boolean;
  renameMaxLength?: number;
  /** Muted label — closing or exited sessions (liveness by muting). */
  muted?: boolean;
  /** Keep content mounted while inactive (terminal tabs: WS must survive). */
  keepMounted?: boolean;
  /** Rendered before the label (Agent tab status dot, D-50). */
  leading?: ReactNode;
  /** Renders the trigger disabled (zinc-600 label) with an explanation tooltip. */
  disabled?: boolean;
  disabledTooltip?: string;
  /**
   * Enables double-click inline rename on this tab's label (TABS-01, D-02).
   * Set ONLY for bash/tmux tabs — Agent, Description, and Diff pass no
   * `onRename`, so they keep fixed labels. Called on commit with the trimmed
   * label; a trimmed-empty commit passes `""` as an explicit reset intent (the
   * server re-derives the `Bash N` default — D-05).
   */
  onRename?: (label: string) => void;
}

export function TaskTabs({
  tabs,
  value,
  onValueChange,
  trailing,
}: {
  tabs: TabDef[];
  value: string;
  onValueChange: (v: string) => void;
  trailing?: ReactNode;
}) {
  useFrontendTabs(value, tabs.filter((tab) => !tab.disabled).map((tab) => tab.id), onValueChange);
  // Inline tab-rename state (TABS-01, D-01) — mirrors TaskPage's title-edit
  // contract: a per-tab `renamingId`, the working `draft`, and a `cancelRef`
  // set on Escape and read-and-cleared in the commit path so the blur that
  // Escape triggers does NOT save.
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const cancelRenameRef = useRef(false);
  const stripRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const strip = stripRef.current;
    if (!strip) return;
    const revealSelected = () =>
      strip
        .querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
        ?.scrollIntoView({ block: "nearest", inline: "nearest" });
    revealSelected();
    const observer = new ResizeObserver(revealSelected);
    observer.observe(strip);
    return () => observer.disconnect();
  }, [value, tabs.length]);

  function commitRename(tab: TabDef, value: string) {
    const cancelled = cancelRenameRef.current;
    cancelRenameRef.current = false;
    setRenamingId(null);
    if (cancelled) return;
    const trimmed = value.trim();
    // D-05 divergence from the title editor: a trimmed-empty commit is an
    // explicit reset (server re-derives `Bash N`) — so DO NOT early-return on
    // empty. Send "" for a reset; otherwise send the trimmed value only when
    // it actually changed.
    if (trimmed === "") {
      if (tab.allowEmptyRename !== false) tab.onRename?.("");
    } else if (trimmed !== tab.label) {
      tab.onRename?.(trimmed);
    }
  }

  if (tabs.length === 0) return null;

  return (
    <Tabs value={value} onValueChange={onValueChange} className="min-h-0 min-w-0 flex-1 gap-3 md:gap-6">
      {/* The close buttons and rename editor share columns with their tabs
          without becoming children of a button or the ARIA tab list. */}
      <div
        ref={stripRef}
        className="grid min-h-14 shrink-0 auto-cols-max grid-rows-1 items-center gap-x-1 overflow-x-auto border-b border-border md:min-h-8"
      >
        <TabsList
          variant="line"
          aria-label="Session tabs"
          className="row-start-1 grid w-full grid-cols-subgrid justify-start px-0"
          style={{ gridColumn: `1 / span ${tabs.length}` }}
        >
          {tabs.map((tab) => {
            const rename = () => {
              if (!tab.onRename) return;
              setDraft(tab.label);
              setRenamingId(tab.id);
            };
            const trigger = (
              <TabsTrigger
                key={tab.id}
                value={tab.id}
                aria-label={tab.label}
                aria-keyshortcuts={tab.onRename ? "F2" : undefined}
                disabled={tab.disabled}
                className={`min-h-11 flex-none px-3 md:min-h-0 md:px-2 data-active:after:bg-blue-500 ${tab.onClose ? "pr-12 md:pr-8" : ""}`}
                onKeyDown={(event) => {
                  if (tab.onRename && event.key === "F2") {
                    event.preventDefault();
                    rename();
                  }
                }}
              >
                <span className="flex items-center gap-1">
                  {tab.leading}
                  <span
                    className={
                      renamingId === tab.id
                        ? "invisible w-32"
                        : tab.muted
                          ? "text-muted-foreground"
                          : undefined
                    }
                    onDoubleClick={tab.onRename ? rename : undefined}
                  >
                    {tab.label}
                  </span>
                </span>
              </TabsTrigger>
            );
            if (!tab.disabled || !tab.disabledTooltip) return trigger;
            return (
              <Tooltip key={tab.id}>
                <TooltipTrigger asChild>
                  <span className="inline-flex">{trigger}</span>
                </TooltipTrigger>
                <TooltipContent>{tab.disabledTooltip}</TooltipContent>
              </Tooltip>
            );
          })}
        </TabsList>
        {tabs.map(
          (tab, index) =>
            tab.onClose && (
              <Tooltip key={tab.id}>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    aria-label={tab.closeLabel ?? `Stop ${tab.label} and close tab`}
                    disabled={tab.disabled}
                    className="relative row-start-1 inline-flex size-11 items-center justify-center justify-self-end rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring md:mr-1 md:size-6"
                    style={{ gridColumn: index + 1 }}
                    onClick={tab.onClose}
                  >
                    <X className="size-3" />
                  </button>
                </TooltipTrigger>
                <TooltipContent>{tab.closeLabel ?? "Stop and close"}</TooltipContent>
              </Tooltip>
            ),
        )}
        {tabs.map(
          (tab, index) =>
            renamingId === tab.id && (
              <Input
                key={tab.id}
                autoFocus
                aria-label={`Rename ${tab.label}`}
                maxLength={tab.renameMaxLength}
                value={draft}
                className="relative row-start-1 ml-2 h-7 w-32 bg-background px-1 py-0 text-sm"
                style={{ gridColumn: index + 1 }}
                onChange={(event) => setDraft(event.target.value)}
                onBlur={(event) => commitRename(tab, event.currentTarget.value)}
                onKeyDown={(event) => {
                  event.stopPropagation();
                  if (event.nativeEvent.isComposing || (event.key !== "Escape" && event.key !== "Enter"))
                    return;
                  cancelRenameRef.current = event.key === "Escape";
                  event.currentTarget.blur();
                  stripRef.current
                    ?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
                    ?.focus();
                }}
              />
            ),
        )}
        {trailing != null && (
          <div className="row-start-1 ml-1 flex items-center" style={{ gridColumn: tabs.length + 1 }}>
            {trailing}
          </div>
        )}
      </div>
      {tabs.map((tab) =>
        tab.keepMounted ? (
          // forceMount + hidden-when-inactive: switching tabs never unmounts
          // the TerminalPane (its fit guard defers fitting while hidden).
          <TabsContent
            key={tab.id}
            value={tab.id}
            forceMount
            className="min-h-0 data-[state=inactive]:hidden"
          >
            {tab.content}
          </TabsContent>
        ) : (
          <TabsContent key={tab.id} value={tab.id} className="min-h-0">
            {tab.content}
          </TabsContent>
        ),
      )}
    </Tabs>
  );
}
