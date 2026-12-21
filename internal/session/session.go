// Package session owns shell PTY lifetimes independent of any network
// connection. Sessions keep producing and consuming output with zero clients
// attached (TERM-05), and teardown kills the entire process tree with zero
// orphans (TERM-06).
//
// Dependency direction is enforced: this package imports neither the API nor
// the WS packages — terminal workers have no knowledge of the web transport.
package session

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/armon/circbuf"
	"github.com/creack/pty"

	"kamacu/internal/observation"
	"kamacu/internal/tmux"
)

// Status is a session lifecycle state.
type Status string

const (
	StatusRunning Status = "running"
	StatusExited  Status = "exited"
)

// Agent status tuning (D-47). Both windows are deliberate constants, not
// config: the settle window absorbs claude's final-response paint around the
// Stop hook (Pitfall 1), and the quiet threshold tolerates slow tool-output
// gaps mid-turn (the idle prompt is verified byte-silent, so this is generous).
const (
	agentSettleWindow   = 2 * time.Second
	agentQuietThreshold = 10 * time.Second
)

// Info is a JSON-ready snapshot of a session for the REST layer.
type Info struct {
	IsolationID string    `json:"isolationId,omitempty"`
	ID          string    `json:"id"`
	Label       string    `json:"label"`
	Status      Status    `json:"status"`
	ExitCode    *int      `json:"exitCode,omitempty"`
	ExitSource  string    `json:"exitSource,omitempty"` // terminal interaction or external request
	CreatedAt   time.Time `json:"createdAt"`
	TaskID      int64     `json:"taskId,omitempty"` // 0 omitted for dev sessions
	Kind        Kind      `json:"kind,omitempty"`   // "bash" or "agent"
	Engine      string    `json:"engine,omitempty"` // agent only: "claude" | "custom" — lets the status handler/UI distinguish

	// Agent-only fields (kind == "agent").
	Monitor       MonitorStatus `json:"monitor"`
	AgentStatus   string        `json:"agentStatus,omitempty"`   // working | idle | waiting | exited
	StopRequested bool          `json:"stopRequested,omitempty"` // server-initiated Stop (exit 143 renders gray, not red)

	// Orphaned restored-tmux fields (TMUX-05, D-88). These are NOT produced by
	// any live Session — the sessions REST handler synthesizes them from
	// surviving tmux_sessions rows after a Kamacu restart (ID is ""). Orphaned
	// marks "this row needs a one-shot reattach spawn"; TmuxName carries the
	// persisted session name the frontend reattaches against. Both stay zero on
	// every real in-memory session, so the wire shape is unchanged for live
	// sessions and tmux stays invisible (D-77).
	Orphaned bool   `json:"orphaned,omitempty"`
	TmuxName string `json:"tmuxName,omitempty"`

	// Global marks a global-scope session (Phase 15, GSESS-01): spawned in the
	// global root, listed under ListGlobal, stopped via StopAllForScope. Zero
	// value false omits the key for task/dev sessions — the TaskID/Kind/
	// Orphaned omitempty precedent.
	Global bool `json:"global,omitempty"`
	// The assistant has its own lifecycle, independent of Scratchpad and tasks.
	Assistant   bool   `json:"assistant,omitempty"`
	AssistantID string `json:"assistantId,omitempty"`
}

// Session is a single shell running on its own PTY. The PTY's lifetime is
// owned here: connections attach and detach freely while the process keeps
// running; only Stop or the process exiting ends a session.
//
// Exit notification contract (consumed by the WS layer, plan 02-03): select
// on Done(); when it fires, the session has fully exited and Info().ExitCode
// is final — send the 'x' frame then. Attached queues are closed by
// markExited just before Done() fires; replay via Attach still works after
// exit so late attachers can render the final output.
type Session struct {
	isolationID     string // empty for host sessions
	agentPID        int    // immutable, received from a persistent worker over its private socket
	projectID       int64
	contextDir      string // immutable context directory passed to this agent
	id              string
	label           string
	taskID          int64 // 0 = unscoped dev session; immutable after Spawn
	global          bool  // global scope (Phase 15); immutable after Spawn
	assistantID     string
	kind            Kind         // KindBash or KindAgent; immutable after Spawn
	claudeSessionID string       // agent only ("" for bash); the --session-id uuid, immutable after Spawn
	engine          string       // agent only: the resolved agent's engine ("claude" | "custom" | "" ); custom agents skip the working/waiting/idle heuristics (D-M001-2)
	codexState      *codexStatus // Codex-only lifecycle and rendered screen reducer
	codexSessionID  string       // codex only: the uuid codex mints (hook payload session_id), captured by the hook receiver; first hook wins
	agyID           string       // first Antigravity conversation seen on this terminal
	agyTail         []byte       // partial terminal title during conversation discovery
	idCaptured      bool         // the server finished discovering this worker's native ID
	tmuxName        string       // tmux-backed bash tab: the kamacu-<task>-<n> session name ("" = not tmux)
	tmuxClient      *tmux.Client // socket/config for lifecycle probes; nil unless tmuxName != ""
	killer          func() error // non-nil: how Stop terminates the underlying work (assigned ONCE
	//                              in Spawn — the per-session lifecycle property; nil = default
	//                              signal path, byte-identical pre-Phase-8 behavior)
	seq       int
	createdAt time.Time

	remote *remoteSession // server-side handle to a persistent PTY, otherwise nil
	cmd    *exec.Cmd
	ptmx   *os.File

	inputMu      sync.Mutex
	voiceMu      sync.Mutex // serializes a manual hang-up and the subsequent voice command
	lastVoice    time.Time  // protected by voiceMu
	observer     *observation.Terminal
	monitor      MonitorStatus
	mu           sync.Mutex
	ring         *circbuf.Buffer        // 1 MiB raw output ring (replay source)
	pasteMode    pasteMode              // live input mode, independent of replay retention
	conns        map[string]chan []byte // per-conn output queues, buffered 256
	status       Status
	exitCode     int
	lastWinsize  pty.Winsize // last size applied to the PTY (jiggle detection)
	setsizeCalls int         // recorded pty.Setsize invocations (test observability)

	// Agent status state machine (D-47); all zero/unused for KindBash.
	lastActivity    time.Time  // effective output/input activity for working-vs-idle
	waiting         bool       // sticky until attach/stdin/Stop-hook/exit
	hooksAlive      bool       // set by SessionStart hook POST; gates the BEL fallback
	stopHookAt      time.Time  // last Stop hook — settle window anchor (Pitfall 1)
	lastInputSource string     // keyboard versus inbox/API input; passive terminal reports do not change it
	exitSource      string     // frozen on exit, or chosen by an explicit stop request
	stopRequested   bool       // Stop() was called server-side (exit-143-is-gray)
	bel             belScanner // OSC-aware bare-BEL scanner, state across chunks
	detachedAlive   bool       // tmux only: attach client exited but has-session said alive
	//                          (manual Ctrl+B d) — recorded for Phase 9's resume reconcile

	done      chan struct{} // closed after the exit watcher finishes
	pumpDone  chan struct{} // closed once the final PTY output has been consumed
	termGrace time.Duration // D-14 grace between SIGTERM and SIGKILL
	stopOnce  sync.Once
	onExit    func() // immutable; called after exit state is published, outside mu
}

// pump reads the PTY master and fans every chunk out to the ring and to all
// attached connection queues. Any read error (EIO on Linux once the child
// exits — Pitfall 5) is treated as end-of-stream: the pump returns and NEVER
// decides exit status; the exit watcher is the single authoritative exit
// event.
func (s *Session) pump() {
	defer close(s.pumpDone)
	buf := make([]byte, 4096)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			s.mu.Lock()
			if s.observer != nil {
				s.observer.Feed(chunk)
			}
			s.noteAgentOutputLocked(chunk)
			s.broadcastLocked(chunk)
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) broadcastLocked(chunk []byte) {
	if s.engine == "antigravity" && s.agyID == "" {
		s.captureAntigravityTitle(chunk)
	}
	s.pasteMode.feed(chunk, s.ring.TotalWritten())
	_, _ = s.ring.Write(chunk)
	for id, q := range s.conns {
		select {
		case q <- chunk:
		default:
			// Slow consumer (stalled browser): drop the connection so
			// the pump never blocks. It reconnects with fresh replay.
			delete(s.conns, id)
			close(q)
		}
	}
}

// waitExit reaps the child. cmd.Wait() is the single authoritative exit
// event: it captures the exit code (signaled exits reported as 128+signal,
// shell convention), transitions the session, and only then closes the PTY
// master and Done().
func (s *Session) waitExit() {
	_ = s.cmd.Wait()
	code := s.cmd.ProcessState.ExitCode()
	if ws, ok := s.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		code = 128 + int(ws.Signal())
	}
	if s.tmuxName != "" && s.tmuxClient != nil {
		// tmux exits 0 on both exit and detach. Preserve a manual detach.
		// For an explicit stop, new-session -A can race the first kill and
		// recreate the shell. Once the attach client is gone, it can no
		// longer recreate it. Retry only if the exact name is still alive.
		if alive, err := s.tmuxClient.HasSession(context.Background(), s.tmuxName); err == nil && alive {
			s.mu.Lock()
			stopping := s.stopRequested
			s.mu.Unlock()
			if stopping {
				alive = s.tmuxClient.KillSession(context.Background(), s.tmuxName) != nil
			}
			s.mu.Lock()
			s.detachedAlive = alive
			s.mu.Unlock()
		}
	}
	if s.tmuxName == "" {
		// Drain final output (including the Codex resume footer) before
		// publishing exit, even if a descendant holds the PTY open.
		timer := time.NewTimer(time.Second)
		select {
		case <-s.pumpDone:
		case <-timer.C:
		}
		timer.Stop()
	}
	s.markExited(code)
	if s.onExit != nil {
		s.onExit()
	}
	_ = s.ptmx.Close() // AFTER Wait — the pump's Read already returned EIO
	close(s.done)
}

// markExited transitions the session to exited and closes every attached
// queue. Queues are removed from the map under the same mutex the pump uses,
// so the pump can never send on a closed channel.
func (s *Session) markExited(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusExited {
		return
	}
	s.status = StatusExited
	s.exitCode = code
	if !s.stopRequested {
		s.exitSource = s.lastInputSource
		if s.exitSource == "" {
			s.exitSource = "external"
		}
	}
	for id, q := range s.conns {
		delete(s.conns, id)
		close(q)
	}
}

// Info returns a JSON-ready snapshot. ExitCode is nil while running.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind := s.kind
	if kind == "" {
		kind = KindBash // legacy zero value: bash
	}
	info := Info{
		IsolationID: s.isolationID,
		ID:          s.id,
		Label:       s.label,
		Status:      s.status,
		CreatedAt:   s.createdAt,
		TaskID:      s.taskID,
		Global:      s.global,
		Assistant:   s.assistantID != "",
		AssistantID: s.assistantID,
		Kind:        kind,
	}
	if s.kind == KindAgent {
		info.AgentStatus = s.agentStatusLocked()
		info.Monitor = s.monitor
		info.Engine = s.engine
	}
	info.StopRequested = s.stopRequested
	if s.status == StatusExited {
		code := s.exitCode
		info.ExitCode = &code
		info.ExitSource = s.exitSource
	}
	return info
}

// ClaudeSessionID returns the uuid passed to claude as --session-id at spawn
// (the Phase 5 --resume key). Empty for bash sessions.
func (s *Session) ClaudeSessionID() string {
	return s.claudeSessionID
}

// CodexSessionID returns the uuid codex minted for its own session, captured
// from the first hook payload's session_id by the hook receiver (codex, unlike
// claude, owns its id — the restart-resume key for `codex resume <id>`). Empty
// until a hook fires (e.g. the hooks are still untrusted in the codex TUI).
func (s *Session) CodexSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codexSessionID
}

// SetCodexSessionID records codex's own session uuid from a hook payload.
// FIRST capture wins: the initial SessionStart of the kamacu-spawned
// conversation is the resume key, and a later hook from a codex-side /resume
// picker must not silently retarget kamacu's persisted id.
func (s *Session) SetCodexSessionID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.codexSessionID == "" {
		s.codexSessionID = id
	}
}

// TmuxName returns the tmux session name for tmux-backed tabs ("" otherwise).
func (s *Session) TmuxName() string { return s.tmuxName }

// DetachedAlive reports whether the attach client exited while the tmux
// session stayed alive (manual detach). Phase 9 reads this for resume.
func (s *Session) DetachedAlive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.detachedAlive
}

// noteAgentOutputLocked dispatches Codex output to its screen reducer.
// Other engines retain the original output activity and bell heuristics:
// the OSC-aware BEL fallback (hooks-dead mode only — Pitfall 2) and the
// settle-gated activity timestamp. Output NEVER clears waiting, and never
// counts as activity inside the post-Stop settle window (Pitfall 1).
// Caller holds s.mu. No-op for bash sessions.
func (s *Session) noteAgentOutputLocked(chunk []byte) {
	if s.observer != nil {
		return
	}
	if s.kind != KindAgent {
		return
	}
	if s.engine == "codex" {
		s.noteCodexOutputLocked(chunk)
		if !s.hooksAlive && !s.waiting {
			s.lastActivity = time.Now()
		}
		return
	}
	if bare := s.bel.scan(chunk); bare > 0 && !s.hooksAlive {
		s.waiting = true // BEL fallback ONLY while hooks are not confirmed alive
	}
	if !s.waiting && time.Since(s.stopHookAt) > agentSettleWindow {
		s.lastActivity = time.Now() // output -> working, post-settle, never from waiting
	}
}

// SetWaiting marks the agent as needing input (Notification hook:
// permission_prompt / elicitation_dialog). Sticky against output.
func (s *Session) SetWaiting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = true
}

// SetLabel renames the session's display label under the session mutex. The
// label was set-once at Spawn (D-01); this is the rename write path making it
// mutable. Info() already reads s.label under the same s.mu, so the next
// Info()/List/ListByTask snapshot returns the new label with no other change.
// No kind/tmux gating here — the handler decides which sessions are renamable;
// this is a plain guarded field write.
func (s *Session) SetLabel(label string) {
	if s.remote != nil {
		_, _ = s.command(WorkerCommand{Op: "label", Text: label})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.label = label
}

// SetIdle marks turn end (Stop hook): waiting clears, the status computes
// idle IMMEDIATELY (activity zeroed), and the settle window opens so the
// final response paint cannot flip idle back to working (Pitfall 1).
func (s *Session) SetIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = false
	if s.engine == "codex" {
		c := s.codexStateLocked()
		c.active, c.lifecycle = false, true
		c.ignoreCurrentScreen()
	}
	s.stopHookAt = time.Now()
	s.lastActivity = time.Time{}
}

// MarkHooksAlive records positive confirmation that the hook pipeline works
// (SessionStart hook POST). From then on the BEL fallback is ignored.
func (s *Session) MarkHooksAlive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooksAlive = true
}

// ClearWaitingOnAttach clears a waiting agent to idle when a client attaches
// (D-45 — opening the task's agent tab acknowledges the prompt). Strict
// no-op for bash sessions and non-waiting agents. Codex permission requests
// remain pending across attaches/reconnects until answered or the turn ends.
func (s *Session) ClearWaitingOnAttach() {
	if s.observer != nil || s.remote != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kind == KindAgent && s.engine != "codex" && s.waiting {
		s.waiting = false
		s.lastActivity = time.Time{} // -> idle
	}
}

// agentStatusLocked lazily computes the D-47 status. No ticker goroutine —
// the 5s poll is the only consumer. Caller holds s.mu.
func (s *Session) agentStatusLocked() string {
	if s.observer != nil || s.remote != nil {
		if s.status == StatusExited {
			return "exited"
		}
		return terminalAgentStatus(s.observationLocked(), s.monitor, time.Now())
	}
	if s.status == StatusExited {
		return "exited"
	}
	if s.engine == "codex" {
		return s.codexStatusLocked()
	}
	if s.waiting {
		return "waiting"
	}
	if !s.lastActivity.IsZero() && time.Since(s.lastActivity) < agentQuietThreshold {
		return "working"
	}
	return "idle"
}

// Attach subscribes a connection to the session's output. The ring-buffer
// replay is queued as the channel's FIRST item inside the same critical
// section that registers the queue, so there is no gap or duplication versus
// the live stream (Pitfall 6). If the session already exited, the returned
// channel carries the replay and is then closed, letting a late attacher
// render the final output.
func (s *Session) Attach(connID string) <-chan []byte {
	return s.attach(connID, false)
}

// AttachTerminal restores input modes for an interactive terminal. Raw output
// subscribers use Attach and receive the original PTY bytes.
func (s *Session) AttachTerminal(connID string) <-chan []byte {
	return s.attach(connID, true)
}

func (s *Session) attach(connID string, restoreModes bool) <-chan []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := make(chan []byte, 256)
	replay := s.ring.Bytes()
	var frame []byte
	firstRetained := s.ring.TotalWritten() - int64(len(replay))
	if restoreModes && s.status == StatusRunning && s.pasteMode.enabled && s.pasteMode.enabledAt < firstRetained {
		// Prepend so a partial escape at the end of replay can still be
		// completed by the next live chunk.
		frame = make([]byte, 0, len(enableBracketedPaste)+len(replay))
		frame = append(frame, enableBracketedPaste...)
	}
	q <- append(frame, replay...)
	if s.status == StatusExited {
		close(q)
		return q
	}
	s.conns[connID] = q
	return q
}

// Detach unsubscribes a connection. The PTY is untouched — that IS TERM-05.
func (s *Session) Detach(connID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q, ok := s.conns[connID]; ok {
		delete(s.conns, connID)
		close(q)
	}
}

// WriteInput writes raw input bytes to the PTY. Errors if the session exited.
// For agents, user input clears waiting and marks the session working.
// Automatic terminal reports are forwarded without changing agent status.
func (s *Session) WriteInput(p []byte) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.remote != nil {
		_, err := s.command(WorkerCommand{Op: "input", Body: p})
		return err
	}
	return s.writeInput(p, "terminal")
}

// writeInput requires inputMu; a whole message can hold it across paste/Enter.
func (s *Session) writeInput(p []byte, source string) error {
	s.mu.Lock()
	if s.status == StatusExited {
		s.mu.Unlock()
		return errors.New("session exited")
	}
	if s.kind == KindAgent && isUserInput(p) {
		s.lastInputSource = source
		if s.observer != nil {
			s.observer.Input()
		}
		s.waiting = false
		s.lastActivity = time.Now()
		if s.engine == "codex" {
			c := s.codexStateLocked()
			c.active = true
			c.endedAt = time.Time{}
			c.ignoreCurrentScreen()
		}
	}
	s.mu.Unlock()
	_, err := s.ptmx.Write(p)
	return err
}

// Snapshot returns a copy of the current ring contents. This method is the
// Phase 4 seam: the WS layer must only ever consume Attach/Snapshot — never
// reach into the ring — so a headless-VT-emulator snapshot can be swapped in
// behind the same signature.
func (s *Session) Snapshot() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.ring.Bytes()...)
}

// Done returns a channel closed after the exit watcher finishes. Once it
// fires, Info().ExitCode is final.
func (s *Session) Done() <-chan struct{} {
	return s.done
}

// Resize applies a new PTY size.
//
// Contract for the WS handler (plan 02-03): pass forceRedraw=true exactly
// ONCE per attach — on the first resize frame after each attach — and false
// for every later resize. The kernel sends SIGWINCH only when the winsize
// actually CHANGES (man7 TIOCSWINSZ), so when a reattaching client's fitted
// size equals the PTY's current size, the only way to make full-screen
// programs repaint the replayed scrollback is a "jiggle": two real size
// changes (rows-1, then rows). The once-per-attach debounce matters because
// resize storms duplicate TUI output (claude-code resize-storm bug #49086).
func (s *Session) Resize(cols, rows uint16, forceRedraw bool) error {
	if s.remote != nil {
		_, err := s.command(WorkerCommand{Op: "resize", Cols: cols, Rows: rows, Force: forceRedraw})
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusExited {
		return errors.New("session exited")
	}
	if cols == 0 || rows == 0 {
		return errors.New("terminal dimensions must be positive")
	}
	want := pty.Winsize{Rows: rows, Cols: cols}
	if want != s.lastWinsize {
		// A real change delivers SIGWINCH by itself.
		return s.setsizeLocked(want)
	}
	if !forceRedraw || rows == 1 {
		return nil
	}
	// Same size + forceRedraw: jiggle through rows-1 so two real changes
	// fire SIGWINCH and the foreground program performs a full repaint.
	if err := s.setsizeLocked(pty.Winsize{Rows: rows - 1, Cols: cols}); err != nil {
		return err
	}
	return s.setsizeLocked(want)
}

// setsizeLocked applies ws to the PTY and records it. Caller holds s.mu.
func (s *Session) setsizeLocked(ws pty.Winsize) error {
	s.setsizeCalls++
	if err := pty.Setsize(s.ptmx, &ws); err != nil {
		return err
	}
	if s.observer != nil {
		s.observer.Resize(int(ws.Cols), int(ws.Rows))
	}
	s.lastWinsize = ws
	if s.codexState != nil && s.codexState.terminal != nil && ws.Cols > 0 && ws.Rows > 0 {
		cols, rows := codexObserverSize(int(ws.Cols), int(ws.Rows))
		s.codexState.terminal.Resize(cols, rows)
	}
	return nil
}

// Stop tears the session down per D-14: SIGTERM to every process group in
// the shell's session, a grace window (default 5s), then SIGKILL to anything
// remaining. Idempotent — concurrent and repeated calls are safe — and
// blocks until the exit watcher has finished.
//
// The whole SESSION is signaled, not just the leader's process group:
// interactive bash enables job control, so children like `sleep 300 &` live
// in their own process groups and would survive a kill(-leaderPGID) (TERM-06
// would silently break). Known limit (shared with every terminal
// multiplexer): a child that itself calls setsid() escapes the session and
// cannot be caught.
func (s *Session) Stop() { s.stop("external") }

// StopFromTerminal records an explicit stop from the browser terminal controls.
func (s *Session) StopFromTerminal() { s.stop("terminal") }

func (s *Session) stop(source string) {
	select {
	case <-s.done:
		return // already exited — nothing to do
	default:
	}
	s.stopOnce.Do(func() {
		// Server-initiated stop: the resulting exit (143 after SIGTERM) was
		// asked for — the UI renders it gray, never red (research OQ4).
		s.mu.Lock()
		if s.status == StatusExited {
			s.mu.Unlock()
			return
		}
		s.stopRequested = true
		s.exitSource = source
		s.mu.Unlock()
		if s.remote != nil {
			s.stopWorker(source)
			return
		}
		if s.killer != nil {
			// Per-session stop strategy (assigned at Spawn): for tmux tabs this is
			// kill-session, which ends the inner shell, the tmux session, and (when
			// last) the server atomically — signals can only ever reach the attach
			// client because the tmux server daemonizes out of the /proc session
			// sweep's reach (the proven "Stop doesn't stop" trap).
			if err := s.killer(); err == nil {
				select {
				case <-s.done: // server drops the client → attach client exits → waitExit fires
					return
				case <-time.After(s.termGrace):
				}
			}
			// tmux CLI failed or the client didn't die: fall through to signals —
			// at minimum the attach client dies and the tab shows exited.
		}
		s.signalSession(syscall.SIGTERM)
		select {
		case <-s.done:
		case <-time.After(s.termGrace):
			s.signalSession(syscall.SIGKILL)
		}
	})
	<-s.done
	if s.remote != nil {
		return
	}
	// Defense in depth: the leader is reaped, but a group forked at the exact
	// moment of the kill sweep could linger. Sweep until the session is empty
	// (bounded; normally zero iterations).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		groups := sessionPGIDs(s.cmd.Process.Pid)
		if len(groups) == 0 {
			return
		}
		for _, pgid := range groups {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// signalSession sends sig to every process group in the child's session,
// always including the leader's own group (PGID == PID, since pty.Start made
// the child a session leader). ESRCH is ignored.
func (s *Session) signalSession(sig syscall.Signal) {
	pid := s.cmd.Process.Pid
	leaderSignaled := false
	for _, pgid := range sessionPGIDs(pid) {
		if pgid == pid {
			leaderSignaled = true
		}
		_ = syscall.Kill(-pgid, sig)
	}
	if !leaderSignaled {
		_ = syscall.Kill(-pid, sig)
	}
}

// sessionPGIDs returns the distinct process-group IDs of every live process
// whose session ID equals sid, scanned from /proc.
//
// Why this exists: the spawned shell is interactive (its stdio is a PTY), so
// bash enables job control and every pipeline — foreground or background —
// runs in its OWN process group within the shell's session. Signaling only
// -leaderPGID would orphan background children like `sleep 300 &`. Teardown
// therefore signals every group in the session.
func sessionPGIDs(sid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	seen := make(map[int]struct{})
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // process vanished mid-scan
		}
		// Format: pid (comm) state ppid pgrp session ... — comm may contain
		// spaces or parens, so parse from the LAST ')'.
		stat := string(raw)
		i := strings.LastIndexByte(stat, ')')
		if i < 0 {
			continue
		}
		fields := strings.Fields(stat[i+1:])
		if len(fields) < 4 {
			continue
		}
		// fields (after the comm field): [0]=state [1]=ppid [2]=pgrp [3]=session
		pgrp, err1 := strconv.Atoi(fields[2])
		sess, err2 := strconv.Atoi(fields[3])
		if err1 != nil || err2 != nil {
			continue
		}
		if sess == sid {
			seen[pgrp] = struct{}{}
		}
	}
	out := make([]int, 0, len(seen))
	for pgid := range seen {
		out = append(out, pgid)
	}
	return out
}
