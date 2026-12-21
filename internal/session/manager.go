package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/isolation"
	"kamacu/internal/pi"
	"kamacu/internal/tmux"
)

// ErrStillRunning is returned by Remove for sessions that have not exited.
var ErrStillRunning = errors.New("session still running")

// ErrNotFound is returned by Remove for unknown session IDs.
var ErrNotFound = errors.New("session not found")

// ErrTmuxNotFound is returned by Spawn when a tmux-backed session is requested
// but the tmux binary no longer resolves on PATH. The API layer maps it to the
// honest D-84 error copy — never a silent fallback to plain bash.
var ErrTmuxNotFound = errors.New("tmux not found")

// kamacuEnvNames must never leak from a parent Kamacu process. Every agent
// gets fresh task/session identity. Hook credentials are engine-specific.
var kamacuEnvNames = map[string]bool{
	"KAMACU_SESSION_ID":      true,
	"KAMACU_TASK_ID":         true,
	"KAMACU_PROJECT_CONTEXT": true,
	"KAMACU_HOOK_TOKEN":      true,
	"KAMACU_HOOK_BASE":       true,
}

// stripKamacuEnv removes inherited instance identity and credentials before
// the launch path injects values belonging to this server and session.
func stripKamacuEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if kamacuEnvNames[name] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Manager owns every live Session. Lifecycle transitions (spawn / exit /
// remove) each live in a single method so Phase 4 can add DB writes inside
// them without restructuring.
type Manager struct {
	workers       *workerPool // enabled once by kamacu serve, before accepting requests
	agentLaunch   sync.Mutex
	vmProjects    sync.Map // project id → *sync.RWMutex
	taskLifecycle sync.Map // task id → *sync.Mutex, shared by spawn and Inbox completion

	agentReady    func(int64) error
	mu            sync.Mutex
	changed       chan struct{} // closed and replaced on each lifecycle transition
	sessions      map[string]*Session
	counter       int           // monotonic global "bash #N" label counter; never reused
	taskCounters  map[int64]int // per-task "Bash N" label counters; never reused or reset
	globalCounter int           // global-scope "Bash N" label counter; never reused (Phase 15)
	seq           int           // global spawn order, List sort tiebreak
	agentCfg      AgentConfig   // set once at startup; read (copied) at agent spawn
	tmuxClient    *tmux.Client  // set once at startup; socket/config for tmux-backed spawns
}

// NewManager returns an empty Manager.
func NewManager() *Manager {
	return &Manager{
		changed:      make(chan struct{}),
		sessions:     make(map[string]*Session),
		taskCounters: make(map[int64]int),
	}
}

// SpawnOpts configures a new session.
type SpawnOpts struct {
	// VM is prepared by the host isolation manager, never decoded from a
	// client request. Its command already includes the guest user and argv.
	VM *isolation.Launch
	// Recovery ties a worker to the original task generation and records
	// which engine-specific conversation discovery must resume at startup.
	TaskCreatedAt   string
	CaptureID       bool
	PiSessionID     string
	ProjectID       int64
	Cwd             string // "" -> user home (preserves Phase 2 /terminal dev behavior)
	ProjectFolder   bool   // cwd is a project's shared folder, which may have no Git repository
	TaskID          int64  // 0 -> unscoped dev session, label "bash #N" (global counter)
	Kind            Kind   // zero value = KindBash (full Phase 2/3 backward compatibility)
	ResumeSessionID string // agent-only: spawn `claude --resume <id>` instead of minting a new --session-id (RCVR-02, D-55)
	// ExtraArgs is agent-only: tokenized settings extras, appended after the
	// fixed flags (AGENT-01). Used only by the claude engine path.
	ExtraArgs []string
	// AgentEngine selects the agent spawn path (M001). "claude" (or "" for
	// back-compat) runs the full claude argv (session-id/resume/--settings hook
	// overlay); "custom" runs AgentArgs as a plain command in the worktree.
	AgentEngine string
	// AgentArgs is custom-engine-only: the already-split argv tokens (binary
	// name at [0]) from the project's agent command template, placeholder-
	// substituted and tokenized by the API handler. The claude path ignores
	// this (it builds its own argv). Kept as a leaf concern: session does
	// LookPath(args[0]) + exec.Command, no settings import.
	AgentArgs []string
	// Shell is bash-only: the settings shell; "" keeps the $SHELL fallback
	// (back-compat for direct-Spawn tests).
	Shell string
	// TmuxName is bash-only: when set, the session runs `tmux new-session -A`
	// (attach-or-create) for this exact session name on the dedicated Kamacu
	// socket instead of a plain shell. Minted and persisted by the HTTP handler
	// (kamacu-<task>-<n>); "" = plain shell. Mutually exclusive with Shell.
	TmuxName string
	// Global marks the session as global-scope (Phase 15, GSESS-01): it runs
	// in the global root, lists under ListGlobal(), and stops under
	// StopAllForScope(). Zero value false = current task/dev behavior —
	// the flag rides the Kind/Shell/TmuxName back-compat precedent and is
	// opaque to the PTY/argv machinery.
	Global      bool
	AssistantID string // stable per agent, independent of each terminal launch
}

// SetAgentConfig installs the agent spawn configuration (hook receiver
// origin, per-instance token, optional claude binary override). Called once
// at startup before any agent spawn.
func (m *Manager) SetAgentConfig(cfg AgentConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agentCfg = cfg
}

// ClaudeBinaryOverride reports the server's --claude-bin setting for the
// agent list's executable check. An empty value means to look up "claude".
func (m *Manager) ClaudeBinaryOverride() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentCfg.ClaudeBin
}

// SetTmuxClient installs the tmux socket/config the Manager spawns tmux-backed
// sessions against. Called once at startup, before any spawn.
func (m *Manager) SetTmuxClient(c tmux.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tmuxClient = &c
}

// Spawn starts a new session on its own PTY. KindBash (the zero value) runs
// an interactive shell — opts.Shell (the settings value, LookPath-resolved)
// when set, else the $SHELL/`/bin/bash` fallback — cwd opts.Cwd (the user's
// home directory when empty), with an explicit minimal environment (never
// inherited blindly). KindAgent runs the selected engine in the task worktree
// with the inherited environment and any enabled task context.
// pty.StartWithSize starts the child in a new session with the PTY as
// controlling terminal, so the child is session leader and PGID == child PID
// — no SysProcAttr needed.
//
// A non-empty Cwd is validated BEFORE any PTY allocation: a deleted worktree
// must produce the clean "couldn't start a session" path, not a confusing
// shell error, and must never register a session. Agents additionally require
// a non-empty Cwd.
func (m *Manager) Spawn(opts SpawnOpts) (result *Session, resultErr error) {
	start := time.Now()
	slog.Debug("session spawn started", "task", opts.TaskID, "kind", opts.Kind)
	defer func() {
		id := ""
		if result != nil {
			id = result.Info().ID
		}
		slog.Debug("session spawn finished", "session", id, "task", opts.TaskID, "duration_ms", time.Since(start).Milliseconds(), "error", resultErr)
	}()

	m.mu.Lock()
	ready := m.agentReady
	m.mu.Unlock()
	if opts.AssistantID != "" && (opts.Kind != KindAgent || opts.Global || opts.TaskID != 0 || uuid.Validate(opts.AssistantID) != nil) {
		return nil, errors.New("assistant requires a standalone agent and valid conversation ID")
	}
	// The assistant is an interactive client of Kamacu. It doesn't publish
	// task observations or send the conversation to the monitoring model.
	if opts.Kind == KindAgent && opts.AssistantID == "" && opts.VM == nil && ready != nil {
		if err := ready(opts.TaskID); err != nil {
			return nil, err
		}
	}
	kind := opts.Kind
	if kind == "" {
		kind = KindBash
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir: %w", err)
	}
	// Agents require a working directory before any PTY work.
	if kind == KindAgent && opts.Cwd == "" {
		return nil, fmt.Errorf("agent sessions require a working directory")
	}
	// Resume is agent-only: only the claude CLI takes --resume.
	if opts.ResumeSessionID != "" && kind != KindAgent {
		return nil, fmt.Errorf("resume requires an agent session")
	}
	// tmux-backed sessions are bash tabs only — agents never run under tmux.
	if opts.TmuxName != "" && kind != KindBash {
		return nil, fmt.Errorf("tmux sessions are bash-only")
	}
	dir := home
	if opts.Cwd != "" {
		fi, err := os.Stat(opts.Cwd)
		if err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("working directory does not exist: %s", opts.Cwd)
		}
		dir = opts.Cwd
	}

	// The kamacu session id is generated up front: an agent's settings
	// overlay embeds it in the hook receiver URL before the process starts.
	id := uuid.NewString()

	var cmd *exec.Cmd
	var claudeSessionID, contextDir string
	var tc *tmux.Client // non-nil only on the tmux spawn branch
	if opts.VM != nil {
		if opts.TaskID <= 0 || opts.Global || opts.ProjectFolder || opts.AssistantID != "" || opts.TmuxName != "" ||
			opts.VM.Cmd == nil || uuid.Validate(opts.VM.Machine) != nil || len(opts.ExtraArgs) != 0 {
			return nil, errors.New("invalid isolated task launch")
		}
		cmd = opts.VM.Cmd
	} else if kind == KindAgent {
		m.mu.Lock()
		cfg := m.agentCfg
		m.mu.Unlock()

		isClaude := opts.AgentEngine == "" || opts.AgentEngine == "claude"
		if !isClaude {
			if len(opts.AgentArgs) == 0 {
				return nil, fmt.Errorf("custom agent spawn has no command")
			}
			bin, lperr := exec.LookPath(opts.AgentArgs[0])
			if lperr != nil {
				return nil, fmt.Errorf("agent binary not found on PATH: %w", lperr)
			}
			args := opts.AgentArgs[1:]
			// Codex engine (verified against codex 0.157.0): kamacu's status
			// hooks ride the exclusive ~/.codex/kamacu.config.toml PROFILE
			// layer (nothing merged into user config), selected by prepending
			// `-p kamacu` after the binary and BEFORE every handler token —
			// the resume subcommand append included — so user-edited command
			// tokens can never separate the flag from its subcommand.
			if opts.AgentEngine == "codex" {
				// Inline mode keeps conversation output in xterm scrollback.
				// The alternate screen has no history, even with scrollback enabled.
				prefix := []string{"--no-alt-screen"}
				// Preserve optional artifact/MCP tools independently of monitoring.
				if cfg.CodexMCPEnvArgs != nil {
					envArgs, err := cfg.CodexMCPEnvArgs(bin, dir)
					if err != nil {
						return nil, fmt.Errorf("configure Codex MCP environment: %w", err)
					}
					prefix = append(prefix, envArgs...)
				}
				args = append(prefix, args...)
			}
			cmd = exec.Command(bin, args...)
			cmd.Dir = dir
			// Same env posture as the claude path: inherit everything the user's
			// terminal would have, then pin terminal identity (D-52). The opencode
			// engine reuses this custom command-render arm (opencode can't take a
			// per-instance hook command via argv — its hooks come from an on-disk
			// plugin), but additionally gets the D014 env contract
			// (KAMACU_SESSION_ID / KAMACU_HOOK_TOKEN / KAMACU_HOOK_BASE) so that
			// plugin can curl the hook receiver back with claude-compatible event
			// names. The codex engine gets the same D014 contract for its
			// env-gated kamacu.config.toml hooks (keeping the token out of argv,
			// unlike claude's --settings overlay). Custom agents get none of
			// hook credentials: their injection is engine-gated, and the inherited base is
			// filtered first (D-63) so a parent Kamacu process's exported
			// values — HOOK_TOKEN is a secret — never leak into arbitrary
			// custom-agent children.
			envExtra := []string{"TERM=xterm-256color", "COLORTERM=truecolor"}
			switch opts.AgentEngine {
			case "opencode":
				envExtra = append(envExtra,
					"KAMACU_SESSION_ID="+id, // minted at the top of Spawn; same id the settings overlay would embed
					"KAMACU_HOOK_TOKEN="+cfg.Token,
					"KAMACU_HOOK_BASE="+cfg.BaseURL, // D014
				)
			case "pi":
				agentDir, err := pi.AgentDir(home, os.Getenv("PI_CODING_AGENT_DIR"))
				if err != nil {
					return nil, fmt.Errorf("resolve Pi agent directory: %w", err)
				}
				envExtra = append(envExtra, "PI_CODING_AGENT_DIR="+agentDir)
				fallthrough
			case "antigravity":
				if cfg.MCPEnabled != nil {
					enabled, err := cfg.MCPEnabled(opts.AgentEngine)
					if err != nil {
						return nil, fmt.Errorf("read %s integration status: %w", opts.AgentEngine, err)
					}
					if enabled {
						envExtra = append(envExtra, "KAMACU_HOOK_TOKEN="+cfg.Token, "KAMACU_HOOK_BASE="+cfg.BaseURL)
					}
				}
			case "codex":
				envExtra = append(envExtra,
					"KAMACU_SESSION_ID="+id, // the env-gated profile hooks POST back to /api/hooks/sessions/<this id>
					"KAMACU_HOOK_TOKEN="+cfg.Token,
					"KAMACU_HOOK_BASE="+cfg.BaseURL, // D014 contract, shared with opencode
				)
			}
			// D-63: strip inherited KAMACU_* BEFORE the opencode gate's
			// envExtra injection above — see stripKamacuEnv. The
			// append-last-value-wins idiom is preserved: when the opencode
			// gate supplied fresh values they still win over anything
			// inherited; custom agents see neither the parent's values nor
			// injected ones.
			cmd.Env = append(stripKamacuEnv(os.Environ()), envExtra...)
		} else {
			// Resume reuses the stored id (verified v2.1.173: --resume keeps the
			// same session id, never forks); a fresh spawn mints a new one
			// (D-55 newest-wins). NEVER pass --fork-session (it forks a new id,
			// orphaning tasks.claude_session_id) and NEVER combine --resume with
			// --session-id.
			claudeSessionID = opts.ResumeSessionID
			if claudeSessionID == "" {
				// A sign-in-only run may not have written a transcript yet.
				claudeSessionID = opts.AssistantID
			}
			if claudeSessionID == "" {
				claudeSessionID = uuid.NewString() // deterministic Phase 5 --resume key
			}
			idFlag := "--session-id"
			if opts.ResumeSessionID != "" {
				idFlag = "--resume"
			}
			bin := cfg.ClaudeBin
			if bin == "" {
				bin, err = exec.LookPath("claude")
				if err != nil {
					return nil, fmt.Errorf("claude binary not found on PATH: %w", err)
				}
			}
			cmd = exec.Command(bin, idFlag, claudeSessionID)
			cmd.Dir = dir
			// D-52: the agent inherits EVERYTHING the user's terminal would have
			// (auth, MCP servers, node shims), then pins terminal identity. This
			// deliberately differs from bash sessions' minimal explicit env.
			// MCP children need the current server's connection settings too.
			// Append after inherited values so nested servers cannot pass stale ones.
			cmd.Env = append(stripKamacuEnv(os.Environ()), "TERM=xterm-256color", "COLORTERM=truecolor",
				"KAMACU_HOOK_TOKEN="+cfg.Token,
				"KAMACU_HOOK_BASE="+cfg.BaseURL,
			)
		} // end claude-engine branch (M001)
		// With an explicit environment, cmd.Dir changes the OS cwd but
		// leaves the server's PWD in place. Some CLIs (including OpenCode)
		// use PWD as their session directory. Keep both in sync.
		cmd.Env = append(cmd.Env, "PWD="+dir)
		if cfg.ALSAConfig != "" && os.Getenv("ALSA_CONFIG_PATH") == "" {
			cmd.Env = append(cmd.Env, "ALSA_CONFIG_PATH="+cfg.ALSAConfig)
		}
		if cfg.ProjectContext != nil && (opts.AssistantID != "" || opts.ProjectID > 0 && opts.TaskID > 0) {
			path, err := cfg.ProjectContext(opts.TaskID, opts.AgentEngine)
			if err != nil {
				return nil, fmt.Errorf("resolve project context: %w", err)
			}
			if path != "" {
				contextDir = path
				cmd.Env = append(cmd.Env, "KAMACU_PROJECT_CONTEXT="+path)
			}
		}
	} else if opts.TmuxName != "" {
		// tmux-backed tab (TMUX-02): the attach client is just another
		// full-screen PTY child. LookPath-before-PTY posture preserved (D-84
		// honest error, never silent bash fallback).
		m.mu.Lock()
		tc = m.tmuxClient
		m.mu.Unlock()
		if tc == nil {
			return nil, fmt.Errorf("tmux client not configured")
		}
		bin, err := exec.LookPath("tmux")
		if err != nil {
			return nil, ErrTmuxNotFound
		}
		cmd = exec.Command(bin, tc.NewSessionArgs(opts.TmuxName, dir)...)
		cmd.Dir = dir
		// Same explicit allow-list as the plain-shell arm. SHELL is the USER'S
		// shell, which tmux's default-shell inherits for the inner shell —
		// never the tmux binary path. The explicit list is also the env scrub:
		// TMUX/TMUX_PANE can never leak in.
		cmd.Env = []string{
			"TERM=xterm-256color",
			"COLORTERM=truecolor",
			"HOME=" + home,
			"PATH=" + os.Getenv("PATH"),
			"LANG=" + os.Getenv("LANG"),
			"USER=" + os.Getenv("USER"),
			"SHELL=" + os.Getenv("SHELL"),
		}
		// The tmux probes, reattach and kill commands inherit the server's
		// socket directory. Use it for creation too, or the same -L name
		// can refer to two different servers and leave a detached shell.
		if dir := os.Getenv("TMUX_TMPDIR"); dir != "" {
			cmd.Env = append(cmd.Env, "TMUX_TMPDIR="+dir)
		}
	} else {
		// SHELL-02: a non-empty opts.Shell (the settings value, e.g. "bash")
		// is resolved via LookPath and fails BEFORE any PTY allocation —
		// mirroring the cwd-validation early-error posture above. An empty
		// Shell keeps the pre-Phase-6 $SHELL fallback byte-for-byte (direct-
		// Spawn callers and Phase 2 tests).
		//
		// Belt-and-braces: a raw settings value of "tmux" must NEVER become
		// `exec.Command("tmux")` on the user's default socket — tmux tabs go
		// through TmuxName exclusively.
		if opts.Shell == "tmux" {
			return nil, fmt.Errorf("tmux requires a session name — use TmuxName")
		}
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/bash"
		}
		if opts.Shell != "" {
			resolved, err := exec.LookPath(opts.Shell)
			if err != nil {
				return nil, fmt.Errorf("shell not found: %s", opts.Shell)
			}
			shell = resolved
		}
		cmd = exec.Command(shell)
		cmd.Dir = dir
		cmd.Env = []string{
			"TERM=xterm-256color",
			"COLORTERM=truecolor",
			"HOME=" + home,
			"PATH=" + os.Getenv("PATH"),
			"LANG=" + os.Getenv("LANG"),
			"USER=" + os.Getenv("USER"),
			"SHELL=" + shell,
		}
	}

	// An empty project can sit under a Git-managed home directory. Stop Git's
	// repository search above the project while still allowing git init here.
	if opts.ProjectFolder {
		ceiling := "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)
		if opts.TmuxName != "" {
			// A running tmux server has its own environment.
			cmd.Args = append(cmd.Args, "-e", ceiling)
		} else {
			cmd.Env = append(cmd.Env, ceiling)
		}
	}

	// Preserve LookPath failures across the worker boundary. Rebuilding an
	// exec.Cmd from Path alone must never run a relative executable by accident.
	if cmd.Err != nil {
		return nil, cmd.Err
	}

	// Task identity is supplied for all agent engines, including custom ones.
	if kind == KindAgent && opts.VM == nil {
		cmd.Env = append(cmd.Env, "KAMACU_TASK_ID="+strconv.FormatInt(opts.TaskID, 10), "KAMACU_SESSION_ID="+id)
	}

	m.mu.Lock()
	m.seq++
	seq := m.seq
	var label string
	var ordinal int
	switch {
	case opts.AssistantID != "":
		label = "Kamacu assistant"
	case kind == KindAgent:
		label = "Agent" // one agent per task — no counter (API enforces)
	case opts.Global:
		// Global scope (Phase 15): its own "Bash N" family, NEVER the dev
		// "bash #N" family — this arm must sit ABOVE the TaskID==0 dev arm
		// (a global spawn is TaskID-0 too, Pitfall 2). The API layer keeps
		// Global and TaskID mutually exclusive; here the flag simply wins.
		m.globalCounter++
		ordinal = m.globalCounter
		label = fmt.Sprintf("Bash %d", m.globalCounter)
	case opts.TaskID == 0:
		m.counter++
		ordinal = m.counter
		label = fmt.Sprintf("bash #%d", m.counter)
	default:
		m.taskCounters[opts.TaskID]++
		ordinal = m.taskCounters[opts.TaskID]
		label = fmt.Sprintf("Bash %d", m.taskCounters[opts.TaskID])
	}
	m.mu.Unlock()

	meta := WorkerMeta{
		Info: Info{
			ID: id, TaskID: opts.TaskID, Global: opts.Global, Kind: kind, Engine: opts.AgentEngine,
			Assistant: opts.AssistantID != "", AssistantID: opts.AssistantID,
			Label: label, CreatedAt: time.Now(), Status: StatusRunning,
		},
		ProjectID: opts.ProjectID, TaskCreatedAt: opts.TaskCreatedAt,
		ContextDir: contextDir, Cwd: dir, Seq: seq, Ordinal: ordinal,
		ClaudeSessionID: claudeSessionID, PiSessionID: opts.PiSessionID, CaptureID: opts.CaptureID,
	}
	if opts.VM != nil {
		meta.Info.IsolationID = opts.VM.Machine
	}
	if m.workers != nil && opts.TmuxName == "" {
		return m.spawnWorker(workerLaunch{
			Version: workerService, Meta: meta, Path: cmd.Path, Dir: cmd.Dir,
			Args: cmd.Args, Env: cmd.Env, ExtraArgs: opts.ExtraArgs,
		})
	}

	s := meta.session()
	if err := s.startPTY(cmd, opts.ExtraArgs); err != nil {
		return nil, err
	}
	s.tmuxName = opts.TmuxName
	if opts.TmuxName != "" {
		// The per-session lifecycle strategy, assigned ONCE here (locked
		// decision — never kind-branching at stop time). KillSession
		// applies its own 5s timeout internally, so context.Background() is
		// safe in Stop.
		s.tmuxClient = tc
		s.killer = func() error { return tc.KillSession(context.Background(), opts.TmuxName) }
	}

	m.register(s)
	go s.pump()
	go s.waitExit()
	return s, nil
}

func (m *Manager) register(s *Session) {
	previous := s.onExit
	s.onExit = func() {
		if previous != nil {
			previous()
		}
		m.notifyChange()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.id] = s
	m.notifyChangeLocked()
}

// Changes returns a broadcast signal for the next session lifecycle change.
// Call before reading session state, then call again after each notification.
// Slow consumers coalesce changes without blocking session processes.
func (m *Manager) Changes() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed
}

func (m *Manager) notifyChange() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifyChangeLocked()
}

func (m *Manager) notifyChangeLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// HasLiveTmux reports whether any RUNNING in-memory session is bound to the
// given tmux session name. The sessions REST handler uses it to decide whether
// a persisted tmux_sessions row is already represented by a live manager entry
// (skip it) or is a post-restart survivor that needs an orphaned reattach entry
// (TMUX-05). An exited tmux session never counts as live — its row is either
// reaped or a real survivor probed via has-session.
func (m *Manager) HasLiveTmux(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.tmuxName == name && s.Info().Status == StatusRunning {
			return true
		}
	}
	return false
}

// Get returns the session with the given ID.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// List returns Info snapshots for every session, newest first (CreatedAt
// descending, spawn order as tiebreak).
func (m *Manager) List() []Info {
	return m.listWhere(func(*Session) bool { return true })
}

// ListByTask returns Info snapshots for sessions with the given TaskID,
// newest first (same ordering contract as List). taskID 0 selects unscoped
// dev sessions.
func (m *Manager) ListByTask(taskID int64) []Info {
	return m.listWhere(func(s *Session) bool { return s.taskID == taskID && s.assistantID == "" })
}

func (m *Manager) ListAssistant() []Info {
	return m.listWhere(func(s *Session) bool { return s.assistantID != "" })
}

// ListGlobal returns Info snapshots for global-scope sessions only, newest
// first (same ordering contract as List) — Phase 15, GSESS-01.
func (m *Manager) ListGlobal() []Info {
	return m.listWhere(func(s *Session) bool { return s.global })
}

// listWhere snapshots sessions matching keep, newest first. The comparator
// lives only here — List and ListByTask share it.
func (m *Manager) listWhere(keep func(*Session) bool) []Info {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if keep(s) {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()

	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].createdAt.Equal(sessions[j].createdAt) {
			return sessions[i].seq > sessions[j].seq
		}
		return sessions[i].createdAt.After(sessions[j].createdAt)
	})
	out := make([]Info, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.Info())
	}
	return out
}

// StopAllForTask stops every RUNNING session of the task concurrently and
// blocks until all have fully exited. Each Stop already blocks through the
// SIGTERM grace (D-14) and is idempotent, so concurrent and repeated calls
// are safe; stopping concurrently collapses the worst case to a single grace
// window — required because the DELETE /worktree handler calls this inline
// in the request (D-32 cleanup gate).
func (m *Manager) StopAllForTask(taskID int64) {
	slog.Debug("stopping task sessions", "task", taskID)
	m.stopMatching(func(s *Session) bool { return s.taskID == taskID && s.assistantID == "" })
}

// StopForProject retires live terminals before their project ID can be reused.
func (m *Manager) StopForProject(projectID int64) {
	m.stopMatching(func(s *Session) bool { return s.projectID == projectID })
}

// StopAllForScope stops every RUNNING global-scope session concurrently and
// blocks until all have fully exited (same shape as StopAllForTask with the
// predicate swapped to the global flag). Scope-targeted stop goes through
// this method exclusively — NEVER a task-id stop over the zero literal,
// which would match every dev terminal (GSESS-01 landmine).
func (m *Manager) StopAllForScope() {
	m.stopMatching(func(s *Session) bool { return s.global })
}

func (m *Manager) stopMatching(matches func(*Session) bool) {
	m.mu.Lock()
	targets := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if matches(s) && s.Info().Status == StatusRunning {
			targets = append(targets, s)
		}
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, s := range targets {
		wg.Add(1)
		go func(s *Session) {
			defer wg.Done()
			s.Stop()
		}(s)
	}
	wg.Wait()
}

// Remove deletes an exited session (freeing its ring). Running sessions are
// rejected with ErrStillRunning; unknown IDs with ErrNotFound.
func (m *Manager) Remove(id string) error {
	slog.Debug("removing session", "session", id)
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return ErrNotFound
	}
	if s.Info().Status == StatusRunning {
		return ErrStillRunning
	}
	delete(m.sessions, id)
	m.notifyChangeLocked()
	return nil
}

// SetAgentReady installs the required monitoring-configuration gate.
func (m *Manager) SetAgentReady(ready func(int64) error) {
	m.mu.Lock()
	m.agentReady = ready
	m.mu.Unlock()
}

// VMProjectLock coordinates a project's deletion with its first machine
// reservations. Different tasks may prepare concurrently, and no global
// agent-launch lock is taken while booting a VM.
func (m *Manager) VMProjectLock(id int64) *sync.RWMutex {
	value, _ := m.vmProjects.LoadOrStore(id, &sync.RWMutex{})
	return value.(*sync.RWMutex)
}

// LockTaskLifecycle serializes task agent creation with guarded task completion.
// It does not hold the session registry mutex while callers use the manager.
func (m *Manager) LockTaskLifecycle(id int64) func() {
	value, _ := m.taskLifecycle.LoadOrStore(id, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// LockAgentLaunch serializes agent identity checks and project deletion with launch.
func (m *Manager) LockAgentLaunch() func() {
	m.agentLaunch.Lock()
	return m.agentLaunch.Unlock
}
