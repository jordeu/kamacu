package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"kamacu/internal/projectcontext"
	"kamacu/internal/recent"
	"kamacu/internal/session"
)

type selectedSession struct {
	recent.Key
	// Optional preconditions from review. These are never used as paths or
	// commands. The server discovers the authoritative checkout again.
	ExpectedCWD    string  `json:"expected_cwd,omitempty"`
	ExpectedBranch *string `json:"expected_branch,omitempty"`
}

type importRequest struct {
	Sessions      []selectedSession `json:"sessions"`
	WorkspaceID   int64             `json:"workspace_id,omitempty"`
	WorkspaceName string            `json:"workspace_name,omitempty"`
	TaskID        *int64            `json:"task_id,omitempty"`
	DefaultEngine string            `json:"default_engine,omitempty"`
	CompleteSetup bool              `json:"complete_setup,omitempty"`
}

type importedSession struct {
	recent.Key
	sessionOwner
	Existing         bool   `json:"existing"`
	PreviousWorktree string `json:"previous_worktree,omitempty"`
}

type importResult struct {
	WorkspaceID     int64             `json:"workspace_id"`
	ProjectsCreated int               `json:"projects_created"`
	Tasks           []importedSession `json:"tasks"`
}

type importConflict string

func (e importConflict) Error() string { return string(e) }

func (h *taskHandlers) importSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req importRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid import request")
		return
	}
	req.WorkspaceName = strings.TrimSpace(req.WorkspaceName)
	if req.WorkspaceID < 0 || req.WorkspaceID != 0 && req.WorkspaceName != "" {
		writeError(w, 400, "choose one workspace")
		return
	}
	if req.TaskID != nil && (*req.TaskID <= 0 || len(req.Sessions) != 1 || req.WorkspaceName != "" || req.WorkspaceID != 0) {
		writeError(w, 400, "attach one session to a positive task_id without specifying a workspace")
		return
	}
	if len(req.Sessions) == 0 && !req.CompleteSetup {
		writeError(w, 400, "select at least one session")
		return
	}
	selected := map[recent.Key]bool{}
	for _, s := range req.Sessions {
		if !s.Valid() {
			writeError(w, 400, "invalid engine or session ID")
			return
		}
		selected[s.Key] = true
	}
	ctx := r.Context()
	items := map[recent.Key]proposedSession{}
	cache := checkoutCache{}
	if len(selected) > 0 {
		scan, err := recent.Scan(ctx, time.Time{}, selected)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		for _, s := range scan.Sessions {
			items[s.Key] = cache.session(ctx, s)
		}
		// Resolve existing folder projects before acquiring the write lock.
		if _, err := importProjects(ctx, h.db, cache, req.TaskID); err != nil {
			writeError(w, 500, err.Error())
			return
		}
	}
	result, err := h.applyImport(ctx, req, items, cache)
	var conflict importConflict
	switch {
	case errors.As(err, &conflict):
		writeError(w, 409, err.Error())
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, 404, "workspace, task or built-in agent not found")
	case err != nil:
		writeError(w, 500, err.Error())
	default:
		if req.TaskID == nil && h.folders != nil {
			for _, t := range result.Tasks {
				if !t.Existing {
					h.prepareContext(ctx, &Task{ID: t.TaskID})
				}
			}
		}
		writeJSON(w, 200, result)
	}
}

// Recheck project and conversation identity inside the immediate transaction.
// A racing retry sees the winner's rows. No CLI, clone or worktree creation
// runs during import. A stale selection rolls back the entire batch.
func (h *taskHandlers) applyImport(ctx context.Context, req importRequest, items map[recent.Key]proposedSession, cache checkoutCache) (importResult, error) {
	out := importResult{Tasks: []importedSession{}}
	if req.TaskID != nil && h.mgr != nil {
		unlock := h.mgr.LockTaskLifecycle(*req.TaskID)
		defer unlock()
	}
	if h.folders != nil {
		release, err := h.folders.LockArchive()
		if err != nil {
			return out, err
		}
		defer release()
	}
	if h.wt != nil {
		unlock := h.wt.LockOwnership()
		defer unlock()
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if req.DefaultEngine != "" {
		a, err := scanAgent(tx.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE engine=? AND is_system=1`, req.DefaultEngine))
		if err != nil {
			return out, err
		}
		probe := agentCRUDHandlers{db: h.db, mgr: h.mgr}
		if ok := probe.commandAvailable(a); ok == nil || !*ok {
			return out, importConflict("choose an installed default agent")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET is_default=(id=?),updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE is_default=1 OR id=?`, a.ID, a.ID); err != nil {
			return out, err
		}
	}
	if len(req.Sessions) > 0 {
		if err := h.saveImportedTasks(ctx, tx, req, items, cache, &out); err != nil {
			return out, err
		}
		// If all selected repositories already have projects, reuse their
		// workspaces without creating an empty one on a replay.
		if out.WorkspaceID == 0 {
			out.WorkspaceID = out.Tasks[0].WorkspaceID
		}
	} else {
		out.WorkspaceID, err = h.importWorkspace(ctx, tx, req)
		if err != nil {
			return out, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO settings(key,value) VALUES ('setup_complete','1')"); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (h *taskHandlers) importWorkspace(ctx context.Context, tx *sql.Tx, req importRequest) (int64, error) {
	var id int64
	var err error
	switch {
	case req.WorkspaceName != "":
		// Replaying a successful confirmation must also reuse its workspace.
		_, err = tx.ExecContext(ctx, "INSERT INTO workspaces(name) VALUES (?) ON CONFLICT DO NOTHING", req.WorkspaceName)
		if err == nil {
			err = tx.QueryRowContext(ctx, "SELECT id FROM workspaces WHERE name=? COLLATE NOCASE", req.WorkspaceName).Scan(&id)
		}
		if err == nil && h.folders != nil {
			err = h.folders.EnsureWorkspace(id)
		}
	case req.WorkspaceID != 0:
		err = tx.QueryRowContext(ctx, "SELECT id FROM workspaces WHERE id=?", req.WorkspaceID).Scan(&id)
	default:
		err = tx.QueryRowContext(ctx, "SELECT id FROM workspaces WHERE is_default=1").Scan(&id)
	}
	return id, err
}

func (h *taskHandlers) saveImportedTasks(ctx context.Context, tx *sql.Tx, req importRequest, items map[recent.Key]proposedSession, cache checkoutCache, out *importResult) error {
	projects, err := importProjects(ctx, tx, cache, req.TaskID)
	if err != nil {
		return err
	}
	if req.TaskID != nil && len(projects) == 0 {
		return sql.ErrNoRows
	}
	owners, err := sessionOwners(ctx, tx)
	if err != nil {
		return err
	}
	seen := map[recent.Key]bool{}
	for _, s := range req.Sessions {
		if seen[s.Key] {
			continue
		}
		seen[s.Key] = true
		if owner, ok := owners[s.Key]; ok {
			if owner.TaskID == 0 {
				return importConflict("this conversation belongs to the Scratchpad")
			}
			if req.TaskID != nil && *req.TaskID != owner.TaskID {
				return importConflict("this conversation already belongs to a different task")
			}
			out.Tasks = append(out.Tasks, importedSession{Key: s.Key, sessionOwner: owner, Existing: true})
			continue
		}
		item, ok := items[s.Key]
		if !ok || item.checkout.Root == "" {
			return importConflict(fmt.Sprintf("Could not find %s session %s in an available Git checkout. Refresh the session list.", s.Engine, s.ID))
		}
		if fi, err := os.Stat(item.CWD); err != nil || !fi.IsDir() || s.ExpectedCWD != "" && s.ExpectedCWD != item.CWD || s.ExpectedBranch != nil && *s.ExpectedBranch != item.Branch {
			return importConflict("the session directory or branch changed. Refresh the session list")
		}
		p := projects.project(item.checkout)
		if p.ProjectID == 0 {
			if req.TaskID != nil {
				return importConflict("the selected task belongs to another repository")
			}
			if out.WorkspaceID == 0 {
				out.WorkspaceID, err = h.importWorkspace(ctx, tx, req)
				if err != nil {
					return err
				}
			}
			p.WorkspaceID = out.WorkspaceID
			// Link the GitHub identity to the local checkout. The folder
			// belongs to the user, so managed stays false even for GitHub.
			err := tx.QueryRowContext(ctx, `INSERT INTO projects(name,repo_path,github_repo,icon_letters,icon_color,workspace_id,agent_id)
				VALUES(?,?,NULLIF(?,''),?,?,?,NULL) RETURNING id`, p.Name, item.checkout.RepoPath, p.Repo, deriveLetters(p.Name), pickColor(), p.WorkspaceID).Scan(&p.ProjectID)
			if err != nil {
				return err
			}
			if h.folders != nil {
				if err := h.folders.Ensure(p.ProjectID); err != nil {
					return err
				}
			}
			out.ProjectsCreated++
		}
		t, err := h.adoptSession(ctx, tx, p, item, req.TaskID)
		if err != nil {
			return err
		}
		out.Tasks = append(out.Tasks, t)
	}
	return nil
}

func (h *taskHandlers) adoptSession(ctx context.Context, tx *sql.Tx, p *proposedProject, item proposedSession, taskID *int64) (importedSession, error) {
	t := importedSession{Key: item.Key, sessionOwner: sessionOwner{ProjectID: p.ProjectID, WorkspaceID: p.WorkspaceID}}
	var agentID int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM agents WHERE engine=? AND is_system=1", item.Engine).Scan(&agentID); err != nil {
		return t, err
	}
	if taskID == nil {
		desc := item.FirstPrompt
		if desc == "" {
			desc = item.Summary
		}
		title := []rune(desc)
		if len(title) > 90 {
			title = append(title[:90], '…')
		}
		if item.Summary != "" && item.Summary != desc {
			desc += "\n\n" + item.Summary
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO tasks(project_id,title,description,agent_id,workspace_agent_id,status,position)
			VALUES (?,?,?,?,`+newTaskWorkspaceAgent+`,'todo',
			 (SELECT COALESCE(MAX(position),0)+1 FROM tasks WHERE project_id=? AND status='todo' AND source='manual'))
			 RETURNING id`, p.ProjectID, string(title), desc, agentID, p.ProjectID, p.ProjectID).Scan(&t.TaskID)
		if err != nil {
			return t, err
		}
		if h.folders != nil {
			if _, err := h.folders.SaveNew(ctx, tx, t.TaskID, p.ProjectID, projectcontext.Choice{Route: "session_import", Automatic: true}); err != nil {
				return t, err
			}
		}
	} else {
		t.TaskID = *taskID
		if h.mgr != nil {
			for _, info := range h.mgr.ListByTask(*taskID) {
				if info.Status == session.StatusRunning {
					return t, importConflict("close the task's terminals before attaching a conversation")
				}
			}
		}
		var eligible bool
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(worktree_path,''),project_id=? AND source='manual'
			AND COALESCE(claude_session_id,'')='' AND COALESCE(codex_session_id,'')=''
			AND COALESCE(opencode_session_id,'')='' AND COALESCE(pi_session_id,'')='' AND COALESCE(antigravity_session_id,'')=''
			AND NOT EXISTS(SELECT 1 FROM tmux_sessions WHERE task_id=tasks.id)
			FROM tasks WHERE id=?`, p.ProjectID, *taskID).Scan(&t.PreviousWorktree, &eligible)
		if err != nil {
			return t, err
		}
		if !eligible {
			return t, importConflict("choose a task in the same repository without a conversation or terminal")
		}
		if t.PreviousWorktree == item.CWD {
			t.PreviousWorktree = ""
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO adopted_directories(path) VALUES (?)", item.checkout.Root); err != nil {
		return t, err
	}
	// The engine is validated, but keep the SQL independent of client input.
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET adopted_root=?,worktree_path=?,project_folder=NULL,branch=?,worktree_error=NULL,
		model=CASE WHEN agent_id=? THEN model ELSE '' END,agent_id=?,
		claude_session_id=CASE WHEN ?='claude' THEN ? END,
		codex_session_id=CASE WHEN ?='codex' THEN ? END,
		opencode_session_id=CASE WHEN ?='opencode' THEN ? END,
		antigravity_session_id=CASE WHEN ?='antigravity' THEN ? END,
		pi_session_id=CASE WHEN ?='pi' THEN ? END,pi_import_file=NULLIF(?,''),
		updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=?`,
		item.checkout.Root, item.CWD, item.Branch, agentID, agentID,
		item.Engine, item.ID, item.Engine, item.ID, item.Engine, item.ID, item.Engine, item.ID, item.Engine, item.ID, item.PiFile, t.TaskID)
	return t, err
}
