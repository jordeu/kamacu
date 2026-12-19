package api

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"kamacu/internal/update"
)

// The install belongs to the server, so a tab closing or temporarily losing
// its connection during a download does not interrupt the update.
func UpdateRoutes(ctx context.Context, mux *http.ServeMux, service *update.Service) {
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Query().Get("refresh") == "1" {
			writeJSON(w, http.StatusOK, service.Check(ctx))
			return
		}
		writeJSON(w, http.StatusOK, service.Status(ctx))
	})
	mux.HandleFunc("POST /api/update", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "Expected JSON.")
			return
		}
		var req struct {
			Version string `json:"version"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil || req.Version == "" || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, "Expected an update version.")
			return
		}
		status, err := service.Start(ctx, req.Version)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, status)
	})
}
