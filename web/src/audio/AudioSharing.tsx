import { useEffect, useRef, useState, type ReactNode } from "react";
import { AudioLines, CircleAlert, LoaderCircle, Mic, MicOff, Sun, SunDim, TriangleAlert, Volume2 } from "lucide-react";
import { useAgentStatuses } from "@/api/agents";
import { useAssistantSession } from "@/api/assistant";
import { get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { browserIssue, startAudio, type AudioRoutes } from "./connection";
import { useScreenWakeLock } from "./wakeLock";
import { SharingContext, useAudioSharing, type Sharing, type WhenReady } from "./useAudioSharing";

interface Capabilities {
  available: boolean;
  reason?: string;
  busy: boolean;
  existing?: number;
  canAdopt?: boolean;
}

const empty: AudioRoutes = { listening: [], playing: [] };
const screenLabel = "Keep screen on while sharing";
const screenUnsupported = "This browser doesn’t support keeping the screen on.";
const screenUnavailable = "The browser couldn’t keep the screen on. Auto-lock may interrupt the microphone.";

// The provider lives outside the router outlet so all audio controls share
// one connection even as terminal components come and go.
export function AudioSharingProvider({ children }: { children: ReactNode }) {
  const [phase, setPhase] = useState<Sharing["phase"]>("off");
  const [assistantPending, setAssistantPending] = useState(false);
  const [routes, setRoutes] = useState<AudioRoutes>(empty);
  const wakeLock = useScreenWakeLock(phase === "sharing");
  const [setup, setSetup] = useState<Capabilities & { whenReady?: WhenReady }>();
  const [screenChoice, setScreenChoice] = useState<boolean>();
  const [adopt, setAdopt] = useState(false);
  const [error, setError] = useState("");
  const [details, setDetails] = useState(false);
  const confirmed = useRef(false);
  const cancel = useRef<() => void>(() => {});
  const [muted, setMicMuted] = useState(false);
  const connection = useRef<ReturnType<typeof startAudio> | null>(null);
  const lifetime = useRef<AbortController | null>(null);

  function setMuted(value: boolean) {
    if (phase !== "sharing") return;
    connection.current?.setMuted(value);
    setMicMuted(value);
  }

  function stop(message = "") {
    cancel.current();
    cancel.current = () => {};
    connection.current = null;
    lifetime.current = null;
    setMicMuted(false);
    setAssistantPending(false);
    setPhase("off");
    setRoutes(empty);
    setDetails(false);
    setSetup(undefined);
    setError(message);
  }

  useEffect(() => {
    const leave = () => stop();
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
      cancel.current();
    };
  }, []);

  function begin(includeExisting: boolean, whenReady?: WhenReady) {
    if (setup && screenChoice !== undefined) wakeLock.setEnabled(screenChoice);
    setSetup(undefined);
    setPhase("starting");
    const active = new AbortController();
    lifetime.current = active;
    const call = startAudio(includeExisting, {
      ready() {
        // Keep the opt-in available on the next click if it was skipped.
        confirmed.current = includeExisting || !setup?.existing || !setup.canAdopt;
        setAssistantPending(false);
        setPhase("sharing");
        whenReady?.(() => {
          if (lifetime.current === active) stop();
        }, active.signal);
      },
      routes: setRoutes,
      failed: stop,
    });
    connection.current = call;
    cancel.current = () => {
      active.abort();
      call.stop();
    };
  }

  async function start(whenReady?: WhenReady) {
    if (phase === "sharing" && lifetime.current) {
      whenReady?.(() => {}, lifetime.current.signal);
      return;
    }
    if (phase !== "off" || setup) return;
    const reason = browserIssue();
    if (reason) return stop(reason);
    setAssistantPending(!!whenReady);
    // Subsequent clicks can start playback immediately in the user gesture.
    if (confirmed.current) return begin(false, whenReady);
    const check = new AbortController();
    cancel.current = () => check.abort();
    setPhase("checking");
    try {
      const caps = await get<Capabilities>("/api/audio", { signal: check.signal });
      if (check.signal.aborted) return;
      if (!caps.available) return stop(caps.reason || "This Kamacu server cannot share audio.");
      if (caps.busy) return stop("Another tab or device is sharing audio. Stop sharing there before connecting here.");
      setPhase("off");
      setAdopt(false);
      setScreenChoice(undefined);
      setSetup({ ...caps, whenReady });
    } catch {
      if (!check.signal.aborted) stop("Could not check the audio devices on the Kamacu server.");
    }
  }

  function toggle() {
    if (phase !== "off" || setup) stop();
    else void start();
  }

  return (
    <SharingContext.Provider value={{ phase, assistantPending, routes, wakeLock, muted, setMuted, start, toggle, details: () => setDetails(true) }}>
      {children}
      <Dialog open={!!setup} onOpenChange={(open) => { if (!open) stop(); }}>
        <DialogContent className="sm:max-w-md" data-local-only="">
          <DialogHeader>
            <DialogTitle>Share microphone and audio?</DialogTitle>
            <DialogDescription>
              All compatible Kamacu agents can hear this microphone when recording, even at the same time.
              Their sound will play here. Sharing stays on when you switch tasks.
            </DialogDescription>
          </DialogHeader>
          <div className="flex items-start gap-3 rounded-lg bg-muted/60 p-3 text-sm">
            <AudioLines className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
            <p>{setup?.whenReady
              ? "Kamacu will connect audio before starting the assistant. Muting pauses microphone input for all connected agents. You can still hear their replies."
              : "Start your voice call after sharing connects. If a call is already open, end it and call again. You can keep the agent running."}</p>
          </div>
          {wakeLock.supported && (
            <label className="flex cursor-pointer items-start gap-3 text-sm">
              <Checkbox checked={screenChoice ?? wakeLock.enabled} className="mt-0.5"
                onCheckedChange={(value) => setScreenChoice(value === true)} />
              <span>
                {screenLabel}
                <span className="mt-1 block text-xs text-muted-foreground">
                  Prevents auto-lock while this tab is visible. Pressing the power button can still stop the microphone.
                </span>
              </span>
            </label>
          )}
          {!!setup?.existing && (setup.canAdopt ? (
            <label className="flex cursor-pointer items-start gap-3 text-sm">
              <Checkbox checked={adopt} onCheckedChange={(value) => setAdopt(value === true)} className="mt-0.5" />
              <span>
                Include sessions opened before the upgrade ({setup.existing})
                <span className="mt-1 block text-xs text-muted-foreground">
                  Kamacu creates a temporary ALSA file in your user settings on the server.
                  Agents that already loaded ALSA also get a temporary PipeWire rule for that process.
                  Kamacu removes these files when the sessions exit. If you skip this, earlier sessions keep using local devices.
                </span>
              </span>
            </label>
          ) : (
            <p className="text-sm text-muted-foreground">
              Your existing ALSA configuration is unchanged. Earlier sessions ({setup.existing}) will still use local devices. Restart only those you want to include.
            </p>
          ))}
          <p className="text-xs text-muted-foreground">Stopping sharing silences connected agents and releases your microphone. A reload also stops sharing.</p>
          <DialogFooter>
            <Button variant="outline" onClick={() => stop()}>Cancel</Button>
            <Button onClick={() => begin(adopt, setup?.whenReady)}>Share audio</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={!!error} onOpenChange={(open) => { if (!open) setError(""); }}>
        <DialogContent data-local-only="">
          <DialogHeader>
            <DialogTitle>Audio sharing is off</DialogTitle>
            <DialogDescription>{error}</DialogDescription>
          </DialogHeader>
          <DialogFooter><Button onClick={() => setError("")}>Close</Button></DialogFooter>
        </DialogContent>
      </Dialog>
      {details && <AudioDetails routes={routes} wakeLock={wakeLock} close={() => setDetails(false)} stop={() => stop()} />}
    </SharingContext.Provider>
  );
}

function AudioDetails({ routes, wakeLock, close, stop }: {
  routes: AudioRoutes; wakeLock: Sharing["wakeLock"]; close: () => void; stop: () => void;
}) {
  const { data } = useAgentStatuses();
  const assistant = useAssistantSession().data;
  const audio = useAudioSharing();
  const ids = [...new Set([...routes.listening, ...routes.playing])];
  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="sm:max-w-md" data-local-only="">
        <DialogHeader>
          <DialogTitle>Audio sharing</DialogTitle>
          <DialogDescription>
            {routes.warning || (ids.length ? "These sessions are using your browser’s audio." : "Ready for a call. No sessions are using audio yet.")}
          </DialogDescription>
        </DialogHeader>
        {wakeLock.state === "unavailable" && (
          <p className="text-sm text-amber-400">{screenUnavailable}</p>
        )}
        {ids.map((id) => {
          const agent = data?.find((row) => row.sessionId === id);
          return (
            <div key={id} className="flex items-center justify-between gap-2 text-sm">
              <span className="min-w-0 break-words">{assistant?.id === id ? "Kamacu assistant" : agent?.taskTitle || "Agent " + id.slice(0, 8)}</span>
              <span className="flex shrink-0 gap-2 text-xs">
                {routes.listening.includes(id) && <span className="inline-flex items-center gap-1"><Mic className="size-3.5" />Listening</span>}
                {routes.playing.includes(id) && <span className="inline-flex items-center gap-1"><Volume2 className="size-3.5" />Playing</span>}
              </span>
            </div>
          );
        })}
        <DialogFooter>
          {audio && <Button variant="outline" onClick={() => audio.setMuted(!audio.muted)}>{audio.muted ? "Unmute microphone" : "Mute microphone"}</Button>}
          <Button variant="destructive" onClick={stop}>Stop sharing</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function AudioButton({ compact = false, announceStatus = true }: {
  compact?: boolean;
  announceStatus?: boolean;
}) {
  const audio = useAudioSharing();
  if (!audio) return null;
  const { phase, routes, wakeLock } = audio;
  const pending = phase === "starting" || phase === "checking";
  const active = phase === "sharing";
  const label = pending ? "Cancel audio sharing" : active ? "Stop sharing microphone and audio" : "Share microphone and audio";
  const count = routes.listening.length;
  const status = routes.warning ? "Paused" : audio.muted ? "Muted" : count ? count + " listening" : routes.playing.length ? "Playing" : "Ready";
  // The phone still shows the stream count while microphone input is muted.
  const detailsLabel = count && (audio.muted || routes.warning)
    ? `Audio details · ${status} · ${count} microphone ${count === 1 ? "stream" : "streams"}`
    : `Audio details · ${status}`;
  return (
    <div data-slot="audio-controls" data-local-only="" className="flex shrink-0 items-center gap-0.5">
      <Button
        type="button" variant="ghost" size="sm" title={label} aria-label={compact ? label : undefined} aria-pressed={active}
        onClick={audio.toggle}
        className={cn("px-1.5 text-xs text-muted-foreground", active && "bg-destructive/10 text-destructive hover:bg-destructive/15 hover:text-destructive")}
      >
        {pending ? <LoaderCircle className="animate-spin" /> : active && !audio.muted ? <Mic /> : <MicOff />}
        {!compact && (
          <>
            <span className="hidden sm:inline">{pending ? "Cancel" : active ? "Stop sharing" : "Share audio"}</span>
            <span className="sr-only sm:hidden">{label}</span>
          </>
        )}
      </Button>
      <ScreenButton wakeLock={wakeLock} />
      {active && (
        <Button type="button" variant="ghost" size="xs" title={detailsLabel}
          aria-label={detailsLabel} onClick={audio.details} className="gap-1 px-1 text-muted-foreground">
          {routes.warning ? <CircleAlert className="text-amber-500" /> : <AudioLines />}
          <span
            aria-live={announceStatus ? "polite" : undefined}
            className={cn("tabular-nums", compact ? "sr-only" : "max-sm:sr-only")}
          >
            {status}
          </span>
          {!compact && count > 0 && <span className="tabular-nums sm:hidden" aria-hidden="true">{count}</span>}
        </Button>
      )}
    </div>
  );
}

function ScreenButton({ wakeLock }: { wakeLock: Sharing["wakeLock"] }) {
  const { supported, enabled, state, setEnabled } = wakeLock;
  const held = state === "held";
  const failed = state === "unavailable";
  const description = !supported ? screenUnsupported
    : failed ? screenUnavailable
    : held ? "Keeping the screen on."
    : enabled ? "Enabled for audio sharing." : "Off.";
  return (
    <Button
      type="button" variant="ghost" size="icon-sm"
      aria-label={screenLabel} aria-pressed={enabled} aria-description={description}
      title={supported ? screenLabel + " · " + description : screenUnsupported}
      disabled={!supported} onClick={() => setEnabled(!enabled)}
      className={cn(
        "text-muted-foreground disabled:pointer-events-auto",
        enabled && "text-foreground",
        held && "bg-amber-400/15 text-amber-400 hover:bg-amber-400/20 hover:text-amber-400",
        failed && "text-amber-400",
      )}
    >
      {failed ? <TriangleAlert /> : enabled ? <Sun className={held ? "fill-current" : undefined} /> : <SunDim />}
    </Button>
  );
}
