package api

import (
	"errors"
	"net/http"

	"kamacu/internal/inboxagent"
)

func InboxAgentRoutes(mux *http.ServeMux, s *inboxagent.Service) {
	fail := func(w http.ResponseWriter, err error) {
		code := http.StatusBadRequest
		if errors.Is(err, inboxagent.ErrChanged) || errors.Is(err, inboxagent.ErrMessageChanged) {
			code = http.StatusConflict
		}
		writeError(w, code, err.Error())
	}
	mux.HandleFunc("GET /api/inbox-agent/config", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Config(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, c)
	})
	mux.HandleFunc("PUT /api/inbox-agent/config", func(w http.ResponseWriter, r *http.Request) {
		// Older clients omit the independent pause switches. Keep their saved
		// values when updating the model or rules through those clients.
		saved, err := s.Config(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		c := inboxagent.Config{RepliesPaused: saved.RepliesPaused, SnoozeReviewPaused: saved.SnoozeReviewPaused}
		if !ruleDecode(w, r, &c) {
			return
		}
		out, err := s.SaveConfig(r.Context(), c)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("POST /api/inbox-agent/config/test", func(w http.ResponseWriter, r *http.Request) {
		if err := s.TestModel(r.Context()); err != nil {
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/inbox-agent/preview", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Revision   *int64            `json:"revision"`
			QuestionID string            `json:"question_id"`
			ProjectID  int64             `json:"project_id"`
			Rules      []inboxagent.Rule `json:"rules"`
		}
		if !ruleDecode(w, r, &req) {
			return
		}
		var out inboxagent.Preview
		var err error
		if req.Revision != nil {
			out, err = s.Recheck(r.Context(), req.QuestionID, *req.Revision)
		} else {
			out, err = s.Preview(r.Context(), req.QuestionID, req.Rules, req.ProjectID)
		}
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, out)
	})
	automationActivityRoute(mux, s.DB)
	mux.HandleFunc("GET /api/inbox-agent/usage", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Metrics.Snapshot()) })
}
