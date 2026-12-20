package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"

	"kamacu/internal/projectcontext"
)

// A client label records provenance only. It never grants any privileges.
func contextClient(r *http.Request) string {
	switch client := r.Header.Get("X-Kamacu-Client"); client {
	case "mcp", "notification", "board":
		return client
	default:
		return "api"
	}
}

func contextError(w http.ResponseWriter, err error) {
	var required *projectcontext.SelectionRequired
	switch {
	case errors.As(err, &required):
		writeJSON(w, 409, map[string]any{"error": err.Error(), "code": "selection_required", "context": required.Discovery})
	case errors.Is(err, projectcontext.ErrStale):
		writeJSON(w, 409, map[string]string{"error": err.Error(), "code": "context_changed"})
	case errors.Is(err, projectcontext.ErrPolicy):
		writeJSON(w, 409, map[string]string{"error": err.Error(), "code": "context_policy"})
	case errors.Is(err, projectcontext.ErrSelection):
		writeError(w, 400, err.Error())
	case errors.Is(err, projectcontext.ErrBlocked):
		writeError(w, 403, err.Error())
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, os.ErrNotExist):
		writeError(w, 404, "context owner or source not found")
	default:
		writeError(w, 500, err.Error())
	}
}

func (h *taskHandlers) withContext(w http.ResponseWriter, r *http.Request, fn func(*sql.Tx) (any, error)) {
	w.Header().Set("Cache-Control", "no-store")
	if h.folders == nil {
		writeError(w, 503, "context folders unavailable")
		return
	}
	unlock, err := h.folders.LockArchive()
	if err != nil {
		contextError(w, err)
		return
	}
	// Release the archive lock before streaming a potentially large catalog
	// or skill page to the caller. A slow reader must not block task creation.
	result, err := func() (any, error) {
		defer unlock()
		tx, err := h.db.BeginTx(r.Context(), nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		result, err := fn(tx)
		if err != nil {
			return nil, err
		}
		return result, tx.Commit()
	}()
	if err != nil {
		contextError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *taskHandlers) contextLibrary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := projectcontext.Scope{Scope: q.Get("scope")}
	if q.Has("owner_id") {
		id, err := strconv.ParseInt(q.Get("owner_id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, 400, "invalid owner_id")
			return
		}
		key.OwnerID = id
	}
	h.withContext(w, r, func(tx *sql.Tx) (any, error) {
		switch r.URL.Path {
		case "/api/context/sources":
			limit := 50
			if q.Has("limit") {
				n, err := strconv.Atoi(q.Get("limit"))
				if err != nil {
					return nil, fmt.Errorf("%w: invalid limit", projectcontext.ErrSelection)
				}
				limit = n
			}
			filter := projectcontext.SourceFilter{Scope: key.Scope, OwnerID: key.OwnerID, Kind: q.Get("kind")}
			return h.folders.Inventory(r.Context(), tx, filter, q.Get("cursor"), limit)
		case "/api/context/skill":
			return h.folders.SkillSource(r.Context(), tx, q.Get("source_id"), q.Get("content_revision"), q.Get("cursor"), q.Get("variant"))
		default:
			return h.folders.PolicyForSource(r.Context(), tx, key, q.Get("source_id"))
		}
	})
}

func contextBody(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid context request body")
		return false
	}
	return true
}

func (h *taskHandlers) assistantContext(w http.ResponseWriter, r *http.Request) {
	var edit *projectcontext.AssistantEdit
	if r.Method == http.MethodPut {
		edit = &projectcontext.AssistantEdit{}
		if !contextBody(w, r, edit) {
			return
		}
	}
	h.withContext(w, r, func(tx *sql.Tx) (any, error) {
		return h.folders.ConfigureAssistant(r.Context(), tx, edit)
	})
}

func (h *taskHandlers) editContextPolicy(w http.ResponseWriter, r *http.Request) {
	var edit projectcontext.PolicyEdit
	if !contextBody(w, r, &edit) {
		return
	}
	h.withContext(w, r, func(tx *sql.Tx) (any, error) {
		actor := projectcontext.PolicyActor{Client: contextClient(r)}
		if actor.Client == "mcp" || actor.Client == "notification" {
			actor.TaskID, _ = strconv.ParseInt(r.Header.Get("X-Kamacu-Task-ID"), 10, 64)
			if id := r.Header.Get("X-Kamacu-Session-ID"); len(id) <= 128 {
				actor.SessionID = id
			}
		}
		return h.folders.EditPolicy(r.Context(), tx, edit, r.Method == http.MethodPut, actor)
	})
}

func (h *taskHandlers) setRecurringContext(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var edit projectcontext.RecurrenceEdit
	if !contextBody(w, r, &edit) {
		return
	}
	h.withContext(w, r, func(tx *sql.Tx) (any, error) {
		err := h.folders.SetRecurrence(r.Context(), tx, id, edit)
		return map[string]any{"task_id": id, "next_dynamic_context": edit.Dynamic}, err
	})
}
