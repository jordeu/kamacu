import { lazy, useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useQueryClient } from "@tanstack/react-query";
import { Popover } from "radix-ui";
import { Link } from "react-router";
import { AudioLines, Bot, LoaderCircle, Mic, MicOff, Minus, Play, Settings2, Square, SquareTerminal } from "lucide-react";
import { useAssistantConfig, useAssistantSession, useSpawnAssistant } from "@/api/assistant";
import { useStopSession } from "@/api/sessions";
import { useAudioSharing, type Sharing } from "@/audio/useAudioSharing";
import { ContentBoundary } from "@/components/ContentBoundary";
import { Button } from "@/components/ui/button";
import { useFrontend } from "@/frontends/context";
import { setAssistantSession } from "@/presence/activeSessionStore";
import { cn } from "@/lib/utils";

const Terminal = lazy(() => import("@/components/terminal/TerminalPane").then(({ TerminalPane }) => ({ default: TerminalPane })));
const settingsPath = "/settings?section=agents&agent=assistant";

export function Assistant() {
  const audio = useAudioSharing();
  const frontend = useFrontend();
  if (!frontend) return null;
  // A display can show the running assistant without owning its call.
  if (!audio) return frontend.assistantOpen ? <AssistantDisplay onClose={() => frontend.setAssistantOpen(false)} /> : null;
  return <AssistantControls audio={audio} frontend={frontend} />;
}

function AssistantControls({ audio, frontend }: {
  audio: Sharing;
  frontend: NonNullable<ReturnType<typeof useFrontend>>;
}) {
  const config = useAssistantConfig();
  const sessions = useAssistantSession();
  const session = sessions.data;
  const spawn = useSpawnAssistant();
  const stop = useStopSession();
  const running = session?.status === "running";
  const [menuOpen, setMenuOpen] = useState(false);
  const [notice, setNotice] = useState("");
  const { assistantOpen, setAssistantOpen } = frontend;
  const trigger = useRef<HTMLButtonElement>(null);
  const releaseAudio = useRef<(() => void) | null>(null);
  const [owner, setOwner] = useState<{ id: string; release: () => void }>();
  const connecting = audio.phase === "checking" || audio.phase === "starting";
  const sharing = audio.phase === "sharing";
  const stopping = stop.isPending || session?.stopRequested && running;
  const listening = session && audio.routes.listening.includes(session.id);
  const playing = session && audio.routes.playing.includes(session.id);

  // The terminal can also exit on its own or be stopped from a different
  // browser. Never tear down a connection that predated this launch.
  useEffect(() => {
    if (owner && sessions.isSuccess && (!running || session?.id !== owner.id)) {
      owner.release();
    }
  }, [owner, sessions.isSuccess, running, session?.id]);

  function openTerminal(open: boolean) {
    setMenuOpen(false);
    setAssistantOpen(open);
    if (!open) trigger.current?.focus();
  }

  function report(message: string) {
    setNotice(message);
    setMenuOpen(true);
  }

  function canStart() {
    if (config.data?.command_available !== false) return true;
    report("This agent isn’t installed on the Kamacu host. Choose another in Assistant settings.");
    void config.refetch();
    return false;
  }

  function launch(terminalOnly: boolean, release?: () => void, signal?: AbortSignal) {
    if (terminalOnly && !canStart()) return;
    setNotice("");
    releaseAudio.current = release ?? null;
    spawn.mutate({ terminalOnly, signal }, {
      onSuccess(result) {
        if (release) setOwner({ id: result.id, release });
        if (result.status === "exited") {
          release?.();
          report("The assistant exited. Open the terminal to check the agent.");
        } else if (result.prompt_delivery === "not_ready") {
          report("Startup prompt not sent. Open the terminal to finish setup or enter the prompt yourself.");
        } else if (result.prompt_delivery === "uncertain") {
          report("Check the terminal before sending the startup prompt again.");
        }
      },
      onError(error) {
        release?.();
        if (error.name !== "AbortError") report(error.message || "Couldn’t start the assistant.");
      },
    });
  }

  function start() {
    if (!running && !canStart()) return;
    setMenuOpen(false);
    setNotice("");
    audio.start((release, signal) => {
      if (running) {
        releaseAudio.current = release;
        setOwner({ id: session.id, release });
      } else {
        launch(false, release, signal);
      }
    });
  }

  function stopAssistant() {
    if (!session) return;
    setMenuOpen(false);
    setNotice("");
    if (audio.assistantPending) audio.toggle();
    releaseAudio.current?.();
    stop.mutate(session.id, { onError: (error) => report(error.message) });
  }

  const status = stopping ? "Stopping…" : connecting ? "Connecting audio…"
    : spawn.isPending ? "Waiting for the agent…"
    : !running ? "Stopped" : !sharing ? "Audio off in this tab"
    : audio.routes.warning ? "Audio paused" : audio.muted ? "Microphone muted"
    : listening ? "Listening" : playing ? "Playing" : "Audio ready";
  // Most TUIs query the terminal at startup. Keep xterm on the launching
  // tab while minimized so it can answer reports and retain scrollback.
  const attached = assistantOpen || running && (spawn.isPending || session.id === owner?.id);
  const busy = connecting || spawn.isPending || stopping;
  const startButton = (
    <Button className="flex-1" onClick={start} disabled={busy || sessions.isPending || sessions.isError}>
      <Play />Start
    </Button>
  );
  return (
    <>
      <Popover.Root open={menuOpen} onOpenChange={setMenuOpen}>
        <Popover.Trigger asChild>
          <Button
            ref={trigger} type="button" variant="ghost" size="icon-sm" data-local-only=""
            aria-label="Kamacu assistant" aria-description={status} title={`Kamacu assistant · ${status}`}
            className={cn("relative text-muted-foreground", running && "bg-emerald-500/10 text-emerald-500", notice && "text-amber-500")}
          >
            {busy ? <LoaderCircle className="animate-spin motion-reduce:animate-none" /> :
              running && audio.muted ? <MicOff /> : listening ? <AudioLines /> : <Bot />}
            {(running || notice) && <span aria-hidden="true" className={cn(
              "absolute top-0.5 right-0.5 size-1.5 rounded-full bg-emerald-500", (notice || !sharing) && "bg-amber-500",
            )} />}
          </Button>
        </Popover.Trigger>
        <Popover.Portal>
          <Popover.Content
            data-local-only="" side="top" align="start" sideOffset={8} collisionPadding={8}
            aria-label="Assistant controls"
            className="z-50 w-72 max-w-[calc(100vw-1rem)] space-y-3 rounded-xl border bg-popover p-3 text-popover-foreground shadow-xl outline-none"
          >
            <div className="flex items-center gap-2">
              <div className="min-w-0 flex-1">
                <h2 className="text-sm font-semibold">Kamacu assistant</h2>
                <p className="truncate text-xs text-muted-foreground" role="status">
                  {running && config.data?.agent?.engine !== session.engine ? session.engine : config.data?.agent?.name} · {status}
                </p>
              </div>
              <Button variant="ghost" size="icon-sm" asChild>
                <Link to={settingsPath} aria-label="Assistant settings" title="Assistant settings" onClick={() => openTerminal(false)}>
                  <Settings2 />
                </Link>
              </Button>
            </div>
            {sessions.isError && <p role="alert" className="text-xs text-destructive">Couldn’t check the assistant. <button className="underline" onClick={() => void sessions.refetch()}>Retry</button></p>}
            {notice && <p role="alert" className="text-xs text-amber-500">{notice}</p>}
            <div className="flex gap-2">
              {running ? (
                <Button className="flex-1" variant="destructive" onClick={stopAssistant} disabled={stopping}>
                  <Square />Stop
                </Button>
              ) : connecting ? (
                <Button className="flex-1" variant="outline" onClick={audio.toggle}>Cancel</Button>
              ) : startButton}
              {running && (sharing ? (
                <Button className="flex-1" variant="outline" onClick={() => audio.setMuted(!audio.muted)}>
                  {audio.muted ? <><Mic />Unmute</> : <><MicOff />Mute</>}
                </Button>
              ) : (
                <Button variant="outline" disabled={stopping} onClick={connecting ? audio.toggle : start}>
                  <Mic />{connecting ? "Cancel" : "Connect audio"}
                </Button>
              ))}
            </div>
            <Button className="w-full" variant="outline" onClick={() => openTerminal(!assistantOpen)}>
              <SquareTerminal />{assistantOpen ? "Minimize terminal" : "Open terminal"}
            </Button>
            <div className="flex items-center gap-1.5 border-t pt-2 text-xs text-muted-foreground">
              <span className={cn("size-1.5 shrink-0 rounded-full bg-muted-foreground", frontend.connected && "bg-emerald-500")} />
              <span className="truncate">{frontend.name}</span>
              <span className="ml-auto shrink-0">{frontend.mode === "off" ? "Control off" : frontend.connected ? "Connected" : "Connecting…"}</span>
            </div>
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
      {attached && <AssistantTerminal
        session={session} assistantOpen={assistantOpen} onClose={() => openTerminal(false)}
        notice={notice}
        start={<>
          {startButton}
          <Button variant="outline" disabled={busy || sessions.isPending || sessions.isError} onClick={() => launch(true)}>Start without audio</Button>
        </>}
        stop={<Button size="sm" variant="ghost" className="text-destructive" onClick={stopAssistant} disabled={stopping}>Stop</Button>}
      />}
    </>
  );
}

function AssistantDisplay({ onClose }: { onClose: () => void }) {
  const { data } = useAssistantSession();
  return <AssistantTerminal session={data} assistantOpen onClose={onClose} />;
}

function AssistantTerminal({ session, assistantOpen, onClose, start, stop, notice }: {
  session: ReturnType<typeof useAssistantSession>["data"];
  assistantOpen: boolean;
  onClose: () => void;
  start?: ReactNode;
  stop?: ReactNode;
  notice?: string;
}) {
  const client = useQueryClient();
  const running = session?.status === "running";
  useEffect(() => {
    if (!assistantOpen) return;
    setAssistantSession(running ? session?.id : null);
    return () => setAssistantSession(undefined);
  }, [assistantOpen, running, session?.id]);

  const minimize = (
    <Button size="icon-sm" variant="ghost" aria-label="Minimize assistant terminal" title="Minimize assistant terminal" onClick={onClose}>
      <Minus />
    </Button>
  );

  return createPortal(
    <section
      data-kamacu-assistant="" data-local-only="" aria-label="Assistant terminal" hidden={!assistantOpen}
      className={cn(
        "fixed bottom-[calc(3rem+env(safe-area-inset-bottom))] left-2 z-40 h-[min(34rem,calc(100dvh-4rem))] w-[min(46rem,calc(100vw-1rem))] flex-col rounded-xl border bg-background shadow-2xl md:bottom-11",
        assistantOpen ? "flex" : "hidden",
      )}
    >
      {!running && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 p-2">
          <span className="mr-auto px-1 text-sm font-medium">Kamacu assistant</span>
          <div className="flex flex-wrap items-center gap-1">
            {start}
            {minimize}
          </div>
        </div>
      )}
      {notice && <p className="px-3 py-1 text-xs text-amber-500" role="status">{notice}</p>}
      {session ? (
        <ContentBoundary>
          <Terminal
            active={assistantOpen} sessionId={session.id} label={session.label} status={session.status} exitCode={session.exitCode} autoFocus
            onSessionExit={() => void client.invalidateQueries({ queryKey: ["sessions", "assistant"] })}
            headerMenu={running && <>
              {stop}
              {minimize}
            </>}
            exitedActions={<span />}
          />
        </ContentBoundary>
      ) : (
        <div className="grid flex-1 place-content-center justify-items-center gap-3 p-6 text-center text-sm text-muted-foreground">
          <Bot className="size-8" />
          <p className="max-w-sm">{start ? "Start with browser audio to send the configured prompt. Start without audio to type or finish signing in." : "Start the assistant on your phone to see its terminal here."}</p>
        </div>
      )}
    </section>, document.body,
  );
}
