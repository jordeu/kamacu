package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"kamacu/internal/session"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// WorktreeRoutes registers the per-task worktree lifecycle endpoints. The
// DELETE gates (D-32 sessions, D-33 dirt) are enforced HERE, at request time:
// git itself happily removes a worktree with live processes cwd'd inside
// (Pitfall 4, verified) and the client dialog's snapshot can be stale
// (Pitfall 8), so the server is the only real safety net.
//
// tmuxClient is the dedicated-socket tmux surface (D-92/D-93): the cleanup
// dialog count folds in live DETACHED tmux sessions and remove kills them
// before wt.Remove — git happily deletes a tree with a tmux server still
// cwd'd inside (the orphan-shell hole).
func WorktreeRoutes(mux *http.ServeMux, db *sql.DB, wt *worktree.Service, mgr *session.Manager, tmuxClient tmux.Client) {
	h := &worktreeHandlers{db: db, wt: wt, mgr: mgr, tmuxClient: tmuxClient}
	mux.HandleFunc("POST /api/tasks/{id}/worktree", h.create)
	mux.HandleFunc("GET /api/tasks/{id}/worktree", h.get)
	mux.HandleFunc("DELETE /api/tasks/{id}/worktree", h.remove)
}

type worktreeHandlers struct {
	db         *sql.DB
	wt         *worktree.Service
	mgr        *session.Manager
	tmuxClient tmux.Client
}

// loadTaskRepo fetches a task plus its project's repo_path and managed marker in
// one query. The FK guarantees the project row exists, so the scalar subqueries
// never NULL. managed (CKOUT-02) threads through to provisionWorktree so a
// managed checkout's Retry/PR-review worktree fetches the latest default branch
// first; folder projects (managed=false) skip the fetch (D-24).
func (h *worktreeHandlers) loadTaskRepo(id int64) (Task, string, bool, error) {
	var repo string
	var managedInt int
	t, err := scanTask(h.db.QueryRow(
		`SELECT `+taskColumns+`,
		   (SELECT repo_path FROM projects WHERE projects.id = tasks.project_id),
		   (SELECT managed FROM projects WHERE projects.id = tasks.project_id)
		 FROM tasks WHERE id = ?`, id), &repo, &managedInt)
	return t, repo, managedInt != 0, err
}

// create handles POST /api/tasks/{id}/worktree — the Retry (worktree_error
// set, D-25) and lazy-create (both NULL, D-26) paths. Idempotent: a task that
// already has a worktree gets 200 with the task as-is. Always 200 with the
// re-read task on a provisioning attempt — the client inspects worktree_error
// for the failed-state copy.
func (h *worktreeHandlers) create(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	unlock := h.mgr.LockTaskLifecycle(id)
	defer unlock()
	t, repo, managed, err := h.loadTaskRepo(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t.WorktreePath != nil {
		writeJSON(w, http.StatusOK, t) // already has one — idempotent
		return
	}
	// Slug recomputed from the CURRENT title; a kept branch from a previous
	// cleanup is reused inside Create (plan 03-01's reuse path). managed gates
	// the best-effort default-branch fetch (CKOUT-02) for the Retry path too —
	// the single provisionWorktree choke point covers every worktree-creation surface.
	_, _, _ = provisionWorktree(r.Context(), h.db, h.wt, t.ID, t.Title, repo, managed)
	t2, err := scanTask(h.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, t2)
}

// get handles GET /api/tasks/{id}/worktree — FRESH dialog state, computed at
// request time, never from cache (Pitfall 8): current dirty count and running
// session count alongside branch/path.
func (h *worktreeHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	t, repo, _, err := h.loadTaskRepo(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t.WorktreePath == nil {
		writeError(w, http.StatusNotFound, "task has no worktree")
		return
	}
	path := *t.WorktreePath
	dirty := 0
	// A manually deleted dir is "clean": Remove self-heals the bookkeeping
	// (verified on git 2.43), so a missing tree must never block cleanup.
	if _, statErr := os.Stat(path); statErr == nil {
		dirty, err = h.wt.DirtyCount(r.Context(), path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	branch := ""
	if entry, err := h.wt.LinkedEntry(r.Context(), repo, path); err == nil {
		branch = strings.TrimPrefix(entry.Branch, "refs/heads/")
	}
	count, sessionErr := cleanupSessionCount(r.Context(), h.db, h.mgr, h.tmuxClient, id)
	writeJSON(w, http.StatusOK, map[string]any{
		"branch":               branch,
		"path":                 path,
		"dirty_files":          dirty,
		"running_sessions":     count,
		"sessions_unavailable": sessionErr != nil,
	})
}

// remove handles DELETE /api/tasks/{id}/worktree. Both gates are re-checked
// AT DELETE TIME — never trusting the dialog's snapshot (Pitfall 8). The
// ordering is load-bearing: StopAllForTask blocks through the SIGTERM grace
// BEFORE Remove runs, because git gives running sessions no protection at all
// (Pitfall 4). The branch always survives (D-34).
func (h *worktreeHandlers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		StopSessions bool `json:"stop_sessions"`
		Force        bool `json:"force"`
	}
	// Empty body = both false (the clean variant sends no flags).
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	unlock := h.mgr.LockTaskLifecycle(id)
	defer unlock()
	t, repo, _, err := h.loadTaskRepo(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t.WorktreePath == nil {
		writeError(w, http.StatusNotFound, "task has no worktree")
		return
	}
	path := *t.WorktreePath

	removed, reason, err := CleanupWorktreeGated(
		r.Context(), h.db, h.wt, h.mgr, h.tmuxClient,
		id, repo, path, req.StopSessions, req.Force)
	if err != nil {
		// Dialog shows: "Couldn't remove the worktree: {git error}".
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		// The two gate reasons map to the SAME 409 strings as before:
		// "sessions running" (D-32) / "worktree has uncommitted changes" (D-33).
		writeError(w, http.StatusConflict, reason)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
