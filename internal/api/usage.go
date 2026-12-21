package api

import (
	"net/http"

	"kamacu/internal/quota"
)

// UsageRoutes defaults to Claude for existing clients. For known providers
// the response state describes availability, including missing credentials.
func UsageRoutes(mux *http.ServeMux, services map[string]*quota.Service) {
	mux.HandleFunc("GET /api/usage", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		provider := quota.Claude
		if query.Has("provider") {
			provider = query.Get("provider")
		}
		service := services[provider]
		if service == nil || len(query["provider"]) > 1 {
			writeError(w, http.StatusBadRequest, "expected one supported usage provider")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, service.Get(r.Context(), query.Get("refresh") == "1"))
	})
}
