package api

import (
	"net/http"

	"kamacu/internal/telegram"
)

func TelegramRoutes(mux *http.ServeMux, service *telegram.Service) {
	mux.HandleFunc("GET /api/telegram", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		status, err := service.Status(r.Context())
		if err != nil {
			writeError(w, 500, "Could not load Telegram settings.")
			return
		}
		writeJSON(w, 200, status)
	})
	mux.HandleFunc("PUT /api/telegram", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var body struct {
			Action string `json:"action"`
			Token  string `json:"token"`
		}
		if !inboxDecode(w, r, &body) {
			return
		}
		status, err := service.Configure(r.Context(), body.Action, body.Token)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, status)
	})
}
