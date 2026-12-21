package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"kamacu/internal/isolation"
	"kamacu/internal/session"
)

func (h *sessionHandlers) isolationRoutes(mux *http.ServeMux, ctx context.Context) {
	var path string
	if h.db != nil {
		if err := h.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
			slog.Error("locating private VM storage", "error", err)
		}
	}
	h.vm = isolation.New(ctx, h.db, path)
	mux.HandleFunc("GET /api/isolation", h.getIsolation)
	mux.HandleFunc("PUT /api/isolation", h.saveIsolation)
	mux.HandleFunc("GET /api/isolation/runtime", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, isolation.Check(r.Context())) })
	mux.HandleFunc("GET /api/tasks/{id}/isolation", h.taskVM)
	mux.HandleFunc("POST /api/tasks/{id}/isolation/{action}", h.taskVM)
	if h.db != nil && filepath.IsAbs(path) {
		h.restoreVMs(ctx)
		if ctx.Done() != nil {
			go h.manageVMs(ctx)
		}
	}
}

func (h *sessionHandlers) getIsolation(w http.ResponseWriter, r *http.Request) {
	s, err := isolation.ReadSettings(r.Context(), h.db)
	if err != nil {
		writeError(w, 500, "cannot load isolation settings")
		return
	}
	writeJSON(w, 200, s)
}

func decodeIsolation(w http.ResponseWriter, r *http.Request, obj any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(obj) != nil || d.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid isolation request")
		return false
	}
	return true
}

func (h *sessionHandlers) saveIsolation(w http.ResponseWriter, r *http.Request) {
	var c isolation.Change
	if !decodeIsolation(w, r, &c) {
		return
	}
	h.settingsGuard.Lock()
	defer h.settingsGuard.Unlock()
	if err := isolation.Save(r.Context(), h.db, c); err != nil {
		status := 400
		if errors.Is(err, isolation.ErrStale) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	h.vm.RevokeChanged()
	h.getIsolation(w, r)
}

func (h *sessionHandlers) checkIsolation(req sessionCreateRequest, opts session.SpawnOpts, enabled bool, engine string, adopted bool) *sessionCreateError {
	p, err := isolation.Resolve(req.ctx, h.db, req.TaskID)
	if err != nil || p.Enabled != enabled || p.Project != opts.ProjectID || p.Created != opts.TaskCreatedAt || p.Dir != opts.Cwd || p.Engine != engine {
		return &sessionCreateError{409, "task or isolation settings changed. Refresh and retry"}
	}
	for _, info := range h.mgr.ListByTask(req.TaskID) {
		if info.Status == session.StatusRunning && (info.IsolationID != "") != enabled {
			return &sessionCreateError{409, "close the task’s running terminals before changing isolation mode"}
		}
	}
	if enabled {
		if opts.Kind == session.KindAgent && engine == "antigravity" {
			return &sessionCreateError{409, "Google Antigravity requires a host session. Choose a supported agent for this isolated task"}
		}
		if opts.ProjectFolder || adopted || req.ReattachTmuxName != "" {
			return &sessionCreateError{409, "SmolVM requires a task Git worktree and plain Bash. Shared folders, imported checkouts and tmux are unavailable"}
		}
		var tmux bool
		if err = h.db.QueryRowContext(req.ctx, "SELECT EXISTS(SELECT 1 FROM tmux_sessions WHERE task_id=?)", req.TaskID).Scan(&tmux); err != nil || tmux {
			return &sessionCreateError{409, "close existing host tmux sessions before starting a VM"}
		}
	} else {
		// Stop consults the durable inventory even after a failed stop
		// or process restart. A stopped disk needs no SmolVM install.
		if err = h.vm.Stop(req.ctx, req.TaskID); err != nil {
			return &sessionCreateError{409, "could not stop the VM before a host launch"}
		}
	}
	return nil
}

func (h *sessionHandlers) spawnIsolated(req sessionCreateRequest, opts session.SpawnOpts, engine string) (*session.Session, *sessionCreateError) {
	if req.Pending != nil {
		return nil, &sessionCreateError{409, "start this isolated task manually before requesting a status check"}
	}
	project := h.mgr.VMProjectLock(opts.ProjectID)
	project.RLock()
	defer project.RUnlock()
	p, err := isolation.Resolve(req.ctx, h.db, req.TaskID)
	if err != nil || !p.Enabled || p.Dir != opts.Cwd || p.Project != opts.ProjectID || p.Created != opts.TaskCreatedAt || p.Engine != engine {
		return nil, &sessionCreateError{409, "could not confirm the task’s isolation policy"}
	}
	ctx, cancel := context.WithTimeout(req.ctx, 3*time.Minute)
	defer cancel()
	isAgent := opts.Kind == session.KindAgent
	l, err := h.vm.Launch(ctx, p, isAgent, req.Resume)
	if err != nil {
		return nil, &sessionCreateError{409, err.Error()}
	}
	h.settingsGuard.RLock()
	defer h.settingsGuard.RUnlock()
	if err = h.vm.Verify(ctx, p.Task, l.Machine); err != nil {
		return nil, &sessionCreateError{409, err.Error()}
	}
	if isAgent {
		opts.AgentEngine = engine
	}
	opts.VM = &l
	sess, err := h.mgr.Spawn(opts)
	if err != nil {
		slog.Warn("launching isolated task", "task", p.Task, "error", err)
		return nil, &sessionCreateError{409, "could not open a terminal inside the task VM"}
	}
	if err = h.vm.Remember(ctx, l); err != nil {
		sess.Stop()
		return nil, &sessionCreateError{409, "could not save private VM conversation identity"}
	}
	h.markStarted(opts.Kind, req.TaskID)
	return sess, nil
}

func (h *sessionHandlers) runningTab(task int64) (session.Info, bool) {
	for _, s := range h.mgr.ListByTask(task) {
		if s.Status == session.StatusRunning {
			return s, true
		}
	}
	return session.Info{}, false
}

// Session workers can outlive the HTTP process. Rebind the sockets only
// to the exact saved machine when a matching worker still has a PTY.
func (h *sessionHandlers) restoreVMs(ctx context.Context) {
	ids, err := h.vm.Saved(ctx)
	if err != nil {
		slog.Warn("checking previous VM inventory", "error", err)
		return
	}
	for _, task := range ids {
		if info, ok := h.runningTab(task); ok && info.IsolationID != "" {
			if err := h.vm.Restore(ctx, task, info.IsolationID); err == nil {
				continue
			}
			slog.Warn("cannot recover isolated terminal safely", "task", task)
		}
		if err := h.vm.Stop(ctx, task); err != nil {
			slog.Warn("reconciling VM", "task", task, "error", err)
		}
	}
}

func (h *sessionHandlers) manageVMs(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	idle := map[int64]time.Time{}
	for {
		select {
		case <-ctx.Done():
			for _, task := range h.vm.IDs() {
				release := h.mgr.LockTaskLifecycle(task)
				h.vm.Detach(task)
				release()
			}
			return
		case now := <-ticker.C:
			for _, task := range h.vm.IDs() {
				release := h.mgr.LockTaskLifecycle(task)
				if _, ok := h.runningTab(task); ok || h.vm.ReviewPending(task) {
					delete(idle, task)
				} else if since := idle[task]; since.IsZero() {
					idle[task] = now
				} else if now.Sub(since) >= time.Minute {
					if err := h.vm.Stop(ctx, task); err != nil {
						slog.Warn("stopping idle task VM", "task", task, "error", err)
					}
					delete(idle, task)
				}
				release()
			}
		}
	}
}

func (h *sessionHandlers) taskVM(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	release := h.mgr.LockTaskLifecycle(id)
	defer release()
	ctx := r.Context()
	var err error
	var result any
	action := r.PathValue("action")
	if action == "" {
		result, err = h.vm.Info(ctx, id)
	} else {
		var input struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			Approval string `json:"approval"`
		}
		if !decodeIsolation(w, r, &input) {
			return
		}
		switch action {
		case "open":
			if _, active := h.runningTab(id); active {
				writeError(w, 409, "close all task tabs before offline review")
				return
			}
			if err = h.vm.OpenReview(ctx, id, input.ID); err == nil {
				result, err = h.vm.Changes(ctx, id, input.ID)
			}
		case "stop", "discard":
			if _, active := h.runningTab(id); active {
				writeError(w, 409, "close all task tabs first")
				return
			}
			if action == "stop" {
				info, checkErr := h.vm.Info(ctx, id)
				if checkErr != nil || info.ID == "" || info.ID != input.ID {
					writeError(w, 409, "VM identity changed. Refresh first")
					return
				}
				err = h.vm.Stop(ctx, id)
			} else {
				err = h.vm.Discard(ctx, id, input.ID)
			}
			if err == nil {
				w.WriteHeader(204)
				return
			}
		case "changes":
			result, err = h.vm.Changes(ctx, id, input.ID)
		case "review":
			result, err = h.vm.Review(ctx, id, input.ID, input.Path)
		case "apply":
			h.settingsGuard.RLock()
			err = h.vm.Apply(ctx, id, input.ID, input.Path, input.Approval)
			h.settingsGuard.RUnlock()
			if err == nil {
				w.WriteHeader(204)
				return
			}
		default:
			writeError(w, 404, "unknown VM action")
			return
		}
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, 404, "task not found")
			return
		}
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, result)
}
