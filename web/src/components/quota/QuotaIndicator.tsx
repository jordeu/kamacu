import { useEffect, useState, type ReactNode } from "react";
import { Popover } from "radix-ui";
import { useMediaQuery } from "@/hooks/use-media-query";
import { RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from "@/components/ui/hover-card";
import {
  usageProviders,
  useQuota,
  useRefreshQuota,
  type UsageProvider,
  type UsageResponse,
  type UsageWindow,
} from "@/api/usage";
import { useWorkspaces } from "@/api/queries";
import { ExtraUsageDetails } from "./ExtraUsageDetails";
import { formatAgo } from "@/lib/time";

/** Threshold colors (D-69): muted zinc below 60, amber 60–84, red ≥85.
 *  The traffic-light low band never appears — status dots own that color;
 *  quota bars stay neutral until it matters. */
function barColor(pct: number): string {
  if (pct >= 85) return "bg-red-500";
  if (pct >= 60) return "bg-amber-400";
  return "bg-zinc-600";
}

/** Ticking clock: re-renders the consumer every `intervalMs`. Mounted ONLY
 *  inside the popup body (Radix unmounts HoverCardContent children when
 *  closed), so the timer runs only while the popup is open — the footer age
 *  and reset countdowns stay visibly alive without an always-on interval. */
function useNow(intervalMs: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(id);
  }, [intervalMs]);
  return now;
}

/** Delta until `iso`: <60m → "37m"; <24h → "4h 12m"; else "2d 5h". */
function formatReset(iso: string, now: number): string {
  const mins = Math.max(0, Math.floor((Date.parse(iso) - now) / 60_000));
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours}h ${mins % 60}m`;
  return `${Math.floor(hours / 24)}d ${hours % 24}h`;
}

function QuotaRow({ w, now }: { w: UsageWindow; now: number }) {
  const pct = Math.min(100, Math.max(0, w.utilization));
  const used = Math.round(pct);
  const reset = w.resetsAt ? Date.parse(w.resetsAt) : NaN;
  return (
    <div className="space-y-1 text-xs tabular-nums">
      <div className="flex flex-wrap items-baseline justify-between gap-x-2">
        <span className="wrap-anywhere">{w.label}</span>
        <span className="text-muted-foreground">{used}% used · {100 - used}% left</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-zinc-800">
        <div
          className={`h-full rounded-full ${barColor(pct)}`}
          style={{ width: `${pct}%` }}
        />
      </div>
      <div className="flex justify-between gap-2 text-[11px] text-muted-foreground">
        {w.remaining != null && <span>{w.remaining.toLocaleString()} remaining</span>}
        {w.resetsAt && Number.isFinite(reset) && (
          <span className="ml-auto" title={new Date(reset).toLocaleString()}>
            {reset <= now ? "Resets now" : `Resets in ${formatReset(w.resetsAt, now)}`}
          </span>
        )}
      </div>
    </div>
  );
}

function creditBalance(credits: NonNullable<UsageResponse["credits"]>) {
  if (credits.unlimited) return "Unlimited";
  if (credits.balance != null) return credits.balance.toLocaleString(undefined, { maximumFractionDigits: 4 });
  return credits.hasCredits ? "Available" : "None";
}

// The reset and age timers only run while the details are open.
export function QuotaPopup({ provider, data }: { provider: UsageProvider; data: UsageResponse }) {
  const now = useNow(10_000);
  const refresh = useRefreshQuota(provider);
  const { name, setup } = usageProviders[provider];
  const windows = data.windows ?? [];
  const message = data.state === "no_credentials" ? "Not configured."
    : data.state === "no_access" ? "This account or project has no quota access."
    : data.state === "auth_expired" ? "Sign-in expired."
    : null;
  return (
    <>
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-1 text-xs">
        <span className="font-medium">{name}</span>
        {data.plan && <span className="capitalize text-muted-foreground">{data.plan.replaceAll("_", " ")} plan</span>}
      </div>
      {message ? (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {message} {setup}
        </p>
      ) : windows.length === 0 && !data.extraUsage && (
        <p className="text-xs text-muted-foreground">Quota details unavailable.</p>
      )}
      <div className="flex flex-col gap-2.5">
        {windows.map((w) => <QuotaRow key={w.key} w={w} now={now} />)}
      </div>
      {data.credits && (
        <div className="mt-2.5 flex justify-between gap-2 border-t border-foreground/10 pt-2 text-xs">
          <span className="text-muted-foreground">Credits left</span>
          <span className="tabular-nums">{creditBalance(data.credits)}</span>
        </div>
      )}
      {provider === "claude" && (windows.length > 0 || data.extraUsage) && (
        <ExtraUsageDetails extra={data.extraUsage} windows={windows} stale={data.stale} now={now} />
      )}
      <div className="mt-2.5 flex items-center justify-between border-t border-foreground/10 pt-1.5">
        <span className={data.stale || refresh.isError ? "text-xs text-amber-400" : "text-xs text-muted-foreground"}>
          {refresh.isError ? "Refresh failed" : data.fetchedAt && (
            `${data.stale ? "Last known" : "Updated"} ${formatAgo(data.fetchedAt, now)} ago`
          )}
        </span>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={`Refresh ${name} quota`}
          onClick={() => refresh.mutate()}
          disabled={refresh.isPending}
        >
          <RefreshCw className="size-3.5" />
        </Button>
      </div>
    </>
  );
}

/** Touch devices need an explicit popup trigger. HoverCard suppresses taps. */
function QuotaDetails({ name, description, children, content }: {
  name: string;
  description: string;
  children: ReactNode;
  content: ReactNode;
}) {
  const touchOnly = useMediaQuery("(hover: none)");
  const trigger = (
    <button
      type="button"
      aria-description={description}
      className="flex min-h-11 min-w-12 shrink-0 flex-col items-center justify-center gap-1 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring md:min-h-0"
    >
      {children}
      <span className="sr-only">quota details</span>
    </button>
  );
  const size = "max-h-[min(80dvh,32rem)] w-80 max-w-[calc(100vw-2rem)] overflow-y-auto overscroll-contain";
  if (touchOnly) {
    return (
      <Popover.Root>
        <Popover.Trigger asChild>{trigger}</Popover.Trigger>
        <Popover.Portal>
          <Popover.Content align="end" sideOffset={8} collisionPadding={12} aria-label={`${name} quota`} className={`${size} z-50 rounded-lg bg-popover p-2.5 text-popover-foreground shadow-md ring-1 ring-foreground/10`}>
            {content}
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
    );
  }
  return (
    <HoverCard openDelay={200} closeDelay={100}>
      <HoverCardTrigger asChild>{trigger}</HoverCardTrigger>
      <HoverCardContent align="end" collisionPadding={12} className={size}>{content}</HoverCardContent>
    </HoverCard>
  );
}

const unavailable: UsageResponse = {
  state: "error", stale: false, fetchedAt: null, windows: null, extraUsage: null,
};

export function QuotaIndicator({ provider }: { provider: UsageProvider }) {
  const query = useQuota(provider);
  if (query.isPending) return null;
  const data = query.isError && query.data?.fetchedAt
    ? { ...query.data, stale: true }
    : query.data ?? unavailable;
  const { name, label, byModel, setup } = usageProviders[provider];
  const windows = data.windows ?? [];
  // Show the short window on time-based plans and the busiest model for
  // Gemini. Color always reflects the highest utilization across windows.
  const busiest = windows.reduce<UsageWindow | undefined>(
    (max, w) => !max || w.utilization > max.utilization ? w : max, undefined,
  );
  const primary = byModel ? busiest : windows.find((w) => w.key === "five_hour") ?? windows[0];
  const status = data.state === "no_credentials" ? "Not configured"
    : data.state === "no_access" ? "No access"
    : data.state === "auth_expired" ? "Sign in again"
    : data.credits ? "Credits"
    : data.extraUsage ? "Extra usage"
    : "Unavailable";
  const summary = primary ? `${name} · ${primary.label} · ${Math.round(primary.utilization)}% used`
    : data.state === "no_credentials" || data.state === "no_access" || data.state === "auth_expired" ? setup : name;

  return (
    <QuotaDetails name={name} description={summary} content={<QuotaPopup provider={provider} data={data} />}>
      <span className="text-xs leading-none text-muted-foreground">
        {label}{primary && !byModel && ` ${primary.label}`}
      </span>
      {primary && busiest ? (
        <span className="h-1.5 w-12 overflow-hidden rounded-full bg-zinc-800">
          <span
            className={`block h-full rounded-full ${barColor(busiest.utilization)}`}
            style={{ width: `${Math.min(100, Math.max(0, primary.utilization))}%` }}
          />
        </span>
      ) : (
        <span className={`text-[10px] leading-none ${data.state === "error" || data.state === "auth_expired" ? "text-amber-400" : "text-muted-foreground"}`}>
          {status}
        </span>
      )}
    </QuotaDetails>
  );
}

export function WorkspaceQuota({ workspaceId }: { workspaceId: number | undefined }) {
  // Follow the project's owner, including direct links and project moves.
  // Refresh workspace selection too, so API/MCP edits reach an open board.
  const { data: workspaces } = useWorkspaces(60_000);
  const workspace = workspaces?.find((item) => item.id === workspaceId);
  if (!workspace) return null;
  const providers = workspace.usage_panels ?? ["claude"];
  if (providers.length === 0) return null;
  return (
    <div className={`flex max-w-full flex-wrap items-center justify-end gap-3 ${providers.length > 1 ? "@max-lg:order-last @max-lg:basis-full" : "@max-xs:order-last @max-xs:basis-full"}`}>
      {providers.map((provider) => (
        Object.hasOwn(usageProviders, provider) && <QuotaIndicator key={provider} provider={provider} />
      ))}
    </div>
  );
}
