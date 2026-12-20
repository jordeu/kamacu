package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// Task is the JSON shape of a task row (RESEARCH.md Pattern 4). position is
// included so the client can sort, but the client never writes it — ordering
// is owned by the server via the move endpoint.
//
// Tasks started before a project's first commit use ProjectFolder directly.
// Git tasks instead have a worktree, a provisioning error, or neither after cleanup.
type Task struct {
	ContextSummary   *projectcontext.Decision `json:"context_summary,omitempty"`
	ContextError     *string                  `json:"context_error,omitempty"`
	WorkspaceAgentID *int64                   `json:"workspace_agent_id"`

	AgentID       *int64              `json:"agent_id"`
	Model         string              `json:"model"`
	PRLinks       []store.PRLink      `json:"pr_links,omitempty"`
	ObservedWork  []store.SessionWork `json:"observed_work,omitempty"`
	ID            int64               `json:"id"`
	ProjectID     int64               `json:"project_id"`
	Title         string              `json:"title"`
	Description   string              `json:"description"`
	Status        string              `json:"status"`
	SnoozedUntil  *string             `json:"snoozed_until"`
	SnoozedFrom   *string             `json:"snoozed_from"`
	Recurrent     bool                `json:"recurrent"`
	Position      float64             `json:"position"`
	CreatedAt     string              `json:"created_at"`
	UpdatedAt     string              `json:"updated_at"`
	DoneAt        *string             `json:"done_at"`
	Branch        *string             `json:"branch"`
	WorktreePath  *string             `json:"worktree_path"`
	ProjectFolder *string             `json:"project_folder,omitempty"`
	Adopted       bool                `json:"adopted"`
	WorktreeError *string             `json:"worktree_error"`
	// Issue provenance is a one-time snapshot; imported issues remain board tasks.
	IssueRepo   *string `json:"issue_repo"`
	IssueNumber *int64  `json:"issue_number"`
	IssueURL    *string `json:"issue_url"`
	// source discriminates a manual task ('manual') from a PR review
	// ('github_pr'); the board excludes github_pr rows (GHREV-04). pr_number
	// and pr_base_ref are NULL for manual tasks and carry the PR's number +
	// base branch name for a review (the frontend branches on source).
	Source    string  `json:"source"`
	PRNumber  *int64  `json:"pr_number"`
	PRBaseRef *string `json:"pr_base_ref"`
}

var validStatuses = map[string]bool{
	"todo":        true,
	"in_progress": true,
	"in_review":   true,
	"done":        true,
}

type taskHandlers struct {
	folders    *projectcontext.Folders
	db         *sql.DB
	wt         *worktree.Service
	mgr        *session.Manager
	tmuxClient tmux.Client
}

const taskColumns = `id, project_id, title, description, status, position, created_at, updated_at, done_at, branch, worktree_path, worktree_error, source, pr_number, pr_base_ref, issue_repo, issue_number, issue_url, recurrent, snoozed_until, snoozed_from, agent_id, model, workspace_agent_id, context_error, adopted_root IS NOT NULL, project_folder`

// Select the inherited agent in the INSERT so it reflects the configuration
// at creation time. Projects with a pinned agent retain their existing behavior.
const newTaskWorkspaceAgent = `(SELECT w.agent_id FROM projects p
 JOIN workspace_agent_defaults w ON w.workspace_id = p.workspace_id
 WHERE p.id = ? AND p.agent_id IS NULL)`

func scanTask(row interface{ Scan(...any) error }, extraColumns ...any) (Task, error) {
	var t Task
	destinations := []any{
		&t.ID, &t.ProjectID, &t.Title, &t.Description, &t.Status, &t.Position, &t.CreatedAt, &t.UpdatedAt, &t.DoneAt,
		&t.Branch, &t.WorktreePath, &t.WorktreeError, &t.Source, &t.PRNumber, &t.PRBaseRef,
		&t.IssueRepo, &t.IssueNumber, &t.IssueURL, &t.Recurrent, &t.SnoozedUntil, &t.SnoozedFrom,
		&t.AgentID, &t.Model, &t.WorkspaceAgentID, &t.ContextError, &t.Adopted, &t.ProjectFolder,
	}
	err := row.Scan(append(destinations, extraColumns...)...)
	return t, err
}

type taskProject struct {
	Path        string
	Managed     bool
	FromScratch bool
}

// A git init alone doesn't put any of the user's files in a worktree.
// Keep each task in its original directory once one has been assigned.
func provisionTaskDirectory(ctx context.Context, db *sql.DB, wt *worktree.Service, t *Task, p taskProject) {
	if p.FromScratch {
		ready, err := projectHasCommit(ctx, p.Path)
		if err == nil && !ready {
			_, err = db.ExecContext(context.WithoutCancel(ctx),
				`UPDATE tasks SET project_folder = ?, worktree_error = NULL
				 WHERE id = ? AND project_id = ? AND worktree_path IS NULL`, p.Path, t.ID, t.ProjectID)
			if err == nil {
				t.ProjectFolder = &p.Path
				return
			}
		}
		if err != nil {
			recordWorktreeError(db, t.ID, err)
			msg := err.Error()
			t.WorktreeError = &msg
			return
		}
	}
	branch, path, err := provisionWorktree(ctx, db, wt, t.ID, t.Title, p.Path, p.Managed)
	if err != nil {
		msg := err.Error()
		t.WorktreeError = &msg
	} else {
		t.Branch = &branch
		t.WorktreePath = &path
	}
}

// Keep provisioning failures available for Retry even if the request ended.
func recordWorktreeError(db *sql.DB, taskID int64, cause error) {
	if _, err := db.Exec(`UPDATE tasks SET worktree_error = ? WHERE id = ? AND working_dir IS NULL`, cause.Error(), taskID); err != nil {
		slog.Error("recording worktree error on task", "task", taskID, "error", err)
	}
}

// provisionWorktree creates the task's branch + worktree (GIT-01) and records
// the outcome on the tasks row. It NEVER returns an error to fail the HTTP
// request: git problems land in worktree_error (D-25) and the caller still
// responds normally. Git operations run under a 30s timeout; per Pitfall 9 no
// DB transaction spans them — only simple UPDATEs after they finish.
//
// On git success: UPDATE branch + worktree_path, clear worktree_error (the
// Retry path of POST /api/tasks/{id}/worktree reuses this helper and must
// erase a previously recorded failure). Submodule init is best-effort and
// never fails creation (RESEARCH §Submodule Handling).
// On git failure: UPDATE worktree_error only; returns the git error so the
// caller can populate the response without re-reading.
//
// managed (CKOUT-02/D-04) selects the base resolution: a managed checkout
// (the app cloned and owns the dir) resolves its base via ResolveBaseFresh —
// best-effort default-branch fetch, then origin/<default> — so new work
// starts from the freshest origin tip AND the task's diff tab (which uses the
// same resolution) shows exactly what a PR against the default branch will
// show. The managed path then ALSO fast-forwards the clone's LOCAL default
// branch to the fetched tip (FastForwardDefault, ff-only, best-effort), so
// consumers that still read the local branch (the cleanup panel's unpushed
// counts via ResolveBase) measure against the real tip instead of one frozen
// at clone time; a folder project (managed=false) keeps ResolveBase's D-24
// "no network, ever" guarantee untouched (Pitfall 5).
func provisionWorktree(ctx context.Context, db *sql.DB, wt *worktree.Service, taskID int64, title, repoPath string, managed bool) (branch, path string, provErr error) {
	slug := worktree.Slug(title)

	// fail routes settings/expansion errors through the SAME D-25 failure
	// path as git errors: worktree_error records it, the HTTP request still
	// succeeds.
	fail := func(err error) (string, string, error) {
		recordWorktreeError(db, taskID, err)
		return "", "", err
	}

	// Phase 6 (BRANCH-01, WT-01): branch name and base dir come from settings,
	// read from the DB at every creation (SET-03 — never cached). This is the
	// single choke point for BOTH creation paths (task create and the
	// POST /worktree Retry), so a template/base change applies to the very
	// next provisioning. The base is stored raw (may carry "~") and expanded
	// only at use (Pitfall 6); Create's MkdirAll makes a not-yet-existing base.
	tpl, err := settings.Get(db, settings.KeyBranchTemplate)
	if err != nil {
		return fail(err)
	}
	branch = settings.ExpandTemplate(tpl, slug, taskID, title)
	baseRaw, err := settings.Get(db, settings.KeyWorktreeBase)
	if err != nil {
		return fail(err)
	}
	baseDir, err := settings.ExpandHome(baseRaw)
	if err != nil {
		return fail(err)
	}
	path = worktree.PathUnder(baseDir, repoPath, slug, taskID)

	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Create-time defense (BRANCH-02 second half): an expanded name that
	// escaped save-time validation (e.g. a hand-edited settings row) must
	// never reach `git worktree add` — it lands in worktree_error below,
	// never a crashed create.
	err = settings.CheckRefFormat(wctx, branch)
	if err == nil {
		err = wt.EnsureInitialCommit(wctx, repoPath)
	}
	if err == nil {
		var base string
		if managed {
			// CKOUT-02/D-04: start new work from the freshest default branch.
			// ResolveBaseFresh carries the SECOND deliberate, scoped exception
			// to worktree's never-fetch invariant (the first is PR-head/base
			// fetch in CheckoutPR/FetchRef): a managed checkout's whole point
			// is that Kamacu owns the dir and keeps it current. The fetch
			// inside is best-effort (D-05) — a failure is discarded and the
			// local ResolveBase chain answers, so task creation NEVER blocks
			// on the network. Folder projects never reach this call and keep
			// D-24 byte-for-byte.
			base, err = wt.ResolveBaseFresh(wctx, repoPath)
			if err == nil {
				// The branch base above comes from origin/<default>, but the
				// clone's LOCAL default branch is still frozen at clone time
				// (nothing else ever updates it) — local-reading consumers
				// (the cleanup panel's unpushed counts via ResolveBase) would
				// measure against that stale tip. Advance it to the
				// just-fetched origin tip: ff-only inside, best-effort here
				// (D-05) — a warn, never a block, never a worktree_error.
				if defaultBranch, derr := wt.DefaultBranch(wctx, repoPath); derr == nil {
					if fferr := wt.FastForwardDefault(wctx, repoPath, defaultBranch); fferr != nil {
						slog.Warn("default-branch fast-forward failed; local branch stays at its current tip",
							"repo", repoPath, "branch", defaultBranch, "error", fferr)
					}
				}
			}
		} else {
			base, err = wt.ResolveBase(wctx, repoPath)
		}
		if err == nil {
			err = wt.Create(wctx, repoPath, branch, path, base)
		}
	}
	if err == nil {
		if subErr := wt.EnsureSubmodules(wctx, path); subErr != nil {
			slog.Warn("submodule init failed; worktree still usable", "path", path, "error", subErr)
		}
		// Once Git has created the checkout, a disconnected HTTP client must
		// not leave a registered worktree without its task link.
		if _, dbErr := db.ExecContext(context.WithoutCancel(ctx),
			`UPDATE tasks SET branch = ?, worktree_path = ?, worktree_error = NULL WHERE id = ? AND adopted_root IS NULL`,
			branch, path, taskID); dbErr != nil {
			slog.Error("recording worktree on task", "task", taskID, "error", dbErr)
		}
		return branch, path, nil
	}
	return fail(err)
}

// listByProject handles GET /api/projects/{id}/tasks — the board fetch.
func (h *taskHandlers) listByProject(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathID(w, r)
	if !ok {
		return
	}
	var exists int
	if err := h.db.QueryRow(`SELECT 1 FROM projects WHERE id = ?`, pid).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.listTasks(w, r, &pid)
}

// list handles GET /api/tasks across projects.
func (h *taskHandlers) list(w http.ResponseWriter, r *http.Request) {
	h.listTasks(w, r, nil)
}

type compactTask struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"project_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
}

func (h *taskHandlers) listTasks(w http.ResponseWriter, r *http.Request, projectID *int64) {
	params := r.URL.Query()
	compact := false
	if params.Has("compact") {
		var err error
		compact, err = strconv.ParseBool(params.Get("compact"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid compact")
			return
		}
	}
	limit, offset, ok := pageBounds(w, params)
	if !ok {
		return
	}

	// Unicode case folding handles variants such as Greek σ and ς. Quote
	// the search text so punctuation always matches literally.
	var match *regexp.Regexp
	if text := params.Get("query"); text != "" {
		var err error
		match, err = regexp.Compile("(?i)" + regexp.QuoteMeta(text))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid query")
			return
		}
	}
	columns := taskColumns
	if compact {
		columns = "id, project_id, title, status, ''"
		if match != nil {
			columns = "id, project_id, title, status, description"
		}
	}
	query := `SELECT ` + columns + ` FROM tasks WHERE source = 'manual'`
	var args []any
	if projectID != nil {
		query += " AND project_id = ?"
		args = append(args, *projectID)
	} else if raw := params.Get("workspace_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid workspace_id")
			return
		}
		query += ` AND project_id IN (SELECT id FROM projects WHERE workspace_id = ?)`
		args = append(args, id)
	}
	if statuses := params["status"]; len(statuses) > 0 {
		placeholders := make([]string, 0, len(statuses))
		for _, status := range statuses {
			if !validStatuses[status] {
				writeError(w, http.StatusBadRequest, "invalid status")
				return
			}
			placeholders = append(placeholders, "?")
			args = append(args, status)
		}
		query += ` AND status IN (` + strings.Join(placeholders, ",") + `)`
	}
	rows, err := h.db.QueryContext(r.Context(), query+` ORDER BY status, position, id`, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	tasks := []Task{}
	summaries := []compactTask{}
	for rows.Next() {
		var t Task
		if compact {
			err = rows.Scan(&t.ID, &t.ProjectID, &t.Title, &t.Status, &t.Description)
		} else {
			t, err = scanTask(rows)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if match != nil && !match.MatchString(t.Title) && !match.MatchString(t.Description) {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		if compact {
			summaries = append(summaries, compactTask{t.ID, t.ProjectID, t.Title, t.Status})
		} else {
			tasks = append(tasks, t)
		}
		if limit > 0 && len(tasks)+len(summaries) == limit {
			break
		}
	}
	if err := rows.Close(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if compact {
		writeJSON(w, http.StatusOK, summaries)
		return
	}
	if err := h.attachPRLinks(r.Context(), tasks); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

// attachPRLinks shares the list request's polling cycle without per-card queries.
func (h *taskHandlers) attachPRLinks(ctx context.Context, tasks []Task) error {
	ids := make([]int64, len(tasks))
	indexes := make(map[int64]int, len(tasks))
	for i, task := range tasks {
		ids[i] = task.ID
		indexes[task.ID] = i
	}
	links, err := store.PRLinksForTasks(ctx, h.db, ids)
	if err != nil {
		return err
	}
	for _, link := range links {
		i := indexes[link.TaskID]
		tasks[i].PRLinks = append(tasks[i].PRLinks, link)
	}
	return nil
}

// create handles POST /api/projects/{id}/tasks. Status is ALWAYS "todo" on
// create (D-08/D-09); position lands at the top of the To Do column.
func (h *taskHandlers) create(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		DynamicContext  json.RawMessage `json:"dynamic_context"`
		ContextRevision json.RawMessage `json:"context_revision"`
		Context         json.RawMessage `json:"context"`
		AgentID         *int64          `json:"agent_id"`
		Model           string          `json:"model"`
		Title           string          `json:"title"`
		Description     string          `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	choice := projectcontext.Choice{Route: contextClient(r)}
	if req.DynamicContext != nil {
		if err := json.Unmarshal(req.DynamicContext, &choice.Dynamic); err != nil || choice.Dynamic == nil {
			writeError(w, 400, "dynamic_context must be an array of catalog IDs")
			return
		}
	}
	if req.ContextRevision != nil {
		if err := json.Unmarshal(req.ContextRevision, &choice.Revision); err != nil || choice.Revision == "" {
			writeError(w, 400, "context_revision must be a nonempty string")
			return
		}
	}
	if req.Context != nil {
		if err := json.Unmarshal(req.Context, &choice.Legacy); err != nil || choice.Legacy == nil {
			writeError(w, http.StatusBadRequest, "context must be an array of catalog IDs")
			return
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	var project taskProject
	if err := h.db.QueryRow(`SELECT repo_path, managed, from_scratch FROM projects WHERE id = ?`, pid).Scan(&project.Path, &project.Managed, &project.FromScratch); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	agentID, model, err := resolveNewTaskAgent(h.db, pid, req.AgentID, req.Model)
	if err != nil {
		var validationError taskAgentValidationError
		if errors.As(err, &validationError) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	t, err := h.insertTask(r.Context(), pid, choice,
		`INSERT INTO tasks (project_id, title, description, agent_id, model, workspace_agent_id, status, position)
		 VALUES (?, ?, ?, ?, ?, `+newTaskWorkspaceAgent+`, 'todo',
		   (SELECT COALESCE(MIN(position), 2.0) - 1.0 FROM tasks WHERE project_id = ? AND status = 'todo' AND source = 'manual'))
		 RETURNING `+taskColumns, pid, title, req.Description, agentID, model, pid, pid)
	if err != nil {
		contextError(w, err)
		return
	}
	// GIT-01: provision synchronously (30s cap). ALWAYS 201 with the task —
	// git problems never block idea capture; failures land in worktree_error
	// for the task view's Retry affordance (D-25).
	if h.mgr != nil {
		unlock := h.mgr.LockTaskLifecycle(t.ID)
		defer unlock()
	}
	provisionTaskDirectory(r.Context(), h.db, h.wt, &t, project)
	writeJSON(w, http.StatusCreated, t)
}

// get handles GET /api/tasks/{id} — deep-link fetch for the task view.
func (h *taskHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	t, err := scanTask(h.db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	t.PRLinks, err = store.PRLinks(r.Context(), h.db, t.ID, "", 0)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	t.ObservedWork, err = store.WorkForTask(r.Context(), h.db, t.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// update handles PATCH /api/tasks/{id}. Agent changes share the spawn lifecycle
// lock so a concurrent start cannot launch with configuration being replaced.
// Status and position changes go through /move exclusively.
func (h *taskHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title           *string         `json:"title"`
		Description     *string         `json:"description"`
		Recurrent       *bool           `json:"recurrent"`
		AgentID         json.RawMessage `json:"agent_id"`
		Model           *string         `json:"model"`
		ExpectedAgentID json.RawMessage `json:"expected_agent_id"`
		ExpectedModel   *string         `json:"expected_model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	sets := []string{}
	args := []any{}
	var db rowQueryer = h.db
	var tx *sql.Tx
	if len(req.AgentID) > 0 || req.Model != nil {
		if h.mgr != nil {
			unlock := h.mgr.LockTaskLifecycle(id)
			defer unlock()
		}
		// Keep the project and workspace defaults stable through validation
		// and the write, including when clearing a pin restores a default.
		var err error
		tx, err = h.db.BeginTx(r.Context(), nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer tx.Rollback()
		db = tx
		current, err := scanTask(db.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Compare only agent settings, so concurrent description/title edits
		// do not invalidate a configuration draft. This check shares the spawn
		// lifecycle lock with the read and write, preventing lost settings edits.
		if len(req.ExpectedAgentID) > 0 {
			var expected *int64
			if err := json.Unmarshal(req.ExpectedAgentID, &expected); err != nil {
				writeError(w, http.StatusBadRequest, "expected_agent_id must be an integer or null")
				return
			}
			if !sameAgentOverride(expected, current.AgentID) {
				writeError(w, http.StatusConflict, "agent settings changed; reload the saved settings before trying again")
				return
			}
		}
		if req.ExpectedModel != nil && *req.ExpectedModel != current.Model {
			writeError(w, http.StatusConflict, "agent settings changed; reload the saved settings before trying again")
			return
		}
		agentID, model, changed, err := resolveTaskAgentUpdate(db, current, req.AgentID, req.Model)
		if err != nil {
			var invalid taskAgentValidationError
			if errors.As(err, &invalid) {
				writeError(w, http.StatusBadRequest, err.Error())
			} else {
				writeError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		if changed && h.mgr != nil {
			for _, info := range h.mgr.ListByTask(id) {
				if info.Kind == session.KindAgent && info.Status == session.StatusRunning {
					writeError(w, http.StatusConflict, "stop the running agent before changing its agent or model")
					return
				}
			}
		}
		sets = append(sets, "agent_id = ?", "model = ?")
		args = append(args, agentID, model)
		if agentID == nil && current.WorkspaceAgentID == nil {
			// A deleted fallback may have left a pinned task without a
			// snapshot. Capture the current workspace default on unpin.
			sets = append(sets, "workspace_agent_id = "+newTaskWorkspaceAgent)
			args = append(args, current.ProjectID)
		}
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeError(w, http.StatusBadRequest, "title is required")
			return
		}
		sets = append(sets, "title = ?")
		args = append(args, title)
	}
	if req.Description != nil {
		// clearing the description (empty string) is legal
		sets = append(sets, "description = ?")
		args = append(args, *req.Description)
	}
	if req.Recurrent != nil {
		var source string
		if err := db.QueryRow(`SELECT source FROM tasks WHERE id = ?`, id).Scan(&source); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "task not found")
			} else {
				writeError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		if source != "manual" {
			writeError(w, http.StatusConflict, "PR reviews cannot be recurrent")
			return
		}
		sets = append(sets, "recurrent = ?")
		args = append(args, *req.Recurrent)
	}
	if len(sets) == 0 {
		// nothing to change — return the current row
		h.get(w, r)
		return
	}
	sets = append(sets, "updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')")
	args = append(args, id)
	t, err := scanTask(db.QueryRow(
		`UPDATE tasks SET `+strings.Join(sets, ", ")+` WHERE id = ? RETURNING `+taskColumns, args...))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, t)
}

// move handles POST /api/tasks/{id}/move. The client only sends intent
// ({status, after_id, expected_status?}); the server checks the expectation and
// computes the fractional position inside a single write transaction
// (RESEARCH.md Pattern 6), renormalizing when float midpoints are exhausted.
func (h *taskHandlers) move(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Status         string  `json:"status"`
		AfterID        *int64  `json:"after_id"`
		ExpectedStatus *string `json:"expected_status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// Serialize reopening a Done task with session expiry and worktree
	// removal. Acquire before the transaction, like agent launches.
	if h.mgr != nil {
		unlock := h.mgr.LockTaskLifecycle(id)
		defer unlock()
	}
	ctx := r.Context()
	tx, err := h.db.BeginTx(ctx, nil) // DSN _txlock=immediate → write lock up front
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer tx.Rollback()

	// 1. Load the moving task; validate target status.
	// GHREV-04 guard (defense-in-depth, D-13): a PR review (source != 'manual')
	// can never receive a board position. Reject it with 409 BEFORE any
	// position math, even though the position queries already filter PR rows.
	var projectID int64
	var source string
	var currentStatus string
	if err := tx.QueryRowContext(ctx, `SELECT project_id, source, status FROM tasks WHERE id = ?`, id).Scan(&projectID, &source, &currentStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if source != "manual" {
		writeError(w, http.StatusConflict, "PR reviews are not board tasks")
		return
	}
	if !validStatuses[req.Status] {
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}
	// Check the caller's snapshot under the same write lock as the move. A
	// preceding GET alone cannot prevent a concurrent change during Undo.
	if req.ExpectedStatus != nil {
		if !validStatuses[*req.ExpectedStatus] {
			writeError(w, http.StatusBadRequest, "invalid expected status")
			return
		}
		if *req.ExpectedStatus != currentStatus {
			writeError(w, http.StatusConflict, "This task has changed since your move. Refresh to see its current status.")
			return
		}
	}

	var pos float64
	if req.AfterID == nil {
		// 2. Drop at top of the target column. Exclude the moving task so
		// re-dropping at the top of its own column works.
		err = tx.QueryRowContext(ctx,
			`SELECT COALESCE(MIN(position), 2.0) - 1.0 FROM tasks
			 WHERE project_id = ? AND status = ? AND id != ? AND source = 'manual'`,
			projectID, req.Status, id).Scan(&pos)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else {
		// 3. Drop after a specific task: it must exist, be in the same
		// project, already have the target status, and not be the mover.
		afterPos, ok, err := h.afterPosition(ctx, tx, *req.AfterID, id, projectID, req.Status)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid after_id")
			return
		}
		next, err := h.nextPosition(ctx, tx, projectID, req.Status, afterPos, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		// 4. Renormalization guard: float64 midpoint exhaustion.
		if next != nil && *next-afterPos < 1e-9 {
			if err := renumberColumn(ctx, tx, projectID, req.Status); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			afterPos, ok, err = h.afterPosition(ctx, tx, *req.AfterID, id, projectID, req.Status)
			if err != nil || !ok {
				writeError(w, http.StatusInternalServerError, "renormalization lost after task")
				return
			}
			next, err = h.nextPosition(ctx, tx, projectID, req.Status, afterPos, id)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		if next == nil {
			pos = afterPos + 1.0
		} else {
			pos = (afterPos + *next) / 2
		}
	}

	t, afterCommit, err := h.persistTaskMove(ctx, tx, id, req.Status, pos)
	if err != nil {
		contextError(w, err)
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if afterCommit != nil {
		afterCommit()
	}
	writeJSON(w, http.StatusOK, t)
}

// afterPosition returns the position of the after-task if it is a valid
// anchor for the move (same project, already in the target column, not the
// moving task itself). ok=false means the anchor is invalid → 400.
func (h *taskHandlers) afterPosition(ctx context.Context, tx *sql.Tx, afterID, movingID, projectID int64, status string) (float64, bool, error) {
	if afterID == movingID {
		return 0, false, nil
	}
	var afterProject int64
	var afterStatus string
	var afterPos float64
	err := tx.QueryRowContext(ctx,
		`SELECT project_id, status, position FROM tasks WHERE id = ?`, afterID).
		Scan(&afterProject, &afterStatus, &afterPos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if afterProject != projectID || afterStatus != status {
		return 0, false, nil
	}
	return afterPos, true, nil
}

// nextPosition returns the smallest position strictly greater than afterPos
// in the target column, excluding the moving task; nil if dropping at bottom.
func (h *taskHandlers) nextPosition(ctx context.Context, tx *sql.Tx, projectID int64, status string, afterPos float64, movingID int64) (*float64, error) {
	var next sql.NullFloat64
	err := tx.QueryRowContext(ctx,
		`SELECT MIN(position) FROM tasks
		 WHERE project_id = ? AND status = ? AND position > ? AND id != ? AND source = 'manual'`,
		projectID, status, afterPos, movingID).Scan(&next)
	if err != nil {
		return nil, err
	}
	if !next.Valid {
		return nil, nil
	}
	v := next.Float64
	return &v, nil
}

// renumberColumn resets the positions of a whole column to 1.0, 2.0, 3.0...
// preserving the current order. Runs inside the caller's transaction.
func renumberColumn(ctx context.Context, tx *sql.Tx, projectID int64, status string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM tasks WHERE project_id = ? AND status = ? AND source = 'manual' ORDER BY position, id`,
		projectID, status)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE tasks SET position = ? WHERE id = ?`, float64(i+1), id); err != nil {
			return err
		}
	}
	return nil
}

// delete handles DELETE /api/tasks/{id} — hard delete (D-11). The task's
// running sessions (agent AND bash — D-42's one consistent rule) are stopped
// BEFORE the row delete, mirroring the worktree cleanup gate's blocking
// posture: a deleted task must never leave a headless claude holding its
// worktree (research gap #1 / Pitfall 4). StopAllForTask blocks up to the 5s
// SIGTERM grace — accepted single-user latency, same as DELETE /worktree.
func (h *taskHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	unlock := h.mgr.LockTaskLifecycle(id)
	defer unlock()
	hasVM, vmErr := hasTaskVM(r.Context(), h.db, id)
	if vmErr != nil {
		writeError(w, 500, "could not check task VM storage")
		return
	}
	if hasVM {
		writeError(w, 409, "review the VM draft and discard its disk before deleting the task")
		return
	}
	// Use the same cross-server lock as task creation and archive cleanup.
	if h.folders != nil {
		unlockContext, err := h.folders.LockArchive()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer unlockContext()
	}
	h.mgr.StopAllForTask(id)
	// Kill the task's live tmux sessions BEFORE deleting its rows (D-93).
	// StopAllForTask only reaches in-memory sessions; a detached tmux survivor
	// (no in-memory session) would otherwise be orphaned cwd'd inside the
	// worktree. Order is load-bearing: kill -> delete tmux_sessions rows ->
	// delete task row. tmux_sessions has NO ON DELETE CASCADE (migration 00005)
	// and SQLite FKs default off, so the rows are removed explicitly — kill is
	// the correct action (do not add cascade). KillSession is idempotent; a
	// tmux failure is warn-only and never blocks the delete (Pitfall 5).
	ctx := r.Context()
	stopped := true
	if names, err := store.TaskTmuxNames(ctx, h.db, id); err == nil {
		for _, name := range names {
			if err := h.tmuxClient.KillSession(ctx, name); err != nil {
				stopped = false
				slog.Warn("killing tmux session before task delete", "task", id, "name", name, "error", err)
			}
		}
	} else {
		stopped = false
		slog.Warn("listing tmux_sessions for task delete", "task", id, "error", err)
	}
	// While the task still proves ownership, reclaim clean linked checkouts.
	// Leave protected work for review in Settings without blocking deletion.
	if stopped {
		h.cleanupDeletedTask(ctx, id)
	}
	if _, err := h.db.ExecContext(ctx, `DELETE FROM tmux_sessions WHERE task_id = ?`, id); err != nil {
		slog.Warn("deleting tmux_sessions rows on task delete", "task", id, "error", err)
	}
	res, err := h.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *taskHandlers) cleanupDeletedTask(ctx context.Context, id int64) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var repo, path string
	err := h.db.QueryRowContext(ctx, `SELECT p.repo_path, t.worktree_path FROM tasks t
		JOIN projects p ON p.id=t.project_id
		WHERE t.id=? AND t.worktree_path IS NOT NULL AND t.adopted_root IS NULL`, id).Scan(&repo, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err == nil {
		var reason string
		_, reason, err = CleanupIdleTaskWorktree(ctx, h.db, h.wt, h.mgr, h.tmuxClient, id, repo, path)
		if reason != "" {
			slog.Info("keeping worktree after task deletion", "task", id, "reason", reason)
		}
	}
	if err != nil {
		slog.Warn("cleaning worktree before task deletion", "task", id, "error", err)
	}
}

// persistTaskMove is shared by board moves and atomic inbox completion actions.
func (h *taskHandlers) persistTaskMove(ctx context.Context, tx *sql.Tx, id int64, status string, pos float64) (Task, func(), error) {
	var projectID int64
	var previousStatus string
	var recurrent, spawned bool
	var template sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT project_id,status,recurrent,recurrence_spawned,context_template FROM tasks WHERE id=?`, id).Scan(&projectID, &previousStatus, &recurrent, &spawned, &template); err != nil {
		return Task{}, nil, err
	}
	// 5. Persist and return the updated task. Stamp the entered status's *_at
	// column (D-90, last-entry-wins): entering Done sets done_at — the reaper's
	// clock (REAP-01) — while the other three are banked for future stats.
	// statusAtCol comes from a fixed map keyed by the ALREADY-validated
	// status (never raw user input), so concatenating it into the SQL is
	// safe. Leaving a status never clears its column; the reaper relies on the
	// status='done' gate, not done_at, to cancel reaping.
	statusAtCol := map[string]string{
		"todo":        "todo_at",
		"in_progress": "in_progress_at",
		"in_review":   "in_review_at",
		"done":        "done_at",
	}[status]
	t, err := scanTask(tx.QueryRowContext(ctx,
		`UPDATE tasks SET snoozed_until = CASE WHEN ? = 'todo' THEN snoozed_until ELSE NULL END,
           snoozed_from = CASE WHEN ? = 'todo' THEN snoozed_from ELSE NULL END,
           status = ?, position = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'),
		   `+statusAtCol+` = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		 WHERE id = ? RETURNING `+taskColumns, status, status, status, pos, id))
	if err != nil {
		return Task{}, nil, err
	}
	var successor Task
	var project taskProject
	if status == "done" && previousStatus != "done" && recurrent && !spawned {
		// NULL tells prepareContext to resolve current defaults after commit.
		// Copy explicit sources verbatim so missing skills yield warnings, not errors.
		// The successor gets a new checkout. An adopted conversation must
		// stay with its original folder, including its absolute paths.
		successor, err = scanTask(tx.QueryRowContext(ctx, `
			INSERT INTO tasks (project_id, title, description, position, recurrent, workspace_agent_id,
			                   context_uses_defaults, context_selection, context_key, context_error,
			                   claude_session_id, opencode_session_id, codex_session_id)
			SELECT project_id, title, description,
			       (SELECT COALESCE(MIN(position), 2.0) - 1.0 FROM tasks
			        WHERE project_id = ? AND status = 'todo' AND source = 'manual'),
			       1, `+newTaskWorkspaceAgent+`, context_uses_defaults,
			       CASE WHEN NOT context_uses_defaults THEN context_selection END,
			       CASE WHEN NOT context_uses_defaults THEN lower(hex(randomblob(16))) END,
			       CASE WHEN context_selection IS NOT NULL THEN 'Context provisioning pending' END,
			       CASE WHEN adopted_root IS NULL THEN claude_session_id END,
			       CASE WHEN adopted_root IS NULL THEN opencode_session_id END,
			       CASE WHEN adopted_root IS NULL THEN codex_session_id END
			FROM tasks WHERE id = ? RETURNING `+taskColumns, projectID, projectID, id))
		if err != nil {
			return Task{}, nil, err
		}
		// Dynamic series resolve the current policy and the exact saved
		// additions before committing either side of the move.
		if template.Valid {
			if h.folders == nil {
				return Task{}, nil, fmt.Errorf("%w: context folders unavailable", projectcontext.ErrPolicy)
			}
			if err := h.folders.SaveSuccessor(ctx, tx, successor.ID, projectID, template.String); err != nil {
				return Task{}, nil, err
			}
		}
		// Date only the completed instance, after copying its original title.
		completedAt, err := time.Parse(time.RFC3339Nano, t.UpdatedAt)
		if err != nil {
			return Task{}, nil, err
		}
		t.Title += " - " + completedAt.Format("Jan 2")
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET title = ?, recurrence_spawned = 1 WHERE id = ?`, t.Title, id); err != nil {
			return Task{}, nil, err
		}
		if err = tx.QueryRowContext(ctx, `SELECT repo_path, managed, from_scratch FROM projects WHERE id = ?`, projectID).Scan(&project.Path, &project.Managed, &project.FromScratch); err != nil {
			return Task{}, nil, err
		}
	}
	var afterCommit func()
	if successor.ID != 0 {
		afterCommit = func() {
			h.prepareContext(ctx, &successor)
			provisionTaskDirectory(ctx, h.db, h.wt, &successor, project)
		}
	}
	return t, afterCommit, nil
}
