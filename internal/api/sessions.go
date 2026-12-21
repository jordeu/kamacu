package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/isolation"
	"kamacu/internal/pi"
	"kamacu/internal/recent"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
)

// RecoverSessions restores the original session IDs before any inbox or
// worktree reconciliation. A recycled task ID must not inherit a terminal.
func RecoverSessions(db *sql.DB, mgr *session.Manager) error {
	valid := func(meta session.WorkerMeta) (bool, error) {
		var ok bool
		var err error
		switch {
		case meta.Info.Assistant:
			if meta.Info.Kind != session.KindAgent || meta.Info.TaskID != 0 || meta.Info.Global ||
				uuid.Validate(meta.Info.AssistantID) != nil || filepath.Base(meta.Cwd) != meta.Info.AssistantID {
				return false, nil
			}
			err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM assistant_conversations WHERE id=? AND engine=?)",
				meta.Info.AssistantID, meta.Info.Engine).Scan(&ok)
		case meta.Info.Global:
			err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM global_task WHERE id=1 AND root_path=?)", meta.Cwd).Scan(&ok)
		case meta.Info.TaskID > 0:
			err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND project_id=? AND created_at=? AND working_dir=?)", meta.Info.TaskID, meta.ProjectID, meta.TaskCreatedAt, meta.Cwd).Scan(&ok)
		default:
			ok = meta.Info.Kind == session.KindBash
		}
		if ok && err == nil && meta.Info.IsolationID != "" {
			err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM task_machines WHERE task_id=? AND machine_id=? AND initialized=1)", meta.Info.TaskID, meta.Info.IsolationID).Scan(&ok)
		}
		return ok, err
	}
	return mgr.RecoverWorkers(valid, func(meta session.WorkerMeta, s *session.Session) {
		if meta.Info.IsolationID != "" {
			return
		}
		// serve could have died after exec and before saving the launch ID.
		// Restore that ID without rerunning the launch or its first prompt.
		if !meta.Info.Assistant && meta.Info.Status == session.StatusRunning {
			if err := persistLaunchID(db, s, meta.PiSessionID); err != nil {
				slog.Warn("recovering conversation ID", "session", meta.Info.ID, "error", err)
			}
		}
		if meta.CaptureID {
			captureConversation(db, mgr, s, meta.Cwd, meta.TaskCreatedAt)
		}
	})
}

// Claude and fresh Pi launches already know the conversation identity.
func persistLaunchID(db *sql.DB, sess *session.Session, piID string) error {
	claudeID := sess.ClaudeSessionID()
	if claudeID == "" && piID == "" {
		return nil
	}
	info := sess.Info()
	var err error
	switch {
	case piID != "" && info.Global:
		_, err = db.Exec("UPDATE global_task SET pi_session_id=? WHERE id=1 AND pi_session_id IS NOT ?", piID, piID)
	case piID != "":
		_, err = db.Exec("UPDATE tasks SET pi_session_id=?, pi_import_file=NULL WHERE id=? AND pi_session_id IS NOT ?", piID, info.TaskID, piID)
	case info.Global:
		_, err = db.Exec("UPDATE global_task SET claude_session_id=? WHERE id=1 AND claude_session_id IS NOT ?", claudeID, claudeID)
	default:
		_, err = db.Exec("UPDATE tasks SET claude_session_id=? WHERE id=? AND claude_session_id IS NOT ?", claudeID, info.TaskID, claudeID)
	}
	return err
}

// These CLIs assign their own IDs. Restart discovery after a worker reattaches.
func captureConversation(db *sql.DB, mgr *session.Manager, sess *session.Session, cwd, taskCreatedAt string) {
	info := sess.Info()
	switch info.Engine {
	case "opencode":
		target := taskPersistTarget(info.TaskID)
		if info.Assistant {
			target = opencodePersistTarget{owner: "assistant", persist: assistantCapture(info.AssistantID, info.Engine)}
		} else if info.Global {
			target = globalPersistTarget()
		}
		go captureOpencodeSessionAsync(db, mgr, sess, target, cwd)
	case "antigravity":
		persist := func(db *sql.DB, id string) error {
			return saveAntigravityID(db, mgr, info, cwd, taskCreatedAt, id)
		}
		go captureTerminalID(db, sess, sess.AntigravitySessionID, terminalPersistTarget{owner: info.ID, persist: persist})
	case "codex":
		target := codexTaskPersistTarget(info.TaskID)
		if info.Assistant {
			target = terminalPersistTarget{owner: "assistant", persist: assistantCapture(info.AssistantID, info.Engine)}
		} else if info.Global {
			target = codexGlobalPersistTarget()
		}
		if id := sess.CodexSessionID(); id != "" {
			// A terminal that exited offline has no stream to watch.
			if err := target.persist(db, id); err != nil {
				slog.Warn("recovering Codex conversation ID", "error", err)
			}
			return
		}
		go captureTerminalID(db, sess, func() string {
			id := sess.CodexSessionID()
			if id == "" && sess.Info().Status == session.StatusExited {
				id = session.CodexSessionIDFromFooter(sess.Snapshot())
				if id != "" {
					sess.SetCodexSessionID(id)
				}
			}
			return id
		}, target)
	}
}

// SessionRoutes registers terminal session endpoints on mux. db is consulted to
// resolve a task's worktree path on a task-scoped spawn (TERM-04) and to
// reconcile surviving tmux_sessions rows after a restart (TMUX-05). tmuxClient
// drives the has-session liveness probe that decides which persisted rows are
// post-restart survivors. The optional application context stops background
// status checks when the server shuts down.
func SessionRoutes(mux *http.ServeMux, mgr *session.Manager, db *sql.DB, tmuxClient tmux.Client, contexts ...context.Context) {
	s := &sessionHandlers{mgr: mgr, db: db, globRoot: defaultTranscriptGlobRoot(), tmuxClient: tmuxClient}
	queueContext := context.Background()
	if len(contexts) > 0 {
		queueContext = contexts[0]
	}
	s.isolationRoutes(mux, queueContext)
	registerPendingRoutes(mux, s, queueContext)
	mux.HandleFunc("GET /api/assistant", s.getAssistant)
	mux.HandleFunc("PUT /api/assistant", s.saveAssistant)
	mux.HandleFunc("GET /api/sessions", s.list)
	mux.HandleFunc("GET /api/sessions/events", s.events)
	mux.HandleFunc("POST /api/sessions", s.create)
	mux.HandleFunc("POST /api/sessions/{id}/stop", s.stop)
	mux.HandleFunc("POST /api/sessions/{id}/input", s.input)
	mux.HandleFunc("POST /api/sessions/{id}/keys", s.keys)
	mux.HandleFunc("POST /api/sessions/{id}/resize", s.resize)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.delete)
	mux.HandleFunc("PATCH /api/sessions/{id}", s.rename)
	// Phase 08 read-only endpoints (MCPSESS-01/02/03 server-side): the bridge
	// subcommand reaches the in-memory engine only through these. They consume
	// ONLY session.Info/Snapshot (D-14) — never the PTY-write primitive.
	mux.HandleFunc("GET /api/sessions/{id}", s.getSession)
	mux.HandleFunc("GET /api/sessions/{id}/output", s.getSessionOutput)
	// MCPSESS-04 server-side: subscribe is plain HTTP chunked octet-stream —
	// never the WS frame protocol (D-14). The handler is the per-request reader;
	// no goroutine launched here outlives the request.
	mux.HandleFunc("GET /api/sessions/{id}/subscribe", s.subscribeSessionOutput)
}

type sessionHandlers struct {
	vm            *isolation.Manager
	settingsGuard sync.RWMutex
	mgr           *session.Manager
	db            *sql.DB
	globRoot      string      // ~/.claude/projects; tests inject a temp dir for resume validation
	tmuxClient    tmux.Client // socket/config for the TMUX-05 has-session reconcile probe
}

// list handles GET /api/sessions — newest first, JSON [] when empty.
// ?task_id=N filters to that task's sessions (running AND exited — the
// exited-ghost handling is client-side per D-28). ?project_id=N (Phase 08,
// MCPSESS-01) filters to sessions whose task belongs to that project. The two
// filters are mutually exclusive; project_id never triggers the tmux reconcile
// pass (dev lists have no orphaned rows). ?scope=global (Phase 15) returns
// exactly the global sessions plus the scoped tmux reconcile — the /global
// view's tab strip. Every entry also carries taskTitle/projectName/agentName
// via the D-10 JOIN (empty for dev sessions); global entries get their honest
// synthesized Scratchpad/Global labels instead (GINT-02).
func (h *sessionHandlers) list(w http.ResponseWriter, r *http.Request) {
	var infos []session.Info
	if r.URL.Query().Get("scope") == "assistant" {
		infos = h.mgr.ListAssistant()
	} else if r.URL.Query().Get("scope") == "global" {
		// GLOBAL branch (Phase 15): exactly the engine's global sessions,
		// then the scoped reconcile — the reconcileTmux survivor/lazy-GC
		// logic with the WHERE clause on the 00018 scope discriminator
		// instead of task_id.
		infos = h.reconcileGlobalTmux(r, h.mgr.ListGlobal())
	} else if q := r.URL.Query().Get("task_id"); q == "" {
		// Phase 08 project_id filter (MCPSESS-01): scope to sessions whose
		// task belongs to the project. One query builds the task-ID set, then
		// an in-memory filter narrows mgr.List() (D-11: never N round-trips).
		if pidQ := r.URL.Query().Get("project_id"); pidQ != "" {
			pid, err := strconv.ParseInt(pidQ, 10, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid project_id")
				return
			}
			taskIDs := make(map[int64]struct{})
			rows, err := h.db.Query(`SELECT id FROM tasks WHERE project_id = ?`, pid)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			for rows.Next() {
				var tid int64
				if err := rows.Scan(&tid); err != nil {
					rows.Close()
					writeError(w, http.StatusInternalServerError, err.Error())
					return
				}
				taskIDs[tid] = struct{}{}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			rows.Close()
			for _, info := range h.mgr.List() {
				if _, ok := taskIDs[info.TaskID]; ok {
					infos = append(infos, info)
				}
			}
		} else {
			infos = h.mgr.List()
		}
	} else {
		id, err := strconv.ParseInt(q, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid task_id")
			return
		}
		infos = h.mgr.ListByTask(id)
		// TMUX-05 restart reconcile (D-88), mirroring the agents.go two-pass:
		// the manager-derived pass above is the live in-memory sessions; this
		// DB-derived pass appends one entry per surviving tmux_sessions row that
		// is alive per has-session but has NO live in-memory session — a
		// post-restart survivor. Dead rows are lazily GC'd (D-89) and never
		// surface. Scoped to task lists only: unscoped dev lists have no rows.
		infos = h.reconcileTmux(r, id, infos)
	}
	if infos == nil {
		infos = []session.Info{}
	}
	// Attach the D-10 task->project->agent JOIN (taskTitle/projectName/
	// agentName) and serialize as sessionDetail. Dev sessions (TaskID==0)
	// keep empty JOIN fields (omitted on the wire via omitempty). Global
	// entries are synthesized per-entry (GINT-02, D-09/D-10): taskTitle
	// "Scratchpad", projectName "Global", agentName from ONE singleton agent
	// JOIN read per request — and NEVER a zero-keyed ctxByTask entry (the
	// map is keyed by the field global sessions don't have; key 0 would leak
	// the Scratchpad labels onto every dev session — Pitfall 3).
	ctxByTask := h.joinSessionContext(infos)
	var gctx *sessionContext
	out := make([]sessionDetail, len(infos))
	for i, info := range infos {
		if info.Global {
			if gctx == nil {
				c := h.globalSessionContext()
				gctx = &c
			}
			out[i] = sessionDetail{Info: info, TaskTitle: "Scratchpad", ProjectName: "Global", AgentName: gctx.agentName}
			continue
		}
		ctx := ctxByTask[info.TaskID]
		out[i] = sessionDetail{Info: info, TaskTitle: ctx.taskTitle, ProjectName: ctx.projectName, AgentName: ctx.agentName}
	}
	writeJSON(w, http.StatusOK, out)
}

// reconcileGlobalTmux is the scoped sibling of reconcileTmux (Phase 15,
// GSESS-03): the same survivor/lazy-GC pass over the scope='global' rows.
// A row is a survivor iff (a) NO live in-memory session is bound to its name
// AND (b) tmux has-session reports it alive; dead rows are lazily GC'd
// (D-89); inconclusive probes surface nothing (Pitfall 6). The synthesized
// orphaned Info gains Global:true (the /global view keys off it) and the
// empty-label fallback goes through defaultTmuxLabel exactly as tasks do
// ("kamacu-global-3" already yields "Bash 3").
func (h *sessionHandlers) reconcileGlobalTmux(r *http.Request, infos []session.Info) []session.Info {
	rows, err := h.db.Query(`SELECT name, label, created_at FROM tmux_sessions WHERE scope = 'global'`)
	if err != nil {
		slog.Warn("reconcile global tmux sessions: query", "error", err)
		return infos
	}
	type row struct {
		name, label, createdAt string
	}
	var candidates []row
	for rows.Next() {
		var rw row
		if err := rows.Scan(&rw.name, &rw.label, &rw.createdAt); err != nil {
			rows.Close()
			slog.Warn("reconcile global tmux sessions: scan", "error", err)
			return infos
		}
		candidates = append(candidates, rw)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		slog.Warn("reconcile global tmux sessions: rows", "error", err)
		return infos
	}
	rows.Close()

	for _, rw := range candidates {
		if h.mgr.HasLiveTmux(rw.name) {
			continue
		}
		alive, err := h.tmuxClient.HasSession(r.Context(), rw.name)
		switch {
		case err != nil:
			continue
		case alive:
			label := rw.label
			if label == "" {
				label = defaultTmuxLabel(rw.name)
			}
			created, perr := time.Parse(time.RFC3339, rw.createdAt)
			if perr != nil {
				created = time.Now()
			}
			infos = append(infos, session.Info{
				Label:     label,
				Status:    session.StatusRunning,
				Kind:      session.KindBash,
				Global:    true,
				CreatedAt: created,
				Orphaned:  true,
				TmuxName:  rw.name,
			})
		default:
			if _, derr := h.db.Exec(`DELETE FROM tmux_sessions WHERE name = ?`, rw.name); derr != nil {
				slog.Warn("reconcile global tmux sessions: GC dead row", "name", rw.name, "error", derr)
			}
		}
	}
	return infos
}

// globalSessionContext reads the singleton's agent name — the ONE per-request
// JOIN behind the honest global labels (GINT-02). Degrades to an empty
// agentName (never fails the read path); ErrNoRows is unreachable (00017
// seed + BackfillGlobalTask) and also degrades — the labels Scratchpad/
// Global stay honest even if the agent JOIN hiccups.
func (h *sessionHandlers) globalSessionContext() sessionContext {
	var agentName string
	if err := h.db.QueryRow(
		`SELECT a.name FROM global_task g JOIN agents a ON a.id = g.agent_id WHERE g.id = 1`,
	).Scan(&agentName); err != nil {
		slog.Warn("globalSessionContext: query", "error", err)
		return sessionContext{}
	}
	return sessionContext{taskTitle: "Scratchpad", projectName: "Global", agentName: agentName}
}

// reconcileTmux appends orphaned (restored) tmux survivor entries to infos for
// the given task and lazily GCs rows whose tmux session died while Kamacu was
// down (D-89). A row is a survivor iff (a) NO live in-memory session is bound to
// its name (else it is already in infos) AND (b) tmux has-session reports it
// alive. A row whose probe is conclusively dead (exit 1) is DELETEd; an
// inconclusive probe (tmux binary broken/hung — Pitfall 6) leaves the row
// untouched for a later poll and surfaces nothing. A query failure degrades to
// the live-only list rather than failing the whole request.
func (h *sessionHandlers) reconcileTmux(r *http.Request, taskID int64, infos []session.Info) []session.Info {
	rows, err := h.db.Query(`SELECT name, label, created_at FROM tmux_sessions WHERE task_id = ?`, taskID)
	if err != nil {
		slog.Warn("reconcile tmux sessions: query", "task", taskID, "error", err)
		return infos
	}
	type row struct {
		name, label, createdAt string
	}
	var candidates []row
	for rows.Next() {
		var rw row
		if err := rows.Scan(&rw.name, &rw.label, &rw.createdAt); err != nil {
			rows.Close()
			slog.Warn("reconcile tmux sessions: scan", "task", taskID, "error", err)
			return infos
		}
		candidates = append(candidates, rw)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		slog.Warn("reconcile tmux sessions: rows", "task", taskID, "error", err)
		return infos
	}
	rows.Close()

	for _, rw := range candidates {
		// A live in-memory session for this name is already in infos as a normal
		// running bash entry — skip, it is no survivor.
		if h.mgr.HasLiveTmux(rw.name) {
			continue
		}
		alive, err := h.tmuxClient.HasSession(r.Context(), rw.name)
		switch {
		case err != nil:
			// Inconclusive probe (tmux missing/hung): never GC on an honest
			// unknown (Pitfall 6); leave the row, surface nothing.
			continue
		case alive:
			label := rw.label
			if label == "" {
				// D-04: never surface the old Bash-question-mark sentinel for an
				// empty label (a pre-write survivor or a failed spawn back-fill).
				// Re-derive the deterministic Bash <n> default from the machine-minted
				// tmux name kamacu-<task>-<n>, exactly the label the spawn UPDATE would
				// have written, so a restarted survivor always shows a real name.
				label = defaultTmuxLabel(rw.name)
			}
			created, perr := time.Parse(time.RFC3339, rw.createdAt)
			if perr != nil {
				created = time.Now()
			}
			infos = append(infos, session.Info{
				Label:     label,
				Status:    session.StatusRunning,
				Kind:      session.KindBash,
				TaskID:    taskID,
				CreatedAt: created,
				Orphaned:  true,
				TmuxName:  rw.name,
			})
		default:
			// Conclusively dead (exit 1): the session died while Kamacu was
			// down — lazy GC the row (D-89), warn-only on failure.
			if _, derr := h.db.Exec(`DELETE FROM tmux_sessions WHERE name = ?`, rw.name); derr != nil {
				slog.Warn("reconcile tmux sessions: GC dead row", "name", rw.name, "error", derr)
			}
		}
	}
	return infos
}

// create handles POST /api/sessions — spawns a bash session, or with
// {"kind":"agent"} the task's Claude Code agent session (TERM-01). An
// optional {"task_id":N} body scopes the session to a task: it spawns in the
// task's worktree (TERM-04) with the per-task "Bash N" label. An empty body
// (the /terminal dev route sends none) spawns an unscoped dev session exactly
// as before. Agents require a task worktree and are limited to ONE running
// per task (D-38) — the API enforces both.
//
// Phase 15: {"scope":"global"} (mutually exclusive with task_id) spawns in
// the global Scratchpad root behind the D-28/D-29 gates — plain bash and
// tmux tabs ("kamacu-global-<n>") with the same shell options as tasks.
func (h *sessionHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req sessionCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var prompt string
	if req.SendDescription {
		if req.Kind != "agent" || req.TaskID <= 0 || req.Resume {
			writeError(w, http.StatusBadRequest, "send_description requires a fresh task agent")
			return
		}
		req.firstPrompt = &prompt
	} else if req.Scope == "assistant" && !req.TerminalOnly {
		req.firstPrompt = &prompt
	}
	req.ctx = r.Context()
	sess, err := h.createSession(req)
	if err != nil {
		writeError(w, err.status, err.message)
		return
	}
	if prompt != "" {
		body, submit := wrapInputForWrite(prompt)
		var delivery string
		if req.Scope == "assistant" {
			// A CLI can interpret pasted slash commands as ordinary text.
			if strings.HasPrefix(prompt, "/") && !strings.Contains(prompt, "\n") {
				body = prompt
			}
			delivery = sess.SendAssistantPrompt(r.Context(), []byte(body), []byte(submit), req.Headless)
		} else {
			delivery = sess.SendFirstPrompt(r.Context(), []byte(body), []byte(submit))
		}
		writeJSON(w, http.StatusCreated, struct {
			session.Info
			PromptDelivery string `json:"prompt_delivery"`
		}{sess.Info(), delivery})
		return
	}
	writeJSON(w, http.StatusCreated, sess.Info())
}

type sessionCreateRequest struct {
	ctx                context.Context
	firstPrompt        *string        // Filled under the launch lock after the existing-session check.
	SendDescription    bool           `json:"send_description"`
	TerminalOnly       bool           `json:"terminal_only"` // skip the assistant startup prompt
	Headless           bool           `json:"headless"`      // audio client without a browser terminal
	Pending            *pendingFilter `json:"-"`
	PendingBeforeSpawn func() bool    `json:"-"`
	TaskID             int64          `json:"task_id"`
	Kind               string         `json:"kind"`
	Resume             bool           `json:"resume"` // RCVR-02: resume the task's stored claude session (agent-only)
	// Scope is empty for task/dev, "global" for Scratchpad or "assistant".
	Scope string `json:"scope"`
	// ReattachTmuxName, when set, reattaches to an EXISTING persisted tmux
	// session by name instead of minting a new one (TMUX-05, D-88). The
	// frontend fires it for a restored orphaned entry; new-session -A is
	// attach-or-create, so spawning with the surviving name reconnects
	// losslessly. Bash-only; never mints/inserts a row.
	ReattachTmuxName string `json:"reattach_tmux_name"`
}

type sessionCreateError struct {
	status  int
	message string
}

// createSession shares the same lifecycle lock, resume validation and persistence
// between interactive starts and background status checks.
func (h *sessionHandlers) createSession(req sessionCreateRequest) (*session.Session, *sessionCreateError) {
	kind := session.KindBash
	switch req.Kind {
	case "", "bash":
	case "agent":
		kind = session.KindAgent
	default:
		return nil, &sessionCreateError{http.StatusBadRequest, "invalid kind"}
	}
	if req.Scope != "" && req.Scope != "global" && req.Scope != "assistant" {
		return nil, &sessionCreateError{http.StatusBadRequest, "invalid scope"}
	}
	if req.Scope == "assistant" && (kind != session.KindAgent || req.Resume) {
		return nil, &sessionCreateError{http.StatusBadRequest, "the assistant requires an agent and resumes automatically"}
	}
	if req.TerminalOnly && req.Scope != "assistant" {
		return nil, &sessionCreateError{http.StatusBadRequest, "terminal_only requires the assistant scope"}
	}
	if req.Headless && (req.Scope != "assistant" || req.TerminalOnly) {
		return nil, &sessionCreateError{http.StatusBadRequest, "headless requires an assistant launch with a startup prompt"}
	}
	if req.Scope != "" && req.TaskID != 0 {
		return nil, &sessionCreateError{http.StatusBadRequest, "supply either scope or task_id, not both"}
	}
	// Resume is a variant of the agent spawn only — never a bash session.
	if req.Resume && kind != session.KindAgent {
		return nil, &sessionCreateError{http.StatusBadRequest, "resume requires kind agent"}
	}
	// Reattach is a bash-only variant: it reconnects to a surviving tmux
	// session, which agents never use. Validate eagerly so the error copy is
	// crisp before any DB work.
	reattach := req.ReattachTmuxName != ""
	if reattach {
		if kind == session.KindAgent {
			return nil, &sessionCreateError{http.StatusBadRequest, "reattach requires a bash session"}
		}
		// Global scope is the one task-less context tmux rows exist for
		// (00018 scope discriminator); every other task-less reattach is the
		// dev route, which keeps its honest 409.
		if req.TaskID <= 0 && req.Scope != "global" {
			return nil, &sessionCreateError{http.StatusConflict, "tmux shells need a task — open a task's terminal"}
		}
	}
	// Task-less agents must resolve a separate, explicit scope below.
	if kind == session.KindAgent && req.TaskID <= 0 && req.Scope == "" {
		return nil, &sessionCreateError{http.StatusConflict, "task has no worktree"}
	}
	if req.ctx == nil {
		req.ctx = context.Background()
	}
	// Host agents share conversation discovery. Preparing a private VM
	// must not stall agent launches for unrelated tasks.
	isolated := false
	if req.TaskID > 0 && h.vm != nil {
		plan, err := isolation.Resolve(req.ctx, h.db, req.TaskID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, &sessionCreateError{http.StatusNotFound, "task not found"}
			}
			return nil, &sessionCreateError{http.StatusConflict, "could not resolve isolation settings. Check the project and any shared reference"}
		}
		isolated = plan.Enabled
	}
	if kind == session.KindAgent && !isolated {
		unlockLaunch := h.mgr.LockAgentLaunch()
		defer unlockLaunch()
	}
	// Attachment must not switch a task's directory while either a
	// terminal or an agent is starting in its previous worktree.
	if kind == session.KindAgent || req.TaskID > 0 {
		unlockTask := h.mgr.LockTaskLifecycle(req.TaskID)
		defer unlockTask()
	}
	if req.Pending != nil {
		_, reason, err := h.pendingCandidate(*req.Pending, req.TaskID)
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "could not check task eligibility"}
		}
		if reason != "" {
			return nil, &sessionCreateError{http.StatusConflict, reason}
		}
	}
	opts := session.SpawnOpts{Kind: kind}
	// csid holds the task's persisted claude session id; ocsid/cxid hold its
	// opencode/codex counterparts (the opaque ids those CLIs mint — opencode's
	// captured by the async session-list poll, codex's by the hook-payload
	// capture). All are read fresh inside the handler (Pitfall 6: this
	// in-handler read is the single source of truth at spawn time — a stale
	// client Resume after a Reset minted a new id simply resumes the NEW id,
	// which is correct newest-wins behavior).
	var csid, ocsid, cxid, agyID, piID sql.NullString
	var piFreshID, piFreshDir, discoveryCommand, piFile string
	var adoptedRoot sql.NullString
	var taskModel, modelArgument string
	var agentEngine, agentCommand, agentExtraParams string // M001: resolved alongside the task's worktree
	if req.TaskID > 0 {
		var path sql.NullString
		err := h.db.QueryRow(
			`SELECT p.id, t.created_at, t.working_dir, t.project_folder IS NOT NULL, t.claude_session_id, t.opencode_session_id, t.codex_session_id, t.antigravity_session_id, t.pi_session_id, COALESCE(t.pi_import_file,''), t.adopted_root, a.engine, a.command, a.extra_params, t.model, a.model_argument, a.model_discovery_command
			 FROM tasks t
			 JOIN projects p ON p.id = t.project_id
			 JOIN task_agents ta ON ta.task_id = t.id
			 JOIN agents a ON a.id = ta.agent_id
			 WHERE t.id = ?`, req.TaskID,
		).Scan(&opts.ProjectID, &opts.TaskCreatedAt, &path, &opts.ProjectFolder, &csid, &ocsid, &cxid, &agyID, &piID, &piFile, &adoptedRoot, &agentEngine, &agentCommand, &agentExtraParams, &taskModel, &modelArgument, &discoveryCommand)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &sessionCreateError{http.StatusNotFound, "task not found"}
		}
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, err.Error()}
		}
		if !path.Valid {
			return nil, &sessionCreateError{http.StatusConflict, "task has no worktree"} // D-30 server side
		}
		opts.Cwd, opts.TaskID = path.String, req.TaskID
		if h.vm != nil {
			// Always take the task lock first. A writer must never wait
			// on a reader that is itself waiting for this task lock.
			if !isolated {
				h.settingsGuard.RLock()
				defer h.settingsGuard.RUnlock()
			}
			if problem := h.checkIsolation(req, opts, isolated, agentEngine, adoptedRoot.Valid); problem != nil {
				return nil, problem
			}
		}
		if opts.ProjectFolder {
			if fi, err := os.Stat(opts.Cwd); err != nil || !fi.IsDir() {
				return nil, &sessionCreateError{http.StatusConflict, "project folder is missing: " + opts.Cwd}
			}
			// Codex --last could resume a different task in this folder.
			if req.Resume && agentEngine == "codex" && cxid.String == "" {
				return nil, &sessionCreateError{http.StatusConflict, "no session to resume"}
			}
		}
		if adoptedRoot.Valid {
			ctx := req.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			checkout, ok := recent.Resolve(ctx, opts.Cwd)
			if !ok || checkout.Root != adoptedRoot.String {
				return nil, &sessionCreateError{http.StatusConflict, "the original Git checkout is no longer available"}
			}
			// A shared checkout can contain several conversations. Never let a
			// stale imported ID silently resume a different one (Codex --last).
			if req.Resume && (agentEngine == "codex" || agentEngine == "opencode" || agentEngine == "antigravity") {
				key := recent.Key{Engine: agentEngine, ID: cxid.String}
				if agentEngine == "opencode" {
					key.ID = ocsid.String
				} else if agentEngine == "antigravity" {
					key.ID = agyID.String
				}
				scan, err := recent.Scan(ctx, time.Time{}, map[recent.Key]bool{key: true})
				if err != nil || len(scan.Sessions) != 1 || scan.Sessions[0].CWD != opts.Cwd {
					return nil, &sessionCreateError{http.StatusConflict, "the original conversation is no longer available in this folder"}
				}
			}
		}
	} else if req.Scope == "assistant" {
		for _, info := range h.mgr.ListAssistant() {
			if info.Status == session.StatusRunning {
				return nil, &sessionCreateError{http.StatusConflict, "the assistant is already running"}
			}
		}
		cfg, err := h.loadAssistant(req.ctx)
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, err.Error()}
		}
		if cfg.CommandAvailable != nil && !*cfg.CommandAvailable {
			return nil, &sessionCreateError{http.StatusConflict, "the assistant agent isn't installed on this host. Choose another in Settings → Agents → Assistant"}
		}
		conversation, err := h.assistantConversation(req.ctx, cfg.Agent)
		if err != nil {
			return nil, &sessionCreateError{http.StatusConflict, "couldn't recover the assistant conversation: " + err.Error()}
		}
		opts.AssistantID, opts.Cwd, opts.ProjectFolder = conversation.id, conversation.cwd, true
		agentEngine, agentCommand, agentExtraParams = cfg.Agent.Engine, cfg.command, cfg.extraParams
		native := sql.NullString{String: conversation.nativeID, Valid: conversation.nativeID != ""}
		switch agentEngine {
		case "claude":
			csid, req.Resume = native, transcriptExists(h.globRoot, native.String)
		case "codex":
			cxid, req.Resume = native, native.Valid
		case "opencode":
			ocsid, req.Resume = native, native.Valid
		case "antigravity":
			agyID, req.Resume = native, native.Valid
		case "pi":
			piID, req.Resume = native, true
		}
		if req.firstPrompt != nil {
			*req.firstPrompt = cfg.Prompts[cfg.Agent.ID]
			if !validAssistantPrompt(*req.firstPrompt) {
				return nil, &sessionCreateError{http.StatusBadRequest, "invalid assistant startup prompt"}
			}
		}
	} else if req.Scope == "global" {
		// GLOBAL branch (Phase 15, D-24/D-28..D-33): the singleton read-at-use —
		// root + agent + resume ids resolved fresh per request, exactly where
		// the task worktree query feeds every kind above. ErrNoRows is a
		// corrupted invariant (00017 seed + BackfillGlobalTask) → 500, the
		// loadGlobalConfig fail-loud posture.
		var rootPath string
		err := h.db.QueryRow(
			`SELECT g.root_path, g.claude_session_id, g.opencode_session_id, g.codex_session_id, g.antigravity_session_id, g.pi_session_id, a.engine, a.command, a.extra_params
			 FROM global_task g
			 JOIN agents a ON a.id = g.agent_id
			 WHERE g.id = 1`,
		).Scan(&rootPath, &csid, &ocsid, &cxid, &agyID, &piID, &agentEngine, &agentCommand, &agentExtraParams)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &sessionCreateError{http.StatusInternalServerError, "global task row missing"}
		}
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, err.Error()}
		}
		// One gate block for every kind (D-30), order per D-33: unconfigured
		// root first (D-28) — never a silent home/cwd fallback; then the
		// vanished-root stat (D-29) with the stored path verbatim.
		if rootPath == "" {
			return nil, &sessionCreateError{http.StatusConflict, "global root not configured"}
		}
		if fi, serr := os.Stat(rootPath); serr != nil || !fi.IsDir() {
			return nil, &sessionCreateError{http.StatusConflict, "global root no longer exists on disk: " + rootPath}
		}
		opts.Cwd, opts.Global = rootPath, true
	}
	// One-agent-per-task gate (D-38), checked BEFORE spawning. An EXITED
	// agent never blocks — that is the "Reset session" path (D-41, revised at checkpoint).
	// Resume rides this gate unchanged — it IS D-67's never-two-PTYs guarantee.
	// Phase 15: the global scope has its own gate (D-34) over ListGlobal(),
	// same RUNNING-only semantics, in the task-gate copy voice.
	if kind == session.KindAgent && opts.AssistantID == "" {
		if req.Scope == "global" {
			for _, info := range h.mgr.ListGlobal() {
				if info.Kind == session.KindAgent && info.Status == session.StatusRunning {
					return nil, &sessionCreateError{http.StatusConflict, "global agent already running"}
				}
			}
		} else {
			for _, info := range h.mgr.ListByTask(req.TaskID) {
				if info.Kind == session.KindAgent && info.Status == session.StatusRunning {
					return nil, &sessionCreateError{http.StatusConflict, "agent session already running"}
				}
			}
		}
	}
	if req.firstPrompt != nil && opts.AssistantID == "" {
		if err := h.db.QueryRowContext(req.ctx, "SELECT description FROM tasks WHERE id = ?", req.TaskID).Scan(req.firstPrompt); err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "could not read task description"}
		}
		if strings.TrimSpace(*req.firstPrompt) == "" || strings.ContainsRune(*req.firstPrompt, '\x1b') {
			return nil, &sessionCreateError{http.StatusBadRequest, "task description must be nonblank and contain no terminal escapes"}
		}
	}
	if isolated {
		return h.spawnIsolated(req, opts, agentEngine)
	}
	if req.Resume {
		conversation := csid.String
		column := "claude_session_id"
		switch agentEngine {
		case "opencode":
			conversation, column = ocsid.String, "opencode_session_id"
		case "codex":
			conversation, column = cxid.String, "codex_session_id"
		case "antigravity":
			conversation, column = agyID.String, "antigravity_session_id"
		case "pi":
			conversation, column = piID.String, "pi_session_id"
		}
		if conversation != "" {
			for _, info := range h.mgr.List() {
				if info.Kind != session.KindAgent || info.Status != session.StatusRunning || info.Engine != agentEngine {
					continue
				}
				var runningID sql.NullString
				query := `SELECT ` + column + ` FROM tasks WHERE id = ?`
				var ownerID any = info.TaskID
				if info.Assistant {
					query = "SELECT conversation_id FROM assistant_conversations WHERE id = ?"
					ownerID = info.AssistantID
				} else if info.Global {
					query = `SELECT ` + column + ` FROM global_task WHERE id = ?`
					ownerID = 1
				}
				if err := h.db.QueryRow(query, ownerID).Scan(&runningID); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						continue
					}
					return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't check running conversations"}
				}
				if runningID.String == conversation {
					return nil, &sessionCreateError{http.StatusConflict, "this conversation is running in another task; stop that agent before resuming here"}
				}
			}
		}
	}
	// Resume validation, AFTER the one-per-task gate: the server never trusts
	// the client's resumable snapshot. The gate is ENGINE-BRANCHED (M002/S03):
	// opencode has NO transcript files (its sessions live in opencode.db, not
	// ~/.claude/projects), so it keys off the persisted opencode_session_id alone
	// — an empty/stale id is an honest 409 "no session to resume" (mirror claude's
	// posture, NEVER silently fork a fresh session). The claude path is unchanged
	// byte-for-byte (csid + the transcript glob that self-heals D-56's resumable).
	if req.Resume && agentEngine == "antigravity" {
		if !recent.AntigravityAvailable(agyID.String) {
			return nil, &sessionCreateError{http.StatusConflict, "the previous Antigravity conversation is unavailable"}
		}
	} else if req.Resume && agentEngine != "pi" {
		if req.Scope == "global" {
			// GLOBAL resume (Phase 15, D-31): the ids live in the singleton
			// (the scope branch above scanned csid/ocsid alongside the agent
			// row). An engine with no persisted id is an honest 409 naming
			// the engine — NEVER a silent fresh spawn (the user asked for a
			// conversation back, not a blank terminal). transcriptExists is
			// cwd-agnostic (resume.go), so the claude check works verbatim
			// against the global root's transcripts.
			if agentEngine == "opencode" {
				if !ocsid.Valid {
					return nil, &sessionCreateError{http.StatusConflict, "no global opencode session to resume"}
				}
				// opts.ResumeSessionID stays "" — the `-s <id>` append in the
				// custom spawn arm below keys off ocsid, which the singleton
				// scan already filled.
			} else if agentEngine == "codex" {
				// When no ID was captured, Codex selects the latest session in cwd.
			} else {
				if !csid.Valid || !transcriptExists(h.globRoot, csid.String) {
					return nil, &sessionCreateError{http.StatusConflict, "no global claude session to resume"}
				}
				opts.ResumeSessionID = csid.String
			}
		} else if agentEngine == "opencode" {
			if !ocsid.Valid {
				return nil, &sessionCreateError{http.StatusConflict, "no session to resume"}
			}
			// opts.ResumeSessionID stays "" — opencode does NOT route through
			// claude's --resume (MEM027); the `-s <id>` flag is appended to
			// AgentArgs in the custom spawn arm below.
		} else if agentEngine == "codex" {
			// The CLI can resume the most recent conversation in the worktree.
		} else {
			if !csid.Valid || !transcriptExists(h.globRoot, csid.String) {
				return nil, &sessionCreateError{http.StatusConflict, "no session to resume"}
			}
			opts.ResumeSessionID = csid.String
		}
	}
	// reattachLabel carries the persisted tmux_sessions.label from the reattach
	// branch below through to after Spawn, so a restored survivor keeps its custom
	// name (GAP-01): Manager.Spawn has no label param and would otherwise re-derive
	// "Bash N", which the post-spawn back-fill would then persist over the stored label.
	var reattachLabel string
	// SET-03 read-at-use: settings come from the DB at EVERY spawn — never
	// cached — so edits apply at the next Start with no restart. A real DB
	// error (absent rows read as defaults) is exceptional on local SQLite:
	// fail the spawn rather than silently falling back.
	if kind == session.KindAgent {
		// M001 gate follow-up: extras now live on the agent row (relocated from
		// the global agent_extra_params setting). AGENT-01 unchanged: extras
		// ride every claude spawn. Custom agents ignore extras (their flags
		// are in the command template).
		opts.ExtraArgs = settings.Tokenize(agentExtraParams)
		// M001: carry the resolved agent's engine + (for custom) its rendered
		// command into SpawnOpts. The claude path ignores AgentArgs and builds
		// its own argv; the custom path runs AgentArgs as a plain command.
		opts.AgentEngine = agentEngine
		if agentEngine != "" && agentEngine != "claude" {
			// A custom assistant can wire its stable ID into a resume template.
			templateID := opts.AssistantID
			if templateID == "" {
				templateID = uuid.NewString()
			}
			opts.AgentArgs = renderAgentCommand(agentCommand, opts.Cwd, templateID)
			// M002/S03: an opencode task with a persisted opencode_session_id
			// resumes by appending `opencode -s <id>` (opencode's own resume
			// flag), NOT claude's --resume and NOT a fresh `opencode`. The
			// fresh opencode spawn stays renderAgentCommand("opencode",...) ==
			// ["opencode"] (NO -s; the seed command has no placeholders). The
			// fake-opencode argv stub locks this exact fresh-vs-resume argv.
			if agentEngine == "opencode" && req.Resume && ocsid.Valid {
				opts.AgentArgs = append(opts.AgentArgs, "-s", ocsid.String)
			}
			// M002-codex/S03: a codex task with a persisted codex_session_id
			// resumes via `codex resume <id>` (the session layer prepends
			// `-p kamacu` ahead of these tokens). The fresh codex spawn stays
			// renderAgentCommand("codex",...) == ["codex"] (the seed command
			// has no placeholders). The fake-codex argv stub locks this exact
			// fresh-vs-resume argv.
			if agentEngine == "codex" && req.Resume {
				id := cxid.String
				if id == "" {
					id = "--last"
				}
				opts.AgentArgs = append(opts.AgentArgs, "resume", id)
			}
		}
		if agentEngine == "pi" {
			if err := preparePiCommand(req.ctx, opts.AgentArgs, agentCommand, discoveryCommand, taskModel, modelArgument); err != nil {
				return nil, err
			}
		}
		if taskModel != "" {
			if modelArgument == "" {
				return nil, &sessionCreateError{http.StatusConflict, "the task's agent no longer has a model argument; restore it in Settings → Agents"}
			}
			if agentEngine == "" || agentEngine == "claude" {
				opts.ExtraArgs = applyModelArgument(opts.ExtraArgs, modelArgument, taskModel, agentEngine)
			} else {
				if len(opts.AgentArgs) == 0 {
					return nil, &sessionCreateError{http.StatusBadRequest, "agent command is empty"}
				}
				opts.AgentArgs = append(opts.AgentArgs[:1], applyModelArgument(opts.AgentArgs[1:], modelArgument, taskModel, agentEngine)...)
			}
		}
		if agentEngine == "antigravity" {
			var resumeID string
			if req.Resume {
				resumeID = agyID.String
			}
			args, problem := antigravityCommand(req.ctx, opts.AgentArgs, resumeID)
			if problem != nil {
				return nil, problem
			}
			opts.AgentArgs = args
		}
	} else if reattach {
		// Reattach variant (TMUX-05, D-88): reconnect to a surviving tmux row by
		// name instead of minting a new one. The worktree query above already set
		// opts.Cwd/TaskID (and rejected a missing worktree with 409 "task has no
		// worktree"); the global branch likewise set opts.Cwd/Global behind the
		// root gates. The lookup itself is SCOPE-SCOPED (D-32): task scope reads
		// its task rows, global scope reads scope='global' rows — a foreign row
		// simply does not exist in this scope, so both directions get the same
		// honest 404 with no scope-mismatch oracle and no information leak.
		// Reuse the persisted name — no mint, no INSERT (the row already exists;
		// MAX(n)+1 stays correct because it persists). Spawn runs new-session -A
		// against the live session. The persisted label is captured into
		// reattachLabel and reapplied after Spawn (GAP-01) so a renamed survivor
		// keeps its custom name.
		var err error
		if req.Scope == "global" {
			err = h.db.QueryRow(`SELECT label FROM tmux_sessions WHERE scope = 'global' AND name = ?`, req.ReattachTmuxName).Scan(&reattachLabel)
		} else {
			err = h.db.QueryRow(`SELECT label FROM tmux_sessions WHERE task_id = ? AND name = ?`, req.TaskID, req.ReattachTmuxName).Scan(&reattachLabel)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &sessionCreateError{http.StatusNotFound, "no session to reattach"}
		}
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
		}
		opts.TmuxName = req.ReattachTmuxName
	} else {
		// Covers task bash tabs, global bash tabs, AND the unscoped /terminal
		// dev spawn — one code path (SHELL-02); the global scope reads the
		// same settings shell as tasks (GVIEW-03).
		sh, err := settings.Get(h.db, settings.KeyShell)
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
		}
		if sh == "tmux" {
			if req.Scope == "global" {
				// GLOBAL mint (D-11/D-02): the scope-scoped counter, name
				// kamacu-global-<n>. The 00018 XOR CHECK requires (NULL
				// task_id, scope 'global') to agree; the real mint-race
				// backstop is name UNIQUE — NULL task_ids are DISTINCT under
				// UNIQUE(task_id,n), so that composite never protects global
				// rows (same single-user localhost window the task path
				// accepts). n from the DB, NEVER the in-memory counter (it
				// resets on restart); insert BEFORE Spawn, exactly the task
				// posture.
				var n int64
				if err := h.db.QueryRow(`SELECT COALESCE(MAX(n),0)+1 FROM tmux_sessions WHERE scope = 'global'`).Scan(&n); err != nil {
					return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
				}
				name := fmt.Sprintf("kamacu-global-%d", n)
				// D-04 belt-and-braces: persist the default "Bash N" label at
				// INSERT (same two-writes-agree posture as the task mint).
				label := fmt.Sprintf("Bash %d", n)
				if _, err := h.db.Exec(`INSERT INTO tmux_sessions (task_id, scope, n, name, label) VALUES (NULL, 'global', ?, ?, ?)`, n, name, label); err != nil {
					return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
				}
				opts.TmuxName = name
			} else {
				// tmux shells are task-scoped: the name embeds the task id and the row
				// references tasks(id). The unscoped /terminal dev route gets an honest
				// 409 (D-56 posture) — NEVER a bare `tmux` exec, which would open an
				// unnamed session on the user's DEFAULT socket.
				if req.TaskID <= 0 {
					return nil, &sessionCreateError{http.StatusConflict, "tmux shells need a task — open a task's terminal"}
				}
				// n from the DB, NEVER the in-memory counter (it resets on restart; a
				// collision would make new-session -A silently attach a second tab to a
				// surviving shell — research Pitfall 4). Insert BEFORE Spawn reserves n
				// under UNIQUE(task_id,n); single-user localhost makes the read-then-
				// insert race window acceptable, with the constraint as backstop.
				var n int64
				if err := h.db.QueryRow(`SELECT COALESCE(MAX(n),0)+1 FROM tmux_sessions WHERE task_id = ?`, req.TaskID).Scan(&n); err != nil {
					return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
				}
				name := fmt.Sprintf("kamacu-%d-%d", req.TaskID, n)
				// D-04 belt-and-braces: persist the default "Bash N" label at INSERT so
				// the column is never transiently '' even if the later sess.Info().Label
				// back-fill UPDATE (below) fails. The two writes agree (both "Bash N"),
				// so the back-fill is idempotent reconciliation, not a conflict.
				label := fmt.Sprintf("Bash %d", n)
				if _, err := h.db.Exec(`INSERT INTO tmux_sessions (task_id, n, name, label) VALUES (?, ?, ?, ?)`, req.TaskID, n, name, label); err != nil {
					return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
				}
				opts.TmuxName = name
			}
		} else {
			opts.Shell = sh
		}
	}
	// Spawn's stat pre-check covers a vanished worktree dir → same 500 path.
	if req.PendingBeforeSpawn != nil && !req.PendingBeforeSpawn() {
		return nil, &sessionCreateError{http.StatusConflict, "Status check was cancelled"}
	}
	if req.Pending != nil {
		_, reason, err := h.pendingCandidate(*req.Pending, req.TaskID)
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "could not check task eligibility"}
		}
		if reason != "" {
			return nil, &sessionCreateError{http.StatusConflict, reason}
		}
	}
	if req.ctx != nil && req.ctx.Err() != nil && kind == session.KindAgent && agentEngine == "pi" {
		return nil, &sessionCreateError{http.StatusRequestTimeout, "Pi launch was cancelled"}
	}
	if kind == session.KindAgent && agentEngine == "pi" {
		root, err := pi.SessionRoot(h.db)
		if err != nil {
			return nil, &sessionCreateError{http.StatusInternalServerError, "could not locate Pi session storage"}
		}
		var managedArgs []string
		if opts.AssistantID != "" {
			managedArgs, err = pi.AssistantArgs(root, opts.AssistantID, opts.Cwd)
			if err != nil {
				return nil, &sessionCreateError{http.StatusConflict, "couldn't open the Pi assistant conversation: " + err.Error()}
			}
		} else if req.Resume {
			file, err := pi.ResumeFile(root, req.TaskID, piID.String, opts.Cwd, piFile)
			if err != nil {
				return nil, &sessionCreateError{http.StatusConflict, "the previous Pi conversation is unavailable in this working directory"}
			}
			// An ID lookup fails when the transcript disappears between the
			// check and launch. Pi opens a missing path as a new session.
			managedArgs = []string{"--session-dir", filepath.Dir(file), "--session", piID.String}
		} else {
			piFreshID = uuid.NewString()
			piFreshDir, err = pi.CreateSessionDir(root, req.TaskID, piFreshID)
			if err != nil {
				slog.Warn("creating Pi session directory", "task", req.TaskID, "error", err)
				return nil, &sessionCreateError{http.StatusInternalServerError, "could not create Pi session storage"}
			}
			managedArgs = []string{"--session-dir", piFreshDir, "--session-id", piFreshID}
		}
		opts.AgentArgs = append(append([]string{opts.AgentArgs[0]}, managedArgs...), opts.AgentArgs[1:]...)
	}
	opts.PiSessionID = piFreshID
	if kind == session.KindAgent {
		switch agentEngine {
		case "opencode", "antigravity":
			opts.CaptureID = !req.Resume
		case "codex":
			opts.CaptureID = !req.Resume || cxid.String == ""
		}
	}
	sess, err := h.mgr.Spawn(opts)
	if err != nil {
		if piFreshDir != "" {
			_ = os.Remove(piFreshDir)
		}
		// Release the reserved n ONLY on a fresh spawn — the name was never
		// used. A reattach row is a pre-existing survivor, NOT a freshly
		// reserved n: never delete it on a transient spawn failure (D-89 owns
		// its eventual GC when the underlying tmux session is conclusively dead).
		if opts.TmuxName != "" && !reattach {
			if _, derr := h.db.Exec(`DELETE FROM tmux_sessions WHERE name = ?`, opts.TmuxName); derr != nil {
				slog.Warn("releasing tmux session row", "name", opts.TmuxName, "error", derr)
			}
		}
		if errors.Is(err, session.ErrTmuxNotFound) {
			// D-84: honest error, never a silent bash fallback. 409 (not 500) so
			// the frontend renders the message verbatim.
			return nil, &sessionCreateError{http.StatusConflict, "tmux not found — change the shell setting or reinstall"}
		}
		slog.Warn("starting terminal", "task", opts.TaskID, "error", err)
		return nil, &sessionCreateError{http.StatusInternalServerError, "couldn't start a session"}
	}
	if opts.AssistantID != "" {
		// The panel replays the last terminal until its replacement starts.
		for _, previous := range h.mgr.ListAssistant() {
			if previous.ID != sess.Info().ID && previous.Status == session.StatusExited {
				_ = h.mgr.Remove(previous.ID)
			}
		}
	} else if err := persistLaunchID(h.db, sess, piFreshID); err != nil {
		slog.Warn("persisting conversation ID", "session", sess.Info().ID, "error", err)
		if piFreshID != "" {
			sess.Stop()
			return nil, &sessionCreateError{http.StatusInternalServerError, "could not save Pi session identity"}
		}
	}
	h.markStarted(kind, req.TaskID)
	if opts.CaptureID {
		captureConversation(h.db, h.mgr, sess, opts.Cwd, opts.TaskCreatedAt)
	}
	// GAP-01: restore the survivor's persisted custom label onto the reattached
	// session. Spawn re-derived a fresh "Bash N" (it has no label param); without
	// this the wire reply shows the wrong name AND the back-fill below would
	// overwrite the stored custom label with that default. An empty stored label
	// is left as the derived default (matches reconcile's empty-label handling).
	if reattach && reattachLabel != "" {
		sess.SetLabel(reattachLabel)
	}
	// tmux label back-fill, warn-only (same degradation posture as the agent
	// claude_session_id persist above): a failed write costs only the Phase 9
	// resume label, never the session.
	if opts.TmuxName != "" {
		if _, err := h.db.Exec(`UPDATE tmux_sessions SET label = ? WHERE name = ?`, sess.Info().Label, opts.TmuxName); err != nil {
			slog.Warn("persisting tmux session label", "name", opts.TmuxName, "error", err)
		}
	}
	return sess, nil
}

// stop handles POST /api/sessions/{id}/stop. Stop blocks up to the 5s
// SIGTERM grace (D-14), so it runs in a goroutine and the reply is 202
// immediately. Idempotent: stopping an already-exited session is a no-op
// that still returns 202.
func (h *sessionHandlers) stop(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	var req struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid stop request")
		return
	}
	switch req.Source {
	case "terminal":
		go sess.StopFromTerminal()
	case "", "external":
		go sess.Stop()
	default:
		writeError(w, http.StatusBadRequest, "invalid stop source")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// input handles POST /api/sessions/{id}/input — writes a message to the
// session's PTY via the existing WriteInput primitive (the same code path
// the browser WS handler uses at internal/ws/handler.go:164). This is the
// server-side half of the v1.11 D-14 read-only-terminal REVERSAL for the
// agent delegate surface: the MCP bridge reaches the PTY-write primitive
// through this HTTP endpoint, NOT through the WS frame protocol. The browser
// WS interactive surface is unchanged.
//
// The message is sent to the PTY as TWO SEPARATE WriteInput calls:
//  1. The body wrapped in ANSI bracketed paste markers (ESC[200~<body>ESC[201~).
//  2. A single "\r" submit key, written AFTER the closing bracket.
//
// The bracketed wrap is the deterministic fix. Raw-mode TUIs (Claude Code
// via Ink, opencode, anything readline/bubbletea-based with bracketed paste
// enabled) run a heuristic paste detector on stdin chunks; programmatic
// writes arrive at PTY-read speed (far faster than human typing), so the
// heuristic fires on essentially any write and absorbs any embedded "\r" as
// paste content rather than the Enter key. The explicit brackets tell the
// TUI "this is one paste event", bypassing the heuristic; the trailing "\r"
// lands OUTSIDE the bracket as a standalone Enter keystroke that submits the
// captured paste. See wrapInputForWrite for the full rationale + the
// iterative diagnosis trail. No quoting, escaping, or content sanitization
// — verbatim passthrough (the brackets are transport, not content).
func (h *sessionHandlers) input(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := sendTerminalMessage(sess, req.Message); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	body, submit := wrapInputForWrite(req.Message)
	writeJSON(w, http.StatusOK, map[string]int{"bytes_written": len(body) + len(submit)})
}

func sendTerminalMessage(sess *session.Session, message string) error {
	body, submit := wrapInputForWrite(message)
	return sess.WriteMessage([]byte(body), []byte(submit))
}

// Keep exact keystrokes separate from /input. An older server must reject
// the request instead of interpreting unfamiliar fields as an empty submit.
func (h *sessionHandlers) keys(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys string `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil || req.Keys == "" {
		writeError(w, 400, "expected non-empty terminal keys")
		return
	}
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "session not found")
		return
	}
	// External input must not report browser presence or keyboard activity.
	if err := sess.WriteMessage([]byte(req.Keys), nil); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]int{"bytes_written": len(req.Keys)})
}

func (h *sessionHandlers) resize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cols        uint16 `json:"cols"`
		Rows        uint16 `json:"rows"`
		ForceRedraw bool   `json:"force_redraw"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil ||
		req.Cols == 0 || req.Rows == 0 || req.Cols > 1000 || req.Rows > 1000 {
		writeError(w, 400, "cols and rows must be between 1 and 1000")
		return
	}
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "session not found")
		return
	}
	if err := sess.Resize(req.Cols, req.Rows, req.ForceRedraw); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// wrapInputForWrite decomposes a request message into the ordered pair of
// WriteInput payloads the input handler sends to the PTY: the message (any
// request-supplied trailing terminator stripped) wrapped in ANSI bracketed
// paste markers (ESC[200~ ... ESC[201~) as the FIRST payload, then a single
// "\r" submit key as the SECOND. The handler writes them as two separate
// WriteInput calls, never one combined write.
//
// Raw-mode TUIs (Claude Code via Ink, opencode, anything readline/bubbletea-
// based with bracketed paste enabled) run a heuristic paste detector on stdin
// chunks: a single programmatic write arrives at PTY-read speed (microseconds,
// far faster than human typing), so the heuristic fires on essentially any
// write and buffers the chunk for paste-preview. Any "\r" embedded in that
// chunk is consumed as paste CONTENT rather than the Enter key — the prompt
// text lands but never submits. The explicit bracketed paste sequence tells
// the TUI "this is one paste event, here is where it starts and ends",
// bypassing the heuristic entirely. The trailing "\r" is written as a
// SEPARATE call AFTER the closing bracket so the TUI reads it as a standalone
// Enter keystroke and submits the captured paste. This is the canonical
// "paste and submit" sequence every modern terminal emulator uses.
//
// "\r" (carriage return, 0x0d) is the submit key, not "\n": raw-mode TUIs
// read "\r" as Enter and treat "\n" as a literal line feed that does not
// submit. Internal "\n"s in a multi-line body are preserved verbatim — only
// the trailing terminator is stripped here and re-added as a standalone "\r"
// write by the caller.
//
// Iterative diagnosis trail: 260728-s5a established the "\r" (not "\n")
// submit key; 260728-sm5 split the body and submit key into two WriteInput
// calls; 260728-t4c added the bracketed paste wrap (the deterministic fix —
// the split alone was necessary but insufficient, as the body chunk still
// tripped the heuristic without explicit brackets). Verified live against
// Claude Code v2.1.22 / Opus 5 on session 70e5cae0-cb84-41f2-8c14-3f2897e7ac61:
// an idle agent transitions to working within seconds once the bracketed
// body + standalone CR land. See quick-task 260728-t4c SUMMARY.
func wrapInputForWrite(msg string) (body, submit string) {
	msg = strings.TrimSuffix(msg, "\n")
	msg = strings.TrimSuffix(msg, "\r")
	// The xterm bracketed-paste spec: the MODE a terminal enables is CSI ?2004
	// h, but the paste DELIMITERS it sends back are CSI 200 ~ / CSI 201 ~ —
	// 200/201, never 2004 (the original constants confused the two, leaking a
	// stray '~' into readline command lines — every plain-bash submission
	// through this endpoint parsed as "~<cmd>" and failed; caught by the
	// Phase-15 cwd-proof test).
	const (
		pasteStart = "\x1b[200~" // ESC[200~ — bracketed paste start (6 bytes)
		pasteEnd   = "\x1b[201~" // ESC[201~ — bracketed paste end (6 bytes)
	)
	return pasteStart + msg + pasteEnd, "\r"
}

// maxLabelRunes bounds a stored+rendered session label (T-24-01): an unbounded
// user-supplied label could bloat the tmux_sessions row and the rendered tab
// strip. 200 runes is generous for a human tab name.
const maxLabelRunes = 200

// defaultTmuxLabel re-derives the deterministic "Bash <n>" default from a
// machine-minted tmux session name (kamacu-<task>-<n>). The name is
// server-controlled, not user input. On a malformed name it returns a safe
// non-empty "Bash" — never the old question-mark sentinel — so a restarted
// survivor and an empty-reset both always show a real, non-sentinel name.
func defaultTmuxLabel(tmuxName string) string {
	if i := strings.LastIndexByte(tmuxName, '-'); i >= 0 {
		if n, err := strconv.Atoi(tmuxName[i+1:]); err == nil {
			return fmt.Sprintf("Bash %d", n)
		}
	}
	return "Bash"
}

// rename handles PATCH /api/sessions/{id} — renames a session's display label
// (TABS-01/02). The label is set in memory via the mutex-guarded SetLabel (so it
// survives navigating away and reopening the task for ALL bash tabs), and for
// tmux-backed tabs is ALSO persisted to tmux_sessions.label so it survives a
// server restart. An unknown session id is 404 (T-24-02: h.mgr.Get gates against
// arbitrary/foreign ids). A trimmed-empty label RESETS a tmux tab to its
// re-derived "Bash N" default (D-05). The label is trimmed and capped at
// maxLabelRunes (T-24-01). Persistence is warn-only, mirroring the spawn
// back-fill.
func (h *sessionHandlers) rename(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	var req struct {
		Label *string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	// Absent label: nothing to rename — return the current snapshot unchanged.
	if req.Label == nil {
		writeJSON(w, http.StatusOK, sess.Info())
		return
	}
	newLabel := strings.TrimSpace(*req.Label)
	// D-05: an empty/whitespace commit resets to the auto default. For a tmux tab
	// the default is re-derivable from the kamacu-<task>-<n> name. A non-tmux
	// (plain-bash) tab has no derivable ordinal here (the per-task counter lives
	// in the manager and is not exposed on Session), so an empty reset leaves the
	// current label unchanged. The worker keeps that label across restarts.
	if newLabel == "" {
		if sess.TmuxName() != "" {
			newLabel = defaultTmuxLabel(sess.TmuxName())
		} else {
			newLabel = sess.Info().Label
		}
	}
	// Cap the trimmed label (T-24-01) to bound the stored+rendered string.
	if runes := []rune(newLabel); len(runes) > maxLabelRunes {
		newLabel = string(runes[:maxLabelRunes])
	}
	sess.SetLabel(newLabel)
	// tmux tabs additionally persist so the rename survives a restart — the SAME
	// statement the spawn back-fill uses, warn-only on error (same degradation
	// posture: a failed write costs only the restart label, never the session).
	if sess.TmuxName() != "" {
		if _, err := h.db.Exec(`UPDATE tmux_sessions SET label = ? WHERE name = ?`, newLabel, sess.TmuxName()); err != nil {
			slog.Warn("persisting tmux session label", "name", sess.TmuxName(), "error", err)
		}
	}
	writeJSON(w, http.StatusOK, sess.Info())
}

// delete handles DELETE /api/sessions/{id} — removes an EXITED session,
// freeing its replay ring. Running sessions must be stopped first.
func (h *sessionHandlers) delete(w http.ResponseWriter, r *http.Request) {
	err := h.mgr.Remove(r.PathValue("id"))
	switch {
	case errors.Is(err, session.ErrNotFound):
		writeError(w, http.StatusNotFound, "session not found")
	case errors.Is(err, session.ErrStillRunning):
		writeError(w, http.StatusConflict, "session is still running. Stop it first.")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- opencode session-id discovery (M002/S03/T03, Strategy B) ---------------
//
// opencode owns + mints its own opaque ses_… id (stored in
// ~/.local/share/opencode/opencode.db, keyed by the session's directory = the
// worktree path). Unlike claude — where kamacu mints --session-id <uuid> and
// always knows it — kamacu must DISCOVER opencode's id. Strategy A (capture
// the id from the plugin's session.created hook) was ruled out by a host-gated
// spike (MEM034): opencode 1.17.15 does NOT fire session.created for a TUI
// spawn. Strategy B discovers the id by parsing `opencode session list
// --format json` and filtering on directory == worktree.
//
// The session row only appears AFTER the user's first turn (a TUI boot with no
// input writes nothing to opencode.db — verified empirically), so discovery is
// an ASYNC bounded poll, never a spawn-time read (the async-capture-timing
// pitfall: asserting a non-empty id immediately after Spawn would race).

// discoverOpenCodeSession finds a conversation in dir, optionally restricting
// the search to one created since a fresh launch in a shared folder. It is an
// injectable package var so CI tests STUB it (no real opencode binary in CI);
// the default implementation shells out to the real `opencode session list`.
//
// Two opencode behaviors make the cwd + $PWD pinning load-bearing (MEM035/MEM036):
//   - opencode resolves a session's `directory` from $PWD, not getcwd().
//   - `opencode session list` is scoped to the CURRENT project (resolved from
//     $PWD), so it lists only the worktree's sessions — NOT every session on
//     the host. Running it without PWD=worktree queries the wrong project.
//
// Both cmd.Dir and PWD are pinned to the worktree so the listing is scoped to
// the right project AND the recorded directory matches the filter.
var discoverOpenCodeSession = func(ctx context.Context, dir string, since int64) (string, error) {
	cmd := exec.CommandContext(ctx, "opencode", "session", "list", "--format", "json")
	cmd.Dir = dir                              // scope the listing to the worktree's project
	cmd.Env = append(os.Environ(), "PWD="+dir) // opencode resolves the project from $PWD
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("opencode session list: %w", err)
	}
	return parseOpenCodeSessionList(out, dir, since)
}

// opencodeSessionEntry is the JSON shape of one element of `opencode session
// list --format json` (verified against opencode 1.17.15). directory is the
// session's launch directory. Updated and Created are milliseconds since epoch.
type opencodeSessionEntry struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Updated   int64  `json:"updated"`
	Created   int64  `json:"created"`
	ProjectID string `json:"projectId"`
	Directory string `json:"directory"`
}

// parseOpenCodeSessionList returns the most recently updated session in a
// worktree, or the sole new session in a shared folder. Tolerates "no sessions"
// shapes opencode emits (empty output, [] , null). An unexpected non-array JSON
// shape is an error so the caller logs it (rather than silently returning "",
// which would look identical to "no session yet" and hide a parser drift).
func parseOpenCodeSessionList(out []byte, dir string, since int64) (string, error) {
	if len(bytes.TrimSpace(out)) == 0 {
		return "", nil // opencode prints nothing when there are zero sessions
	}
	var entries []opencodeSessionEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return "", fmt.Errorf("parse opencode session list json: %w", err)
	}
	var bestID string
	var bestUpdated int64
	for _, e := range entries {
		if e.ID == "" || e.Directory != dir {
			continue
		}
		if since > 0 {
			if e.Created < since {
				continue
			}
			if bestID != "" {
				return "", nil // Multiple new conversations. Don't guess.
			}
			bestID = e.ID
			continue
		}
		// Most-recently-updated wins: a manual opencode in the same worktree
		// would otherwise let an older id resume the wrong conversation.
		if e.Updated > bestUpdated {
			bestID = e.ID
			bestUpdated = e.Updated
		}
	}
	return bestID, nil
}

// opencodePersistTarget is the parametrized persist step of the opencode
// capture poller (Phase 15, T-15-06): WHERE a discovered ses_… id lands. Task
// spawns use taskPersistTarget(id) — UPDATE tasks; global spawns use
// globalPersistTarget() — UPDATE the global_task singleton. The two targets
// are separate closures over separate SQL, so a wrong-table write is
// structurally inexpressible (no task-id sentinel can reach the global
// UPDATE, and vice versa) — and there is exactly ONE poller, parametrized,
// never a forked copy.
type opencodePersistTarget struct {
	owner   string // log label ("task <id>" / "global")
	persist func(db *sql.DB, opencodeSessionID string) error
}

// taskPersistTarget writes tasks.opencode_session_id for taskID — the
// restart-resume key of a task-scoped opencode agent.
func taskPersistTarget(taskID int64) opencodePersistTarget {
	return opencodePersistTarget{
		owner: fmt.Sprintf("task %d", taskID),
		persist: func(db *sql.DB, id string) error {
			// A folder can also have a stopped sibling task with this ID.
			_, err := db.Exec(`UPDATE tasks SET opencode_session_id = ? WHERE id = ?
				AND (project_folder IS NULL OR NOT EXISTS (
					SELECT 1 FROM tasks other WHERE other.id <> ? AND other.opencode_session_id = ?
				))`, id, taskID, taskID, id)
			return err
		},
	}
}

// globalPersistTarget writes global_task.opencode_session_id on the singleton
// row — the restart-resume key of the global (Scratchpad) opencode agent.
func globalPersistTarget() opencodePersistTarget {
	return opencodePersistTarget{
		owner: "global",
		persist: func(db *sql.DB, id string) error {
			_, err := db.Exec(`UPDATE global_task SET opencode_session_id = ? WHERE id = 1`, id)
			return err
		},
	}
}

// captureOpencodeSessionAsync polls opencode's session DB until the freshly
// spawned opencode session's ses_id appears (after the user's first turn) and
// persists it via the parametrized target (tasks.opencode_session_id for a
// task spawn, the global_task singleton for a global one). It runs in its own
// goroutine launched by the create handler for a fresh opencode spawn.
//
// Exit conditions: discovery succeeds (id persisted + return); the session
// exits (done fires — the opencode row persists in opencode.db keyed by
// directory, so one final best-effort capture handles the case where the turn
// ran after the active window); or the hard cap elapses (paranoia backstop —
// done should always fire). The active window bounds subprocess churn (a poll
// is one `opencode session list` invocation); after it, the goroutine idles
// (blocked on the session's done channel) until the on-exit final attempt.
// All failures are warn-only: capture is best-effort and must never affect the
// live session.
func captureOpencodeSessionAsync(db *sql.DB, mgr *session.Manager, sess *session.Session, target opencodePersistTarget, worktreeDir string) {
	info := sess.Info()
	var since int64
	if info.Assistant {
		since = info.CreatedAt.UnixMilli()
	} else if !info.Global {
		var shared bool
		if err := db.QueryRow(`SELECT project_folder IS NOT NULL FROM tasks WHERE id=?`, info.TaskID).Scan(&shared); err != nil {
			slog.Warn("checking OpenCode session directory", "owner", target.owner, "error", err)
			return
		}
		if shared {
			since = info.CreatedAt.UnixMilli()
		}
	}
	done := sess.Done()
	const (
		pollInterval = 2 * time.Second
		activeWindow = 10 * time.Minute // bounds polling churn; covers realistic first-turn latency
		hardCap      = 60 * time.Minute // goroutine-lifetime backstop; done should always fire first
	)
	// attempt runs ONE discovery + persist. Returns true once captured (caller stops).
	attempt := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		id, err := discoverOpenCodeSession(ctx, worktreeDir, since)
		if err != nil {
			slog.Warn("discovering opencode session id", "owner", target.owner, "error", err)
			return false
		}
		if id == "" {
			return false // no session row yet (the user hasn't run a turn)
		}
		if since > 0 {
			// Two fresh OpenCode launches can share a directory. If either
			// could have created this conversation, don't assign it to a task.
			for _, other := range mgr.List() {
				if other.Engine != "opencode" || other.ID == info.ID || other.Status != session.StatusRunning {
					continue
				}
				var ambiguous bool
				err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND working_dir=?
					AND (opencode_session_id IS NULL OR opencode_session_id=?))`, other.TaskID, worktreeDir, id).Scan(&ambiguous)
				if err != nil {
					slog.Warn("checking OpenCode session ownership", "owner", target.owner, "error", err)
					return false
				}
				if ambiguous {
					slog.Warn("skipping ambiguous OpenCode conversation in shared folder", "owner", target.owner)
					sess.MarkConversationCaptured()
					return true
				}
			}
		}
		if err := target.persist(db, id); err != nil {
			slog.Warn("persisting opencode session id", "owner", target.owner, "error", err)
			return false
		}
		sess.MarkConversationCaptured()
		slog.Info("captured opencode session id", "owner", target.owner, "opencode_session_id", id)
		return true
	}

	active := time.NewTimer(activeWindow)
	defer active.Stop()
	hard := time.NewTimer(hardCap)
	defer hard.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// Immediate first attempt (cheap; occasionally the turn already ran).
	if attempt() {
		return
	}
	for {
		select {
		case <-done:
			// Session exited. The opencode row persists in opencode.db, so one
			// final capture handles a turn that ran late (even after the active
			// window). If discovery still finds nothing, the user never ran a
			// turn — there is genuinely nothing to resume.
			attempt()
			return
		case <-hard.C:
			return // backstop; done() should have fired
		case <-active.C:
			// Active window elapsed: stop polling, idle until the session exits
			// (an idle goroutine is free), then make the final capture attempt.
			ticker.Stop()
			select {
			case <-done:
				attempt()
				return
			case <-hard.C:
				return
			}
		case <-ticker.C:
			if attempt() {
				return
			}
		}
	}
}

// --- codex session-id capture ------------------------------------------------
//
// codex mints its own session uuid (rollout files under ~/.codex/sessions)
// and every hook payload the kamacu profile POSTs carries it (session_id —
// verified against codex 0.157.0). Capture therefore needs NO subprocess
// discovery (unlike opencode's `session list` scan): the hook receiver
// records the id onto the Session (Session.SetCodexSessionID, first capture
// wins), and this poller persists it to the session owner's resume column —
// tasks.codex_session_id, or the global_task singleton for a global spawn —
// which is the restart-resume key (the `codex resume <id>` argv reads it).
// When hooks are unavailable, the normal exit footer supplies a fallback ID.

type terminalPersistTarget struct {
	owner   string
	persist func(db *sql.DB, id string) error
}

// codexTaskPersistTarget writes tasks.codex_session_id for taskID — the
// restart-resume key of a task-scoped codex agent.
func codexTaskPersistTarget(taskID int64) terminalPersistTarget {
	return terminalPersistTarget{
		owner: fmt.Sprintf("task %d", taskID),
		persist: func(db *sql.DB, id string) error {
			_, err := db.Exec(`UPDATE tasks SET codex_session_id = ? WHERE id = ?`, id, taskID)
			return err
		},
	}
}

// codexGlobalPersistTarget writes global_task.codex_session_id on the
// singleton row — the restart-resume key of the global (Scratchpad) codex
// agent.
func codexGlobalPersistTarget() terminalPersistTarget {
	return terminalPersistTarget{
		owner: "global",
		persist: func(db *sql.DB, id string) error {
			_, err := db.Exec(`UPDATE global_task SET codex_session_id = ? WHERE id = 1`, id)
			return err
		},
	}
}

// Save a CLI-assigned ID as soon as the terminal reveals it. Check once
// more after draining the PTY, when an exit footer may be the only evidence.
func captureTerminalID(db *sql.DB, sess *session.Session, read func() string, target terminalPersistTarget) {
	const pollInterval = 500 * time.Millisecond
	done := sess.Done()
	attempt := func() bool {
		id := read()
		if id == "" {
			return false // no ID captured yet
		}
		if err := target.persist(db, id); err != nil {
			slog.Warn("persisting conversation ID", "owner", target.owner, "error", err)
			return false
		}
		sess.MarkConversationCaptured()
		slog.Info("captured conversation ID", "owner", target.owner, "engine", sess.Info().Engine)
		return true
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	if attempt() {
		return
	}
	for {
		select {
		case <-done:
			attempt() // final: the drained exit footer is now available
			return
		case <-ticker.C:
			if attempt() {
				return
			}
		}
	}
}

// --- Phase 08 read-only endpoints (MCPSESS-01/02/03 server-side) --------------
//
// These handlers back the MCP bridge's session tools. They consume ONLY
// session.Info/Snapshot — never the PTY-write primitive (D-14). The bridge
// (separate process) crosses the loopback boundary to read session state + the
// ring snapshot here; the type-level read-only contract is proven by the
// scoped grep gate (zero references to the write primitive below).

// defaultOutputBytes is the default byte count returned by get_session_output
// when ?bytes is absent or empty (D-05). 4 KiB is enough for an MCP agent to
// read the recent tail without paying the full 512 KiB cost on every poll.
const defaultOutputBytes = 4096

// maxOutputBytes caps get_session_output's ?bytes value (D-06 / Pitfall 8 /
// T-08-02): the ring is 1 MiB, but the bridge's maxBodyBytes ceiling is 1 MiB
// and base64 inflates by ~4/3, so a 512 KiB slice yields a ~683 KiB envelope
// that fits comfortably under the cap.
const maxOutputBytes = 512 * 1024

// sessionDetail is the wire shape for the read endpoints: it embeds
// session.Info (so every existing JSON tag flows through unchanged) and adds
// the D-10 task->project->agent JOIN fields taskTitle/projectName/agentName.
// Dev sessions (TaskID==0) keep empty JOIN fields (omitted on the wire via
// omitempty).
type sessionDetail struct {
	PRLinks      []store.PRLink     `json:"pr_links,omitempty"`
	ObservedWork *store.SessionWork `json:"observed_work,omitempty"`
	session.Info
	TaskTitle   string `json:"taskTitle,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	AgentName   string `json:"agentName,omitempty"`
}

// sessionOutputEnvelope is the D-08 snapshot shape returned by
// get_session_output: base64-encoded last-N ring bytes plus a clamped flag.
type sessionOutputEnvelope struct {
	Encoding string `json:"encoding"` // always "base64" — PTY output is arbitrary bytes; text frames would corrupt split UTF-8
	Output   string `json:"output"`
	Bytes    int    `json:"bytes"`   // the number of raw PTY bytes encoded (≤ requested)
	Clamped  bool   `json:"clamped"` // true when the requested bytes value exceeded maxOutputBytes
}

// sessionContext bundles the per-task DB columns attached to a session.Info
// for the read endpoints' wire shape (D-10): the task's title, the project's
// name, and the agent's name. Empty when the task row is missing from the DB
// (a session outlived its task row) — mirrors agents.go's `continue` posture.
type sessionContext struct {
	taskTitle   string
	projectName string
	agentName   string
}

// joinSessionContext loads taskTitle/projectName/agentName for each task ID
// present in infos in ONE query (D-11: never N round-trips per session). The
// shape mirrors the canonical tasks->projects->agents JOIN at agents.go:99.
// A query failure degrades to empty fields (the read path stays usable);
// entries whose taskID is missing from the DB (deleted under a still-tracked
// session) also get zero values. Returns a map keyed by task ID. Dev sessions
// (TaskID==0) are skipped and never reach the DB.
func (h *sessionHandlers) joinSessionContext(infos []session.Info) map[int64]sessionContext {
	out := make(map[int64]sessionContext, len(infos))
	ids := make([]any, 0, len(infos))
	for _, info := range infos {
		if info.TaskID <= 0 {
			continue
		}
		if _, seen := out[info.TaskID]; seen {
			continue
		}
		out[info.TaskID] = sessionContext{}
		ids = append(ids, info.TaskID)
	}
	if len(ids) == 0 {
		return out
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := h.db.Query(
		`SELECT t.id, t.title, p.name, a.name
		 FROM tasks t
		 JOIN projects p ON p.id = t.project_id
		 JOIN task_agents ta ON ta.task_id = t.id
		 JOIN agents a ON a.id = ta.agent_id
		 WHERE t.id IN (`+placeholders+`)`, ids...)
	if err != nil {
		slog.Warn("joinSessionContext: query", "error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var (
			tid      int64
			ctx      sessionContext
			projName sql.NullString
			agName   sql.NullString
		)
		if err := rows.Scan(&tid, &ctx.taskTitle, &projName, &agName); err != nil {
			slog.Warn("joinSessionContext: scan", "error", err)
			return out
		}
		ctx.projectName = projName.String
		ctx.agentName = agName.String
		out[tid] = ctx
	}
	if err := rows.Err(); err != nil {
		slog.Warn("joinSessionContext: rows", "error", err)
	}
	return out
}

// getSession handles GET /api/sessions/{id} (MCPSESS-02 server-side). Returns
// session.Info plus the D-10 JOIN fields for a live OR exited in-memory
// session (D-12: Snapshot/Info survive exit). Unknown ids return 404.
func (h *sessionHandlers) getSession(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	info := sess.Info()
	links, err := store.SessionPRLinks(r.Context(), h.db, info.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	work, err := store.WorkForSession(r.Context(), h.db, info.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// Global entries get the honest synthesized labels (GINT-02) — same
	// per-entry gating as the list loop, never a 0-keyed ctxByTask lookup.
	if info.Global {
		gctx := h.globalSessionContext()
		writeJSON(w, http.StatusOK, sessionDetail{
			Info: info, PRLinks: links, ObservedWork: work,
			TaskTitle:   "Scratchpad",
			ProjectName: "Global",
			AgentName:   gctx.agentName,
		})
		return
	}
	ctxByTask := h.joinSessionContext([]session.Info{info})
	ctx := ctxByTask[info.TaskID]
	writeJSON(w, http.StatusOK, sessionDetail{
		Info: info, PRLinks: links, ObservedWork: work,
		TaskTitle:   ctx.taskTitle,
		ProjectName: ctx.projectName,
		AgentName:   ctx.agentName,
	})
}

// getSessionOutput handles GET /api/sessions/{id}/output?bytes=N (MCPSESS-03
// server-side). Returns a D-08 JSON envelope with the LAST N ring bytes
// base64-encoded. bytes defaults to defaultOutputBytes and is clamped to
// [1, maxOutputBytes]; clamped=true when the requested value exceeded the cap
// (T-08-02). Unknown ids return 404.
func (h *sessionHandlers) getSessionOutput(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	// Parse bytes: default when absent/empty, clamp to [1, maxOutputBytes].
	// An unparseable value is a 400 — same posture as the list filter.
	want := defaultOutputBytes
	clamped := false
	if raw := r.URL.Query().Get("bytes"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid bytes")
			return
		}
		if parsed > maxOutputBytes {
			clamped = true
			parsed = maxOutputBytes
		}
		if parsed == 0 {
			parsed = 1 // clamp the floor at 1 — a 0-byte slice is never useful
		}
		want = parsed
	}
	// Snapshot is read-only on the existing 1 MiB ring — no new long-lived
	// state. The last-N slice is the tail; base64 handles arbitrary bytes
	// safely (a text frame would corrupt split multi-byte PTY sequences).
	snap := sess.Snapshot()
	start := len(snap) - want
	if start < 0 {
		start = 0
	}
	lastN := snap[start:]
	writeJSON(w, http.StatusOK, sessionOutputEnvelope{
		Encoding: "base64",
		Output:   base64.StdEncoding.EncodeToString(lastN),
		Bytes:    len(lastN),
		Clamped:  clamped,
	})
}

// defaultSubscribeDuration is the default bound on a subscribe stream when
// ?duration_seconds is absent (MCPSESS-04). 30s matches the agent's typical
// poll cadence without holding a request open indefinitely.
const defaultSubscribeDuration = 30 * time.Second

// maxSubscribeDuration caps the subscribe stream duration (MCPSESS-04 /
// T-08-03): a misbehaving bridge can never pin a goroutine on this handler
// past 5 minutes; the SDK ctx cancel is the real backstop on the bridge side.
const maxSubscribeDuration = 300 * time.Second

// subscribeSessionOutput handles GET /api/sessions/{id}/subscribe
// (MCPSESS-04 server-side). It streams raw PTY octets as
// application/octet-stream for a bounded duration (default 30s, cap 300s),
// drains the ring replay when include_history is absent (D-02), and Detaches
// on EVERY return path (SC3) — including client disconnect.
//
// Read-only contract (D-14): the handler consumes ONLY session.Attach/Detach/
// Done — never the PTY-write primitive, never the WS frame protocol. It is
// plain HTTP chunked output. The handler is the per-request reader; no
// goroutine launched here outlives the request (milestone rule: no new
// long-lived/background goroutines inside Kamacu).
//
// Mirrors internal/ws/handler.go's attach->stream->detach loop MINUS the
// readLoop (this is the read-only half: no WS PTY-input frame, no PTY-write
// call, no Resize — the bridge is read-only).
func (h *sessionHandlers) subscribeSessionOutput(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.mgr.Get(r.PathValue("id"))
	if !ok {
		// 404 BEFORE writing any stream bytes — the bridge reads status + body.
		writeError(w, http.StatusNotFound, "session not found")
		return
	}

	// Parse duration_seconds: default when absent; clamp to [1s, maxSubscribeDuration].
	// A parse error or a negative value is a 400 — same posture as the other readers.
	duration := defaultSubscribeDuration
	if raw := r.URL.Query().Get("duration_seconds"); raw != "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds < 0 {
			writeError(w, http.StatusBadRequest, "invalid duration_seconds")
			return
		}
		if seconds < 1 {
			seconds = 1
		}
		d := time.Duration(seconds) * time.Second
		if d > maxSubscribeDuration {
			d = maxSubscribeDuration
		}
		duration = d
	}

	// include_history defaults false (D-02: live-only unless explicitly opted in).
	includeHistory := false
	if raw := r.URL.Query().Get("include_history"); raw != "" {
		switch strings.ToLower(raw) {
		case "1", "true", "yes":
			includeHistory = true
		}
	}

	// Headers FIRST: set the content type before WriteHeader. The body is raw
	// PTY octets (application/octet-stream) — never a WS frame, never JSON.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)

	// http.Flusher may be nil on some ResponseWriter wrappers; guard every Flush.
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush() // push the 200 + headers immediately
	}

	connID := uuid.NewString()
	q := sess.Attach(connID)
	// SC3: defer Detach runs on EVERY return path — client disconnect, duration
	// cap, queue close, or a panic recovery. Detach NEVER touches the PTY
	// (session.go:356) — it only removes the conn from the fan-out map.
	defer sess.Detach(connID)

	if !includeHistory {
		// D-02: drain the ring-replay first message under the same lock that
		// registered the queue (session.go:346) so only post-attach output
		// streams. Guard with r.Context().Done() so a client that disconnected
		// during replay-drain still returns promptly (defer Detach handles cleanup).
		select {
		case _, ok := <-q:
			if !ok {
				return // session exited before any replay — queue already closed
			}
		case <-r.Context().Done():
			return
		}
	}

	timer := time.NewTimer(duration)
	defer timer.Stop()
	for {
		select {
		case chunk, ok := <-q:
			if !ok {
				// Queue closed = session exited (markExited session.go:192-194);
				// buffered output was already delivered before close.
				return
			}
			if _, err := w.Write(chunk); err != nil {
				// Client went away mid-write — defer Detach cleans up.
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		case <-timer.C:
			// Duration cap backstop (D-11 / T-08-03) — the SDK ctx cancel on
			// the bridge side is the real backstop, but the server enforces its
			// own bound regardless of bridge behavior.
			return
		case <-r.Context().Done():
			// Client/bridge closed the request — the cancellation path that
			// makes SC3 testable (defer Detach runs on this return).
			return
		}
	}
}

func (h *sessionHandlers) markStarted(kind session.Kind, taskID int64) {
	// Starting or resuming a board task begins work. The conditional UPDATE
	// preserves concurrent manual moves and leaves PR/global sessions alone.
	if kind == session.KindAgent && taskID != 0 {
		if _, err := h.db.Exec(`UPDATE tasks SET status = 'in_progress', snoozed_until = NULL, snoozed_from = NULL,
			position = (SELECT COALESCE(MIN(position), 2.0) - 1.0 FROM tasks AS target
				WHERE target.project_id = tasks.project_id AND target.status = 'in_progress' AND target.source = 'manual'),
			in_progress_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'),
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
			WHERE id = ? AND status = 'todo' AND source = 'manual'`, taskID); err != nil {
			slog.Error("moving started task to in progress", "task", taskID, "error", err)
		}
	}
}
