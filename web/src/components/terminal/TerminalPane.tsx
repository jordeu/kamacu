import { useEffect, useEffectEvent, useId, useRef, useState } from "react";
import { Keyboard, Maximize, Minimize } from "lucide-react";
import type { ReactNode } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebglAddon } from "@xterm/addon-webgl";
import "@xterm/xterm/css/xterm.css";
import { Button } from "@/components/ui/button";
import { AudioButton } from "@/audio/AudioSharing";
import { isTV } from "@/tv/platform";
import { Delayed } from "@/components/Delayed";
import { useStopSession } from "@/api/sessions";
import {
  zincTheme,
  terminalFontFamily,
  terminalFontSize,
} from "./xtermTheme";
import { useTerminalSocket, type ConnState } from "./useTerminalSocket";
import { isBrowserSwitchShortcut } from "./keyboard";
import { attachTwoFingerScroll } from "./touchScroll";
import { scrollTerminal } from "./scrollTerminal";
import { HelperKeyboard } from "./HelperKeyboard";
import { useFullscreenPane } from "./fullscreenViewport";
import { createPromptInput, type PromptInput } from "./promptInput";

export interface TerminalPaneProps {
  sessionId: string;
  label: string; // "bash #3" for the header
  status: "running" | "exited"; // initial REST status (drives Stop button visibility)
  exitCode?: number;
  onClosed?: () => void; // user clicked Close on a terminal banner
  onSessionExit?: () => void; // 'x' frame received — parent invalidates ["sessions"]
  onNewTerminal?: () => void; // banner "New terminal" — parent spawns; the pane NEVER spawns
  headerActions?: ReactNode; // optional content between the status and terminal controls
  headerMenu?: ReactNode; // agent-only ⋯ menu (D-07): when set, SUPERSEDES the Stop button (its own Stop item lives in AgentTab). Bash panes pass nothing → inline Stop unchanged.
  exitedPrimaryLabel?: string; // exited-banner primary action label; default "New terminal"
  showExitedClose?: boolean; // default true; false hides the banner's ghost Close (D-38)
  exitedMessage?: string; // exited-banner copy override; default "Session exited (code {N})" (bash)
  exitedActions?: ReactNode; // replaces the default exited/not-found banner action group (agent resume pair); bash defaults unchanged when undefined
  dimWhenExited?: boolean; // default false (bash unchanged); true dims the terminal area once exited (agent)
  onReady?: (api: PromptInput | null) => void;
  active?: boolean; // a minimized assistant still handles terminal reports
  autoFocus?: boolean; // inbox deep link: focus once when connected
  onConnect?: () => void; // fires when conn state becomes "connected" (D-45 hook)
}

/**
 * Self-contained terminal pane: header + xterm viewport. Attach-only — the
 * pane NEVER spawns sessions (StrictMode double-mount would double-spawn).
 * No route coupling (D-12): Phase 3 re-mounts this inside TaskTabs unchanged.
 */
export function TerminalPane(props: TerminalPaneProps) {
  // A new session gets fresh connection, input and Stop state before paint.
  return <SessionTerminal key={props.sessionId} {...props} />;
}

function SessionTerminal({
  sessionId,
  label,
  status,
  onClosed,
  onSessionExit,
  onNewTerminal,
  headerActions,
  headerMenu,
  exitedPrimaryLabel,
  showExitedClose,
  exitedMessage,
  exitedActions,
  dimWhenExited,
  onReady,
  onConnect,
  active = true,
  autoFocus = false,
}: TerminalPaneProps) {
  const viewportRef = useRef<HTMLDivElement | null>(null);
  const [showKeyboard, setShowKeyboard] = useState(false);
  const keyboardId = useId();
  const [term, setTerm] = useState<Terminal | null>(null);
  const { paneRef, fullscreen, setFullscreen } = useFullscreenPane(active, (direction) => {
    // Remote navigation only moves local scrollback. Wheel and keyboard
    // events can write to the PTY, especially in alternate-screen programs.
    if (!term || term.buffer.active.type !== "normal" || !term.buffer.active.baseY) return false;
    if (direction === "top") term.scrollToTop();
    else if (direction === "bottom") term.scrollToBottom();
    else term.scrollPages(direction === "up" ? -1 : 1);
    return true;
  });
  const [conn, setConn] = useState<ConnState>({ kind: "connecting" });
  const [stopping, setStopping] = useState(false);

  const focusedSession = useRef<string | null>(null);
  useEffect(() => {
    if (!active) focusedSession.current = null;
    if (active && autoFocus && !isTV() && term && conn.kind === "connected" && focusedSession.current !== sessionId) {
      const frame = requestAnimationFrame(() => { term.focus(); focusedSession.current = sessionId; });
      return () => cancelAnimationFrame(frame);
    }
  }, [active, autoFocus, term, conn.kind, sessionId]);

  const reportReady = useEffectEvent((input: PromptInput | null) => onReady?.(input));
  const promptInputRef = useRef<ReturnType<typeof createPromptInput> | null>(null);
  const syncConnection = useRef<(connected: boolean) => void>(() => {});

  const { sendResize, retry } = useTerminalSocket({
    sessionId,
    term,
    onState: (s) => {
      syncConnection.current(s.kind === "connected");
      setConn(s);
      if (s.kind === "exited") onSessionExit?.();
      if (s.kind === "connected") onConnect?.();
    },
  });

  // ONE effect keyed on sessionId creates everything; its cleanup destroys
  // everything. StrictMode setup→cleanup→setup leaks nothing.
  useEffect(() => {
    const el = viewportRef.current;
    if (!el) return;

    const term = new Terminal({
      fontFamily: terminalFontFamily, // literal stack — CSS var() does NOT resolve in the renderer
      fontSize: terminalFontSize, // 13 (D-19)
      fontWeight: 400,
      fontWeightBold: 700,
      scrollback: 10000, // D-18 (default is only 1000)
      cursorBlink: true,
      theme: zincTheme,
      // do NOT set ignoreBracketedPasteMode — default false lets xterm wrap pastes in
      // \x1b[200~..\x1b[201~ when the app enabled CSI ?2004h; onData carries it through (D-17)
    });
    term.open(el);
    const detachTouchScroll = attachTwoFingerScroll(
      el,
      (lines, position) => scrollTerminal(term, lines, position),
      () => (el.querySelector(".xterm-screen")?.getBoundingClientRect().height ?? 0) / term.rows || terminalFontSize,
    );
    const fit = new FitAddon();
    term.loadAddon(fit);
    try {
      const webgl = new WebglAddon();
      webgl.onContextLoss(() => webgl.dispose()); // dispose → built-in DOM renderer fallback
      term.loadAddon(webgl); // AFTER open()
    } catch {
      /* WebGL unavailable → DOM renderer; visual parity required (UI-SPEC) */
    }

    // Copy-on-select (D-17) — NO copyOnSelect option exists in xterm 6; manual.
    term.onSelectionChange(() => {
      if (term.hasSelection()) {
        void navigator.clipboard.writeText(term.getSelection());
      }
    });

    // Ctrl+Shift+C / Ctrl+Shift+V — best-effort (Pitfall 8); copy-on-select
    // and native Ctrl+V are the guaranteed paths.
    term.attachCustomKeyEventHandler((e) => {
      if (isBrowserSwitchShortcut(e)) return false;
      if (e.type !== "keydown") return true;
      promptInputRef.current?.cancelSubmit();
      if (e.ctrlKey && e.shiftKey && e.code === "KeyC" && term.hasSelection()) {
        void navigator.clipboard.writeText(term.getSelection());
        e.preventDefault();
        return false;
      }
      if (e.ctrlKey && e.shiftKey && e.code === "KeyV") {
        void navigator.clipboard.readText().then((t) => term.paste(t));
        e.preventDefault();
        return false;
      }
      return true; // everything else (incl. Esc, Ctrl+B) goes to the PTY
    });

    // Resize flow: ResizeObserver → debounce 75ms → hidden-tab guard → fit →
    // send only when cols/rows changed (force=true after (re)connect).
    let lastCols = -1;
    let lastRows = -1;
    let debounceTimer: number | null = null;
    const fitAndSend = (force: boolean) => {
      // Hidden-tab guard ships now for Phase 3 TaskTabs.
      if (el.clientWidth <= 0 || el.clientHeight <= 0) return;
      fit.fit();
      if (force || term.cols !== lastCols || term.rows !== lastRows) {
        lastCols = term.cols;
        lastRows = term.rows;
        sendResize(term.cols, term.rows);
      }
    };
    const ro = new ResizeObserver(() => {
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      debounceTimer = window.setTimeout(() => fitAndSend(false), 75);
    });
    ro.observe(el);
    // Initial fit; the socket is not open yet so the send no-ops — the
    // post-connect forced send delivers the real first resize.
    fitAndSend(false);

    setTerm(term);
    const promptInput = createPromptInput(term);
    promptInputRef.current = promptInput;
    // Keep xterm and prompt submission in sync with the live socket, even
    // before React paints a disconnect. Scrollback remains readable.
    syncConnection.current = (connected) => {
      term.options.disableStdin = !connected;
      promptInput.setConnected(connected);
      if (connected) fitAndSend(true); // force server resize on every reconnect
    };
    // Capture clipboard and soft-keyboard input as well as physical keys.
    // Programmatic term.paste() does not dispatch these DOM events.
    el.addEventListener("paste", promptInput.cancelSubmit, true);
    el.addEventListener("input", promptInput.cancelSubmit, true);
    reportReady(promptInput);

    return () => {
      promptInput.dispose();
      el.removeEventListener("paste", promptInput.cancelSubmit, true);
      el.removeEventListener("input", promptInput.cancelSubmit, true);
      promptInputRef.current = null;
      reportReady(null);
      setTerm(null);
      syncConnection.current = () => {};
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      ro.disconnect();
      detachTouchScroll();
      term.dispose(); // disposes loaded addons (fit, webgl) with it
    };
  }, [sessionId, sendResize]);

  const stopSession = useStopSession();
  const handleStop = () => {
    setStopping(true); // stays disabled until exit arrives (D-14 grace window)
    stopSession.mutate(sessionId, { onError: () => setStopping(false) });
  };

  const exited = conn.kind === "exited";
  const showStop = status === "running" && !exited && conn.kind !== "not-found";
  // Agent panes render the dead terminal visually disabled (checkpoint
  // revision); the REST status covers the pre-attach render of an already
  // exited session. Bash panes (dimWhenExited unset) are unaffected.
  const dimTerminal = Boolean(dimWhenExited) && (exited || status === "exited");

  // Header status text (12px muted) — only when not cleanly connected.
  const headerStatus =
    conn.kind === "connecting"
      ? "Connecting…"
      : conn.kind === "reconnecting"
        ? "Reconnecting…"
        : conn.kind === "lost"
          ? "Connection lost"
          : conn.kind === "exited"
            ? "Exited"
            : null;

  // One banner at a time, docked under the header and above the viewport
  // (zinc-900 surface, 1px zinc-800 bottom border). Bash terminals are NEVER
  // dimmed (D-15); agent panes opt into dimWhenExited (checkpoint revision) —
  // exited history stays readable/copyable in both cases.
  let banner: ReactNode = null;
  if (conn.kind === "reconnecting") {
    banner = (
      <div className="flex shrink-0 items-center border-b border-border bg-card px-3 py-2">
        <span className="text-sm text-muted-foreground">
          Connection lost. Reconnecting…
        </span>
      </div>
    );
  } else if (conn.kind === "lost") {
    banner = (
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border bg-card px-3 py-2">
        <span className="text-sm font-medium">Waiting for Kamacu.</span>
        <span className="text-sm text-muted-foreground">
          Retrying automatically every 15 seconds.
        </span>
        <div className="ml-auto">
          <Button variant="ghost" size="sm" onClick={retry}>
            Retry connection
          </Button>
        </div>
      </div>
    );
  } else if (conn.kind === "not-found") {
    banner = (
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border bg-card px-3 py-2">
        <span className="text-sm font-medium">Session not found.</span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {exitedActions ?? (
            <>
              <Button size="sm" onClick={() => onNewTerminal?.()}>
                {exitedPrimaryLabel ?? "New terminal"}
              </Button>
              {showExitedClose !== false && (
                <Button variant="ghost" size="sm" onClick={() => onClosed?.()}>
                  Close
                </Button>
              )}
            </>
          )}
        </div>
      </div>
    );
  } else if (conn.kind === "exited") {
    banner = (
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border bg-card px-3 py-2">
        {/* Bash default: render the server's code as-is (no signal special-casing).
            Agent panes override with code-free copy (checkpoint revision). */}
        <span className="text-sm font-medium">
          {exitedMessage ?? `Session exited (code ${conn.code})`}
        </span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {exitedActions ?? (
            <>
              <Button size="sm" onClick={() => onNewTerminal?.()}>
                {exitedPrimaryLabel ?? "New terminal"}
              </Button>
              {showExitedClose !== false && (
                <Button variant="ghost" size="sm" onClick={() => onClosed?.()}>
                  Close
                </Button>
              )}
            </>
          )}
        </div>
      </div>
    );
  }

  return (
    <div
      ref={paneRef}
      data-kamacu-session={sessionId}
      className={`flex min-h-0 min-w-0 flex-col overflow-hidden border border-border bg-background has-[.xterm-helper-textarea:focus-visible]:ring-2 has-[.xterm-helper-textarea:focus-visible]:ring-blue-500 ${fullscreen ? "fixed inset-0 z-50 h-dvh pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)]" : "h-full rounded-lg"}`}
    >
      {/* Keep status and prompt messages with the title so the controls can wrap below them. */}
      <div className="flex min-h-11 shrink-0 flex-wrap items-center gap-x-2 border-b border-border px-2 md:min-h-9 md:max-lg:px-1">
        <span className="min-w-6 flex-1 truncate text-sm font-medium">{label}</span>
        {headerStatus && (
          <span className="text-xs text-muted-foreground">
            {headerStatus}
          </span>
        )}
        {headerActions}
        <div
          role="group"
          aria-label="Terminal controls"
          className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-0.5 lg:gap-1"
        >
          {/* The sessions bar announces audio status until full screen makes it inert. */}
          <AudioButton compact announceStatus={fullscreen} />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={showKeyboard ? "Hide helper keyboard" : "Show helper keyboard"}
            title={showKeyboard ? "Hide helper keyboard" : "Show helper keyboard"}
            aria-expanded={showKeyboard}
            aria-controls={showKeyboard ? keyboardId : undefined}
            onPointerDown={(event) => event.preventDefault()}
            onClick={() => setShowKeyboard((shown) => !shown)}
          >
            <Keyboard />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={fullscreen ? "Exit full screen" : "Full screen terminal"}
            title={fullscreen ? "Exit full screen" : "Full screen terminal"}
            aria-pressed={fullscreen}
            onPointerDown={(event) => event.preventDefault()}
            onClick={() => setFullscreen((expanded) => !expanded)}
          >
            {fullscreen ? <Minimize /> : <Maximize />}
          </Button>
          {/* D-07: an agent-only headerMenu (⋯) SUPERSEDES the inline Stop
              button — its own Stop item lives in AgentTab. Bash panes pass no
              headerMenu, so their inline Stop stays exactly as-is. */}
          {headerMenu ? (
            headerMenu
          ) : (
            showStop && (
              <Button
                variant="ghost"
                size="sm"
                disabled={stopping}
                onClick={handleStop}
                className="text-red-500 hover:text-red-500 max-lg:px-1"
              >
                {stopping ? "Stopping…" : "Stop"}
              </Button>
            )
          )}
        </div>
      </div>

      {banner}

      {/* Viewport — 8px inset painted in terminal background (never page
          background). Bash canvases are never dimmed (D-15); agent panes dim
          here when exited (banner stays full-contrast). Clicking anywhere in
          the viewport focuses xterm. */}
      <div
        className={`relative min-h-0 flex-1 bg-[#09090b] p-2${
          dimTerminal ? " opacity-50 brightness-75" : ""
        }`}
        tabIndex={isTV() ? 0 : undefined}
        data-tv-terminal={isTV() ? "" : undefined}
        aria-label={isTV() ? "Terminal. Press OK to send keys, Back to return to navigation." : undefined}
        onClick={() => term?.focus()}
      >
        {/* Reserve touch panning here from the first contact, before a second
            finger arrives. Taps and keyboard focus still use native clicks. */}
        <div ref={viewportRef} className="h-full w-full touch-none" />
        {conn.kind === "connecting" && (
          <Delayed>
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
              <span className="text-sm text-muted-foreground">Connecting…</span>
            </div>
          </Delayed>
        )}
      </div>
      {showKeyboard && (
        <HelperKeyboard
          id={keyboardId}
          disabled={conn.kind !== "connected"}
          applicationCursorKeys={() => term?.modes.applicationCursorKeysMode ?? false}
          onInput={(data) => {
            if (conn.kind !== "connected" || !term) return;
            promptInputRef.current?.cancelSubmit();
            term.input(data, true);
            term.focus();
          }}
        />
      )}
    </div>
  );
}
