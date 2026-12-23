package api

import (
	"encoding/json"
	"io"
	"net/http"

	"kamacu/internal/artifact"
	account "kamacu/internal/kamacuaccount"
)

// Board uses the existing host + BrowserOriginGuard boundary and a
// non-simple request header. Other clients must present the MCP token.
// Only the UI can change where future snapshots go.
func (h *artifactHandlers) shareAccess(w http.ResponseWriter, r *http.Request, settings bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-Kamacu-Client") == "board" && r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	if settings || r.Header.Get("X-Kamacu-Client") == "notification" {
		writeError(w, 403, "open Artifact sharing in Kamacu Settings")
		return false
	}
	return h.authorized(w, r)
}

func decodeShare(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid sharing request")
		return false
	}
	return true
}

func (h *artifactHandlers) sharingSettings(w http.ResponseWriter, r *http.Request) {
	if !h.shareAccess(w, r, true) {
		return
	}
	if r.Method == http.MethodPut {
		var t struct {
			ServiceURL string `json:"service_url"`
		}
		if !decodeShare(w, r, &t) {
			return
		}
		if err := h.sharing.Configure(r.Context(), t.ServiceURL); err != nil {
			artifactError(w, err)
			return
		}
	}
	t, err := h.sharing.Target(r.Context())
	if err != nil {
		writeError(w, 500, "could not load artifact sharing settings")
		return
	}
	writeJSON(w, 200, t)
}

func (h *artifactHandlers) createShare(w http.ResponseWriter, r *http.Request) {
	if !h.shareAccess(w, r, false) {
		return
	}
	var input struct {
		Revision   string                `json:"revision"`
		Confirm    bool                  `json:"confirm"`
		Target     *artifact.ShareTarget `json:"target"`
		AutoUpdate *bool                 `json:"auto_update"`
	}
	if !decodeShare(w, r, &input) {
		return
	}
	if !input.Confirm || input.Revision == "" {
		writeError(w, 400, "confirm sharing this exact revision with anyone who has the link")
		return
	}
	if r.Header.Get("X-Kamacu-Client") == "board" && input.Target == nil {
		writeError(w, 400, "confirm the current sharing target")
		return
	}
	auto := input.AutoUpdate == nil || *input.AutoUpdate
	s, err := h.sharing.Create(r.Context(), artifactTask(r), r.PathValue("artifact"), input.Revision, auto, input.Target)
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, 201, s)
}

type shareConfirmation struct {
	Target  *artifact.ShareTarget `json:"target"`
	Confirm bool                  `json:"confirm"`
}

func (input shareConfirmation) valid(w http.ResponseWriter, r *http.Request) bool {
	if !input.Confirm || (r.Header.Get("X-Kamacu-Client") == "board" && input.Target == nil) {
		writeError(w, 400, "confirm the action and current sharing target")
		return false
	}
	return true
}

func (h *artifactHandlers) revealShare(w http.ResponseWriter, r *http.Request) {
	var input shareConfirmation
	if !h.shareAccess(w, r, false) || !decodeShare(w, r, &input) || !input.valid(w, r) {
		return
	}
	url, err := h.sharing.Reveal(r.Context(), r.PathValue("share"), input.Target)
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"url": url})
}

func (h *artifactHandlers) updateShare(w http.ResponseWriter, r *http.Request) {
	var input struct {
		shareConfirmation
		artifact.ShareEdit
	}
	if !h.shareAccess(w, r, false) || !decodeShare(w, r, &input) || !input.valid(w, r) {
		return
	}
	input.ID = r.PathValue("share")
	out, err := h.sharing.Update(r.Context(), input.ShareEdit, input.Target)
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

func (h *artifactHandlers) setAutomaticUpdates(w http.ResponseWriter, r *http.Request) {
	var input struct {
		shareConfirmation
		artifact.ShareEdit
		Enabled *bool `json:"enabled"`
	}
	if !h.shareAccess(w, r, false) || !decodeShare(w, r, &input) || !input.valid(w, r) {
		return
	}
	if input.Enabled == nil {
		writeError(w, 400, "choose whether to enable automatic updates")
		return
	}
	input.ID = r.PathValue("share")
	if err := h.sharing.SetAutoUpdate(r.Context(), input.ShareEdit, *input.Enabled, input.Target); err != nil {
		artifactError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *artifactHandlers) listShares(w http.ResponseWriter, r *http.Request) {
	if !h.shareAccess(w, r, false) {
		return
	}
	shares, err := h.sharing.List(r.Context(), r.URL.Query().Get("artifact_id"))
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, 200, shares)
}

func (h *artifactHandlers) sharingOverview(w http.ResponseWriter, r *http.Request) {
	if !h.shareAccess(w, r, true) {
		return
	}
	out, err := h.sharing.Overview(r.Context(), r.URL.Query().Get("artifact_id"))
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *artifactHandlers) requestSharingCode(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ServiceURL string `json:"service_url"`
		account.CodeRequest
	}
	if !h.shareAccess(w, r, true) || !decodeShare(w, r, &input) {
		return
	}
	out, err := h.sharing.RequestCode(r.Context(), input.ServiceURL, input.Email)
	if err != nil {
		artifactError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *artifactHandlers) signInToSharing(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ServiceURL string `json:"service_url"`
		account.Login
	}
	if !h.shareAccess(w, r, true) || !decodeShare(w, r, &input) {
		return
	}
	if err := h.sharing.SignIn(r.Context(), input.ServiceURL, input.Login); err != nil {
		artifactError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *artifactHandlers) signOutOfSharing(w http.ResponseWriter, r *http.Request) {
	var input artifact.ShareTarget
	if !h.shareAccess(w, r, true) || !decodeShare(w, r, &input) {
		return
	}
	if err := h.sharing.SignOut(r.Context(), input); err != nil {
		artifactError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *artifactHandlers) revokeShare(w http.ResponseWriter, r *http.Request) {
	if !h.shareAccess(w, r, false) {
		return
	}
	var expected *artifact.ShareTarget
	if r.Header.Get("X-Kamacu-Client") == "board" {
		var t artifact.ShareTarget
		if !decodeShare(w, r, &t) {
			return
		}
		expected = &t
	}
	if err := h.sharing.Revoke(r.Context(), r.PathValue("share"), expected); err != nil {
		artifactError(w, err)
		return
	}
	w.WriteHeader(204)
}
