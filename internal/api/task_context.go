package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"kamacu/internal/projectcontext"
)

func (h *taskHandlers) listContext(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if h.folders == nil {
		writeError(w, 503, "context folders unavailable")
		return
	}
	unlock, err := h.folders.LockArchive()
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	defer unlock()
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	defer tx.Rollback()
	entries, err := h.folders.Catalog(r.Context(), tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "project not found")
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, entries)
}

// insertTask commits the row and its resolved context together. Filesystem
// failures after commit belong to this task and can be retried on launch.
func (h *taskHandlers) insertTask(ctx context.Context, pid int64, ids []string, query string, args ...any) (Task, error) {
	if h.folders == nil {
		if len(ids) > 0 {
			return Task{}, projectcontext.ErrSelection
		}
		return scanTask(h.db.QueryRowContext(ctx, query, args...))
	}
	unlock, err := h.folders.LockArchive()
	if err != nil {
		return Task{}, err
	}
	task, err := func() (Task, error) {
		defer unlock()
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return Task{}, err
		}
		defer tx.Rollback()
		task, err := scanTask(tx.QueryRowContext(ctx, query, args...))
		if err != nil {
			return Task{}, err
		}
		if err := h.folders.Save(ctx, tx, task.ID, pid, ids); err != nil {
			return Task{}, err
		}
		return task, tx.Commit()
	}()
	if err == nil {
		h.prepareContext(ctx, &task)
	}
	return task, err
}

func (h *taskHandlers) prepareContext(ctx context.Context, t *Task) {
	if h.folders == nil {
		return
	}
	_, warning, err := h.folders.PrepareTaskWithWarning(context.WithoutCancel(ctx), h.db, t.ID)
	if err != nil {
		msg := err.Error()
		t.ContextError = &msg
	} else {
		t.ContextError = warning
	}
}

func optionalFolders(folders []*projectcontext.Folders) *projectcontext.Folders {
	if len(folders) > 0 {
		return folders[0]
	}
	return nil
}
