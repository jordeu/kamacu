package api

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"

	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// Routes registers all REST API endpoints on mux. wt provisions per-task
// worktrees during task creation (GIT-01); mgr lets task deletion stop the
// task's sessions before the row goes (D-42's one consistent rule).
// tmuxClient lets task deletion kill the task's live tmux sessions before the
// row delete (D-93) — StopAllForTask only reaches in-memory sessions, so a
// detached tmux survivor needs a direct kill.
func Routes(mux *http.ServeMux, db *sql.DB, wt *worktree.Service, mgr *session.Manager, tmuxClient tmux.Client, afterDelete ...func()) {
	RoutesWithProjectContext(mux, db, wt, mgr, tmuxClient, nil, afterDelete...)
}

// RoutesWithProjectContext wires archival into both project deletion paths.
func RoutesWithProjectContext(mux *http.ServeMux, db *sql.DB, wt *worktree.Service, mgr *session.Manager, tmuxClient tmux.Client, folders *projectcontext.Folders, afterDelete ...func()) {
	if folders != nil {
		afterDelete = append(afterDelete, func() {
			if err := folders.Sweep(context.Background(), db); err != nil {
				slog.Warn("cleaning discarded task folders", "error", err)
			}
		})
	}
	p := &projectHandlers{folders: folders, db: db, wt: wt, mgr: mgr, tmuxClient: tmuxClient}
	t := &taskHandlers{folders: folders, db: db, wt: wt, mgr: mgr, tmuxClient: tmuxClient}
	mux.HandleFunc("GET /api/setup", t.setupStatus)
	mux.HandleFunc("GET /api/session-import", t.previewSessions)
	mux.HandleFunc("POST /api/session-import", t.importSessions)
	wh := &workspaceHandlers{folders: folders, db: db}
	mux.HandleFunc("GET /api/workspaces", wh.list)
	mux.HandleFunc("POST /api/workspaces", wh.create)
	mux.HandleFunc("PATCH /api/workspaces/{id}", wh.update)
	mux.HandleFunc("DELETE /api/workspaces/{id}", wh.delete)
	ah := &agentCRUDHandlers{db: db, mgr: mgr}
	mux.HandleFunc("GET /api/agents", ah.list)
	mux.HandleFunc("POST /api/agents", ah.create)
	mux.HandleFunc("POST /api/agents/discover-models", ah.discoverModels)
	mux.HandleFunc("PATCH /api/agents/{id}", ah.update)
	mux.HandleFunc("DELETE /api/agents/{id}", ah.delete)
	mux.HandleFunc("POST /api/agents/{id}/default", ah.setDefault)
	mux.HandleFunc("GET /api/projects", p.list)
	mux.HandleFunc("POST /api/projects", p.create)
	mux.HandleFunc("GET /api/projects/{id}", p.get)
	mux.HandleFunc("PATCH /api/projects/{id}", p.update)
	mux.HandleFunc("GET /api/projects/{id}/github-origin", p.githubOrigin)
	mux.HandleFunc("GET /api/github/status", githubStatus)
	mux.HandleFunc("DELETE /api/projects/{id}", afterArtifactDelete(p.delete, afterDelete))
	mux.HandleFunc("GET /api/projects/{id}/issues", t.listIssues)
	mux.HandleFunc("GET /api/projects/{id}/issues/{number}", t.getIssue)
	mux.HandleFunc("POST /api/projects/{id}/issues/{number}/import", t.importIssue)
	mux.HandleFunc("GET /api/projects/{id}/context", t.listContext)
	mux.HandleFunc("GET /api/assistant/context", t.assistantContext)
	mux.HandleFunc("PUT /api/assistant/context", t.assistantContext)
	mux.HandleFunc("GET /api/context/sources", t.contextLibrary)
	mux.HandleFunc("GET /api/context/skill", t.contextLibrary)
	mux.HandleFunc("GET /api/context/policy", t.contextLibrary)
	mux.HandleFunc("POST /api/context/policy/preview", t.editContextPolicy)
	mux.HandleFunc("PUT /api/context/policy", t.editContextPolicy)
	mux.HandleFunc("PUT /api/tasks/{id}/context/recurrence", t.setRecurringContext)
	mux.HandleFunc("GET /api/tasks", t.list)
	mux.HandleFunc("GET /api/projects/{id}/tasks", t.listByProject)
	mux.HandleFunc("POST /api/projects/{id}/tasks", t.create)
	mux.HandleFunc("GET /api/tasks/{id}", t.get)
	mux.HandleFunc("GET /api/tasks/{id}/context", t.taskContext)
	mux.HandleFunc("GET /api/tasks/{id}/context/{generation}/{index}", t.taskContext)
	mux.HandleFunc("PATCH /api/tasks/{id}", t.update)
	mux.HandleFunc("POST /api/tasks/{id}/move", t.move)
	mux.HandleFunc("POST /api/tasks/{id}/snooze", t.snooze)
	mux.HandleFunc("POST /api/tasks/{id}/reactivate", t.reactivate)
	mux.HandleFunc("DELETE /api/tasks/{id}", afterArtifactDelete(t.delete, afterDelete))
	prContextRoutes(mux, db, mgr)
	SettingsRoutes(mux, db)
}

// Collection also covers project deletion's cascading task rows.
func afterArtifactDelete(next http.HandlerFunc, callbacks []func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r)
		for _, callback := range callbacks {
			callback()
		}
	}
}
