package api

import (
	"net/http"

	"kamacu/internal/github"
)

// Keep the default availability lookup cheap. Only probe on explicit checks.
func githubStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("check") == "1" {
		writeJSON(w, http.StatusOK, github.CheckCLI(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, github.CLIStatus{Available: github.Available()})
}
