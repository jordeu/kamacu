package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"kamacu/internal/ide"
	"kamacu/internal/settings"
)

// Never launch on the server for a LAN/proxied browser, a headless server,
// or an SSH session. A tunnel can also look local, so a saved SSH host
// always takes precedence, even for requests arriving on loopback.
func localDesktop(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return false
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
		if r.Header.Get(name) != "" {
			return false
		}
	}
	return os.Getenv("SSH_CONNECTION") == "" &&
		(runtime.GOOS == "darwin" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "")
}

func (h *diffHandlers) openIDE(w http.ResponseWriter, r *http.Request) {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if !localDesktop(r) || r.Header.Get("Sec-Fetch-Site") != "same-origin" || err != nil || origin.Host != r.Host {
		writeError(w, http.StatusForbidden, "Open the editor from a local browser or configure an SSH host.")
		return
	}
	var req struct {
		Editor string `json:"editor"`
		File   string `json:"file"`
		Line   int    `json:"line"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		(req.File == "" && req.Line != 0) ||
		(req.File != "" && (req.Line < 1 || !filepath.IsLocal(req.File) || filepath.Clean(req.File) != req.File)) {
		writeError(w, http.StatusBadRequest, "Choose a worktree or a file and line in it.")
		return
	}
	prefs, err := settings.GetAll(h.db)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Recheck both the saved setting and the installed launcher. A stale
	// page must never start an editor the user didn't choose.
	current := prefs[settings.KeyIDEEditor]
	installed := ide.Detect()
	if current == "auto" && len(installed) > 0 {
		current = installed[0].ID
	}
	var app ide.Installation
	for _, candidate := range installed {
		if candidate.ID == current {
			app = candidate
			break
		}
	}
	if prefs[settings.KeyIDESSHHost] != "" || app.Launcher == "" || req.Editor != app.ID {
		writeError(w, http.StatusConflict, "Editor settings or installed editors changed. Refresh and try again.")
		return
	}
	_, root, _, _, _, _, ok := h.diffTaskScope(w, r)
	if !ok {
		return
	}
	if !filepath.IsAbs(root) {
		writeError(w, http.StatusConflict, "Worktree path must be absolute.")
		return
	}
	if !worktreeDirExists(w, root) {
		return
	}
	target := root
	if req.File != "" {
		// os.Root rejects symlinks escaping the checkout.
		dir, err := os.OpenRoot(root)
		if err != nil {
			writeError(w, http.StatusConflict, "Worktree is unavailable. Refresh the diff.")
			return
		}
		defer dir.Close()
		info, err := dir.Stat(req.File)
		if err != nil || !info.Mode().IsRegular() {
			writeError(w, http.StatusNotFound, "File unavailable in this worktree. Refresh the diff.")
			return
		}
		target = filepath.Join(root, req.File)
	}
	if err := app.Launch(target, req.Line); err != nil {
		writeError(w, http.StatusBadGateway, "Couldn’t start the local editor. Check the launcher or select another editor.")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
