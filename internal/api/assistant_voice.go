package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"

	"kamacu/internal/session"
)

// AssistantVoiceRoutes permits a companion to reopen voice on its current
// assistant. Neither terminal input nor the startup prompt crosses the wire.
func AssistantVoiceRoutes(mux *http.ServeMux, mgr *session.Manager, db *sql.DB, route func(connection, id string) (listening, playing, ok bool)) {
	h := &sessionHandlers{mgr: mgr, db: db}
	mux.HandleFunc("POST /api/assistant/voice/restart", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Connection string `json:"connection"`
			SessionID  string `json:"session_id"`
			Force      bool   `json:"force"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || req.Connection == "" || req.SessionID == "" {
			writeError(w, http.StatusBadRequest, "expected the current audio connection and assistant session")
			return
		}
		currentRoute := func() (bool, bool, bool) { return route(req.Connection, req.SessionID) }
		s, found := mgr.Get(req.SessionID)
		if _, _, ok := currentRoute(); !ok || !found {
			writeError(w, http.StatusConflict, "the audio connection or assistant changed")
			return
		}
		info := s.Info()
		if !info.Assistant || info.Status != session.StatusRunning || info.StopRequested {
			writeError(w, http.StatusConflict, "the assistant is not running")
			return
		}
		cfg, err := h.loadAssistant(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load the assistant configuration")
			return
		}
		// Settings can change while the old conversation is still running.
		var same bool
		if err := db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM assistant_conversations WHERE id=? AND agent_id=? AND engine=?)",
			info.AssistantID, cfg.Agent.ID, cfg.Agent.Engine).Scan(&same); err != nil || !same || info.Engine != cfg.Agent.Engine {
			writeError(w, http.StatusConflict, "the selected assistant changed")
			return
		}
		delivery := s.RestartAssistantVoice(r.Context(), cfg.Prompts[cfg.Agent.ID], req.Force, currentRoute)
		writeJSON(w, http.StatusOK, map[string]string{"prompt_delivery": delivery})
	})
}
