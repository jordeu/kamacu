package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"kamacu/internal/diff"
	"kamacu/internal/session"
)

// Keep the original anchor and excerpt. Never resolve a previous note against
// the same line number in a different version.
type diffNote struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Side    string `json:"side"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Quote   string `json:"quote"`
	Intent  string `json:"intent"`
	Text    string `json:"text"`
}

type diffFeedback struct {
	Base      string            `json:"base"`
	MergeBase string            `json:"mergeBase"`
	Files     map[string]string `json:"files"`
	Notes     []diffNote        `json:"notes"`
	SentAt    time.Time         `json:"sentAt"`
	SessionID string            `json:"sessionId"`
}

func (h *diffHandlers) lastFeedback(ctx context.Context, taskID int64) (*diffFeedback, error) {
	var raw string
	err := h.db.QueryRowContext(ctx, "SELECT checkpoint FROM diff_feedback WHERE task_id=?", taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved diffFeedback
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return nil, err
	}
	return &saved, nil
}

func (n diffNote) valid() bool {
	if n.Path == "" || !isDiffHash(n.Version) || strings.TrimSpace(n.Text) == "" ||
		(n.Intent != "question" && n.Intent != "change") {
		return false
	}
	if n.Side == "file" {
		return n.Start == 0 && n.End == 0 && n.Quote == ""
	}
	return (n.Side == "old" || n.Side == "new") && n.Start > 0 && n.End >= n.Start
}

func reviewVersions(d *diff.Diff, notes []diffNote) (map[string]string, bool) {
	versions := make(map[string]string, len(d.Files))
	// The range can be outside the hunk (a line revealed by the reader).
	// Validate the version and side without rereading every full file.
	sides := make(map[string]struct{ old, new bool }, len(d.Files))
	for _, f := range d.Files {
		versions[f.Path] = f.ReviewHash
		if !f.Binary {
			sides[f.Path] = struct{ old, new bool }{f.Status != "new", f.Status != "deleted"}
		}
	}
	for _, n := range notes {
		if versions[n.Path] != n.Version || (n.Side == "old" && !sides[n.Path].old) || (n.Side == "new" && !sides[n.Path].new) {
			return nil, false
		}
	}
	return versions, true
}

// The browser sends the exact prompt the reviewer previewed. Treat repository
// text in quotes/filenames as untrusted terminal data: it cannot end the paste.
func (h *diffHandlers) sendFeedback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string     `json:"sessionId"`
		Base      string     `json:"base"`
		MergeBase string     `json:"mergeBase"`
		Notes     []diffNote `json:"notes"`
		Message   string     `json:"message"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&req); err != nil {
		writeError(w, 400, "Invalid or oversized review. Copy the prompt or send fewer notes.")
		return
	}
	if len(req.Notes) == 0 || strings.TrimSpace(req.Message) == "" || len(req.Message) > 128<<10 ||
		strings.ContainsFunc(req.Message, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }) {
		writeError(w, 400, "Invalid or oversized agent prompt. Check the notes or copy the prompt.")
		return
	}
	for _, n := range req.Notes {
		if !n.valid() {
			writeError(w, 400, "Invalid review note.")
			return
		}
	}
	taskID, ok := pathID(w, r)
	if !ok {
		return
	}
	sess, ok := h.mgr.Get(req.SessionID)
	if !ok {
		writeError(w, 409, "The selected agent session is no longer connected. Copy the prompt or reopen the preview.")
		return
	}
	info := sess.Info()
	if info.TaskID != taskID || info.Kind != session.KindAgent || info.Global || info.StopRequested ||
		info.Status != session.StatusRunning || info.AgentStatus != "idle" {
		writeError(w, 409, "This task’s agent is not ready. Copy the prompt or wait until the agent is idle.")
		return
	}
	obs := sess.Observation()
	_, d := h.currentDiff(w, r)
	if d == nil {
		return
	}
	versions, current := reviewVersions(d, req.Notes)
	if !current || d.Base != req.Base || d.MergeBase != req.MergeBase {
		writeError(w, 409, "The diff changed. Reattach or remove outdated notes before sending.")
		return
	}
	body, submit := wrapInputForWrite(req.Message)
	err := sess.WriteReviewPrompt(r.Context(), obs.Revision, obs.Input, []byte(body), []byte(submit))
	if errors.Is(err, session.ErrObservedChanged) {
		writeError(w, 409, "Nothing sent. Check the agent terminal for a busy turn, a dialog or unfinished input.")
		return
	}
	if err != nil {
		writeError(w, 502, "Delivery is uncertain. Check the agent terminal before sending again.")
		return
	}

	// Save the full comparison from just before submission, even if the
	// reviewer filtered the tree or left the page while the PTY was writing.
	saved := diffFeedback{Base: d.Base, MergeBase: d.MergeBase, Files: versions, Notes: req.Notes, SessionID: info.ID, SentAt: time.Now().UTC()}
	raw, err := json.Marshal(saved)
	if err == nil {
		_, err = h.db.Exec(`INSERT INTO diff_feedback(task_id,checkpoint) VALUES(?,?)
			ON CONFLICT(task_id) DO UPDATE SET checkpoint=excluded.checkpoint`, taskID, string(raw))
	}
	var warning string
	if err != nil {
		slog.Error("saving diff feedback after submission", "task", taskID, "err", err)
		warning = "Submitted to the agent, but the comparison could not be saved. Do not send it again."
	}
	writeJSON(w, http.StatusOK, struct {
		Feedback diffFeedback `json:"feedback"`
		Warning  string       `json:"warning,omitempty"`
	}{saved, warning})
}
